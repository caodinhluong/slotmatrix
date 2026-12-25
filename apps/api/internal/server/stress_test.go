package server_test

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStress_20WaySameSlotStorm_RedisLuaAndPG(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")
	day := time.Now().UTC().AddDate(0, 0, 10).Format("2006-01-02")

	const workers = 20
	var wg sync.WaitGroup
	barrier := make(chan struct{})

	var created atomic.Int32
	var conflicts atomic.Int32
	var serverErrs atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			res, _ := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
				"customerName": fmt.Sprintf("Storm Client #%02d", idx+1),
				"serviceId":    1,
				"specialistId": 1,
				"roomId":       1,
				"equipmentId":  1,
				"startAt":      day + "T15:00:00Z",
			})
			switch {
			case res.StatusCode == http.StatusCreated:
				created.Add(1)
			case res.StatusCode == http.StatusConflict:
				conflicts.Add(1)
			case res.StatusCode >= 500:
				serverErrs.Add(1)
			}
		}(i)
	}

	close(barrier)
	wg.Wait()

	if created.Load() != 1 || conflicts.Load() != workers-1 || serverErrs.Load() != 0 {
		t.Fatalf("20-way same-slot storm failed: created=%d conflicts=%d serverErrs=%d",
			created.Load(), conflicts.Load(), serverErrs.Load())
	}
}

func TestStress_20WayPartialOverlapStorm_RawPostgresGist(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")
	day := time.Now().UTC().AddDate(0, 0, 11).Format("2006-01-02")

	// 10 goroutines at 15:00 (Spec #1, Room #1, PicoSure #1) + 10 at 15:30 (Spec #2, Room #2, SAME PicoSure #1)
	// All bypass Redis lock to hammer raw PostgreSQL btree_gist excl_equipment_time!
	const workers = 20
	var wg sync.WaitGroup
	barrier := make(chan struct{})

	var created atomic.Int32
	var pgBlocked atomic.Int32
	var serverErrs atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			specID, roomID, startTime := 1, 1, day+"T15:00:00Z"
			if idx%2 == 1 {
				specID, roomID, startTime = 2, 2, day+"T15:30:00Z"
			}
			res, body := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
				"customerName":    fmt.Sprintf("Overlap Client #%02d", idx+1),
				"serviceId":       1,
				"specialistId":    specID,
				"roomId":          roomID,
				"equipmentId":     1,
				"startAt":         startTime,
				"bypassRedisLock": true,
			})
			switch {
			case res.StatusCode == http.StatusCreated:
				created.Add(1)
			case res.StatusCode == http.StatusConflict && body["blockedByLayer"] == "postgres_btree_gist":
				pgBlocked.Add(1)
			case res.StatusCode >= 500:
				serverErrs.Add(1)
			}
		}(i)
	}

	close(barrier)
	wg.Wait()

	if created.Load() != 1 || pgBlocked.Load() != workers-1 || serverErrs.Load() != 0 {
		t.Fatalf("20-way partial-overlap raw btree_gist storm failed: created=%d pgBlocked=%d serverErrs=%d",
			created.Load(), pgBlocked.Load(), serverErrs.Load())
	}
}

func TestStress_10WayPackageSessionDepletionRace_NeverNegative(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")

	// Create a treatment package with strictly 3 sessions for Service #4 (Facial)
	rPkg, dPkg := env.doJSON(t, http.MethodPost, "/v1/packages", deskTok, map[string]any{
		"customerName":       "Race Package Holder",
		"customerPhone":      "0909-000-333",
		"serviceId":          4,
		"packageName":        "3-Session Depletion Test",
		"totalSessions":      3,
		"pricePerSessionVnd": 900000,
	})
	if rPkg.StatusCode != http.StatusCreated {
		t.Fatalf("create package failed: %d %v", rPkg.StatusCode, dPkg)
	}
	pkgID := int(dPkg["package"].(map[string]any)["id"].(float64))

	// Fire 10 concurrent bookings on 10 DIFFERENT future days (no time overlap!) all redeeming pkgID (stock=3)
	const workers = 10
	var wg sync.WaitGroup
	barrier := make(chan struct{})

	var created atomic.Int32
	var depleted atomic.Int32
	var serverErrs atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			day := time.Now().UTC().AddDate(0, 0, 20+idx).Format("2006-01-02")
			res, body := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
				"customerName": "Race Package Holder",
				"serviceId":    4,
				"specialistId": 3,
				"roomId":       3,
				"packageId":    pkgID,
				"startAt":      day + "T10:00:00Z",
			})
			switch {
			case res.StatusCode == http.StatusCreated:
				created.Add(1)
			case res.StatusCode == http.StatusConflict && body["conflictDimension"] == "PACKAGE_DEPLETED":
				depleted.Add(1)
			case res.StatusCode >= 500:
				serverErrs.Add(1)
			}
		}(i)
	}

	close(barrier)
	wg.Wait()

	if created.Load() != 3 || depleted.Load() != 7 || serverErrs.Load() != 0 {
		t.Fatalf("10-way package depletion race failed: created=%d depleted=%d serverErrs=%d",
			created.Load(), depleted.Load(), serverErrs.Load())
	}

	// Verify final remaining_sessions == 0 (never negative) and exact 4 ledger entries (+3, -1, -1, -1)
	_, pData := env.doJSON(t, http.MethodGet, "/v1/packages", deskTok, nil)
	pkgs := pData["packages"].([]any)
	found := false
	for _, raw := range pkgs {
		p := raw.(map[string]any)
		if int(p["id"].(float64)) == pkgID {
			found = true
			if int(p["remainingSessions"].(float64)) != 0 {
				t.Fatalf("expected remainingSessions=0, got %v", p["remainingSessions"])
			}
			ledger := p["ledger"].([]any)
			if len(ledger) != 4 {
				t.Fatalf("expected 4 ledger entries (1 purchase + 3 deductions), got %d", len(ledger))
			}
		}
	}
	if !found {
		t.Fatalf("package %d not found after race", pkgID)
	}
}
