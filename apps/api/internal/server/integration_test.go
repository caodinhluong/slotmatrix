package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/caodinhluong/slotmatrix/internal/db"
	"github.com/caodinhluong/slotmatrix/internal/server"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type testEnv struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	ts   *httptest.Server
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dbURL := os.Getenv("SLOTMATRIX_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("SLOTMATRIX_TEST_DB_URL not set; skipping real Postgres/Redis integration test")
	}
	redisAddr := os.Getenv("SLOTMATRIX_TEST_REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "127.0.0.1:6383"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	if err := db.ResetAndReseed(ctx, pool); err != nil {
		pool.Close()
		t.Fatalf("ResetAndReseed: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr})
	if err := rdb.Ping(ctx).Err(); err != nil {
		pool.Close()
		t.Fatalf("redis ping (%s): %v", redisAddr, err)
	}
	_ = rdb.FlushDB(ctx).Err()

	srv := server.New(pool, rdb, "integration-test-jwt-secret")
	ts := httptest.NewServer(srv.Handler())

	t.Cleanup(func() {
		ts.Close()
		_ = rdb.Close()
		pool.Close()
	})
	return &testEnv{pool: pool, rdb: rdb, ts: ts}
}

func (e *testEnv) doJSON(t *testing.T, method, path, token string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()

	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return res, parsed
}

func (e *testEnv) login(t *testing.T, email, password string) string {
	t.Helper()
	res, data := e.doJSON(t, http.MethodPost, "/v1/auth/login", "", map[string]string{
		"email":    email,
		"password": password,
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login %s failed: HTTP %d (%v)", email, res.StatusCode, data)
	}
	return data["token"].(string)
}

func TestIntegration_HealthAndThreeTierRBAC(t *testing.T) {
	env := setupTestEnv(t)

	// /health is public and proves btree_gist + Redis active
	res, health := env.doJSON(t, http.MethodGet, "/health", "", nil)
	if res.StatusCode != 200 || health["btreeGist"] != true || health["redisLock"] != true {
		t.Fatalf("unexpected /health: status=%d body=%v", res.StatusCode, health)
	}

	// Unauthenticated protected endpoints return 401
	for _, path := range []string{"/v1/resources", "/v1/bookings", "/v1/packages", "/v1/analytics/utilization"} {
		r, _ := env.doJSON(t, http.MethodGet, path, "", nil)
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s without token, got %d", path, r.StatusCode)
		}
	}

	viewerTok := env.login(t, "viewer@slotmatrix.dev", "Viewer@2026")
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")
	adminTok := env.login(t, "admin@slotmatrix.dev", "Admin@2026")

	// Viewer can read resources/bookings/analytics
	if r, _ := env.doJSON(t, http.MethodGet, "/v1/resources", viewerTok, nil); r.StatusCode != 200 {
		t.Fatalf("viewer /v1/resources expected 200, got %d", r.StatusCode)
	}
	// Viewer cannot create bookings, waitlist, race-test, or view audit-logs (403)
	if r, _ := env.doJSON(t, http.MethodPost, "/v1/bookings", viewerTok, map[string]any{}); r.StatusCode != 403 {
		t.Fatalf("viewer POST /v1/bookings expected 403, got %d", r.StatusCode)
	}
	if r, _ := env.doJSON(t, http.MethodGet, "/v1/audit-logs", viewerTok, nil); r.StatusCode != 403 {
		t.Fatalf("viewer /v1/audit-logs expected 403, got %d", r.StatusCode)
	}

	// Receptionist cannot run race-test or read audit-logs (403)
	if r, _ := env.doJSON(t, http.MethodPost, "/v1/bookings/race-test", deskTok, map[string]any{"concurrency": 5}); r.StatusCode != 403 {
		t.Fatalf("receptionist race-test expected 403, got %d", r.StatusCode)
	}
	if r, _ := env.doJSON(t, http.MethodGet, "/v1/audit-logs", deskTok, nil); r.StatusCode != 403 {
		t.Fatalf("receptionist audit-logs expected 403, got %d", r.StatusCode)
	}

	// Clinic Admin can access audit-logs and /v1/auth/me
	if r, _ := env.doJSON(t, http.MethodGet, "/v1/audit-logs", adminTok, nil); r.StatusCode != 200 {
		t.Fatalf("admin audit-logs expected 200, got %d", r.StatusCode)
	}
	if r, me := env.doJSON(t, http.MethodGet, "/v1/auth/me", adminTok, nil); r.StatusCode != 200 || me["role"] != "CLINIC_ADMIN" {
		t.Fatalf("admin /me unexpected: %d %v", r.StatusCode, me)
	}
}

func TestIntegration_3DOverlapAndBufferExclusionAcrossAllDimensions(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")

	// Pick a clean future date to avoid colliding with today's seeded bookings
	day := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	eq1 := 1
	eq2 := 2

	// 1) Base booking: 14:00..14:45 + 15m buffer (15:00) on Spec #1 + Room #1 + PicoSure #1
	r1, b1 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Patient Alpha",
		"serviceId":    1,
		"specialistId": 1,
		"roomId":       1,
		"equipmentId":  eq1,
		"startAt":      day + "T14:00:00Z",
	})
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("base booking failed: %d %v", r1.StatusCode, b1)
	}

	// 2) Equipment conflict (14:30, different spec #2 & room #2, SAME PicoSure #1) -> 409 EQUIPMENT_CONFLICT
	r2, b2 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Patient Equip Clash",
		"serviceId":    1,
		"specialistId": 2,
		"roomId":       2,
		"equipmentId":  eq1,
		"startAt":      day + "T14:30:00Z",
	})
	if r2.StatusCode != http.StatusConflict || b2["conflictDimension"] != "EQUIPMENT_CONFLICT" {
		t.Fatalf("expected 409 EQUIPMENT_CONFLICT, got %d %v", r2.StatusCode, b2)
	}

	// 3) Sterilization buffer conflict (14:50 falls inside 14:45..15:00 buffer!) -> 409
	r3, b3 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Patient Buffer Clash",
		"serviceId":    1,
		"specialistId": 2,
		"roomId":       2,
		"equipmentId":  eq1,
		"startAt":      day + "T14:50:00Z",
	})
	if r3.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 inside sterilization buffer, got %d %v", r3.StatusCode, b3)
	}

	// 4) Specialist conflict (14:15, SAME Dr. Chau #1 on different Room #3 + Ultherapy #2) -> 409 SPECIALIST_CONFLICT
	r4, b4 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Patient Spec Clash",
		"serviceId":    2,
		"specialistId": 1,
		"roomId":       3,
		"equipmentId":  eq2,
		"startAt":      day + "T14:15:00Z",
	})
	if r4.StatusCode != http.StatusConflict || b4["conflictDimension"] != "SPECIALIST_CONFLICT" {
		t.Fatalf("expected 409 SPECIALIST_CONFLICT, got %d %v", r4.StatusCode, b4)
	}

	// 5) Exact contiguous slot right at 15:00 (when [14:00, 15:00) half-open range ends) -> 201 Created!
	r5, b5 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Patient Contiguous OK",
		"serviceId":    1,
		"specialistId": 1,
		"roomId":       1,
		"equipmentId":  eq1,
		"startAt":      day + "T15:00:00Z",
	})
	if r5.StatusCode != http.StatusCreated {
		t.Fatalf("expected contiguous 15:00 slot to succeed, got %d %v", r5.StatusCode, b5)
	}
}

func TestIntegration_AtomicRescheduleSuccessAndConflictSafety(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")
	day := time.Now().UTC().AddDate(0, 0, 4).Format("2006-01-02")

	// Create booking A at 10:00 and booking B at 12:00 on PicoSure #1
	rA, dA := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Client A",
		"serviceId":    1,
		"specialistId": 1,
		"roomId":       1,
		"equipmentId":  1,
		"startAt":      day + "T10:00:00Z",
	})
	if rA.StatusCode != 201 {
		t.Fatalf("create A failed: %d %v", rA.StatusCode, dA)
	}
	idA := int(dA["booking"].(map[string]any)["id"].(float64))

	rB, dB := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Client B",
		"serviceId":    1,
		"specialistId": 2,
		"roomId":       2,
		"equipmentId":  1,
		"startAt":      day + "T12:00:00Z",
	})
	if rB.StatusCode != 201 {
		t.Fatalf("create B failed: %d %v", rB.StatusCode, dB)
	}

	// Reschedule A onto B's occupied 12:00 slot -> 409 Conflict (btree_gist preserves A at 10:00!)
	rClash, dClash := env.doJSON(t, http.MethodPatch, fmt.Sprintf("/v1/bookings/%d/reschedule", idA), deskTok, map[string]any{
		"startAt": day + "T12:00:00Z",
	})
	if rClash.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 rescheduling into occupied slot, got %d %v", rClash.StatusCode, dClash)
	}

	// Reschedule A to free 16:00 slot (Room #2) -> 200 OK
	newRoom := 2
	rMove, dMove := env.doJSON(t, http.MethodPatch, fmt.Sprintf("/v1/bookings/%d/reschedule", idA), deskTok, map[string]any{
		"startAt": day + "T16:00:00Z",
		"roomId":  newRoom,
		"notes":   "Patient requested late afternoon",
	})
	if rMove.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 atomic reschedule, got %d %v", rMove.StatusCode, dMove)
	}

	// Original 10:00 slot is now freed and bookable!
	rRebook, dRebook := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Client C (Reclaimed 10:00)",
		"serviceId":    1,
		"specialistId": 1,
		"roomId":       1,
		"equipmentId":  1,
		"startAt":      day + "T10:00:00Z",
	})
	if rRebook.StatusCode != http.StatusCreated {
		t.Fatalf("expected reclaimed 10:00 slot to succeed, got %d %v", rRebook.StatusCode, dRebook)
	}
}

func TestIntegration_PackageSaleRefundForfeitAndCommissions(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")

	// 1) Sell new 2-session facial package (Service #4)
	rPkg, dPkg := env.doJSON(t, http.MethodPost, "/v1/packages", deskTok, map[string]any{
		"customerName":       "Pham Gia Han",
		"customerPhone":      "0909-555-888",
		"serviceId":          4,
		"packageName":        "2-Session HydraClinical VIP",
		"totalSessions":      2,
		"pricePerSessionVnd": 1000000,
	})
	if rPkg.StatusCode != http.StatusCreated {
		t.Fatalf("create package failed: %d %v", rPkg.StatusCode, dPkg)
	}
	pkgID := int(dPkg["package"].(map[string]any)["id"].(float64))

	// 2) Early booking (+48h) -> cancel -> refunded (>=2h policy)
	earlyStart := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Minute)
	r1, b1 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName":   "Pham Gia Han",
		"consultantName": "Ms. Yen (Sales)",
		"serviceId":      4,
		"specialistId":   3,
		"roomId":         3,
		"packageId":      pkgID,
		"startAt":        earlyStart.Format(time.RFC3339),
	})
	if r1.StatusCode != 201 {
		t.Fatalf("early package booking failed: %d %v", r1.StatusCode, b1)
	}
	id1 := int(b1["booking"].(map[string]any)["id"].(float64))

	rc1, dc1 := env.doJSON(t, http.MethodPost, fmt.Sprintf("/v1/bookings/%d/cancel", id1), deskTok, nil)
	if rc1.StatusCode != 200 || dc1["packageRefunded"] != true {
		t.Fatalf("expected early cancel packageRefunded=true, got %d %v", rc1.StatusCode, dc1)
	}

	// 3) Late booking (+30m) -> cancel -> forfeited (<2h policy)
	lateStart := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Minute)
	r2, b2 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Pham Gia Han",
		"serviceId":    4,
		"specialistId": 4,
		"roomId":       3,
		"packageId":    pkgID,
		"startAt":      lateStart.Format(time.RFC3339),
	})
	if r2.StatusCode != 201 {
		t.Fatalf("late package booking failed: %d %v", r2.StatusCode, b2)
	}
	id2 := int(b2["booking"].(map[string]any)["id"].(float64))

	rc2, dc2 := env.doJSON(t, http.MethodPost, fmt.Sprintf("/v1/bookings/%d/cancel", id2), deskTok, nil)
	if rc2.StatusCode != 200 || dc2["packageRefunded"] != false {
		t.Fatalf("expected late cancel packageRefunded=false, got %d %v", rc2.StatusCode, dc2)
	}

	// 4) Book final session & complete -> Specialist (18% of 1,000,000 = 180,000) + Consultant (5% = 50,000)
	finalStart := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Minute)
	r3, b3 := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName":   "Pham Gia Han",
		"consultantName": "Ms. Yen (Sales)",
		"serviceId":      4,
		"specialistId":   3, // Le Thanh Ngan, 18% commission
		"roomId":         3,
		"packageId":      pkgID,
		"startAt":        finalStart.Format(time.RFC3339),
	})
	if r3.StatusCode != 201 {
		t.Fatalf("final package booking failed: %d %v", r3.StatusCode, b3)
	}
	id3 := int(b3["booking"].(map[string]any)["id"].(float64))

	rComp, dComp := env.doJSON(t, http.MethodPost, fmt.Sprintf("/v1/bookings/%d/complete", id3), deskTok, nil)
	if rComp.StatusCode != 200 {
		t.Fatalf("complete booking failed: %d %v", rComp.StatusCode, dComp)
	}
	if int64(dComp["specialistAmountVnd"].(float64)) != 180000 || int64(dComp["consultantAmountVnd"].(float64)) != 50000 {
		t.Fatalf("unexpected commission split: %v", dComp)
	}
}

func TestIntegration_WaitlistAutoMatchOnCancel(t *testing.T) {
	env := setupTestEnv(t)
	deskTok := env.login(t, "desk@slotmatrix.dev", "Desk@2026")
	targetDate := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")

	// Queue VIP waitlist client for Service #1 on targetDate
	rw, dw := env.doJSON(t, http.MethodPost, "/v1/waitlist", deskTok, map[string]any{
		"customerName":    "VIP Waitlist Client",
		"customerPhone":   "0901-999-000",
		"serviceId":       1,
		"preferredDate":   targetDate,
		"preferredWindow": "AFTERNOON",
		"notes":           "Notify immediately on opening",
	})
	if rw.StatusCode != http.StatusCreated {
		t.Fatalf("create waitlist failed: %d %v", rw.StatusCode, dw)
	}
	wlID := int(dw["entry"].(map[string]any)["id"].(float64))

	// Book Service #1 on targetDate and cancel it -> waitlistMatches returns VIP Waitlist Client
	rb, dbResp := env.doJSON(t, http.MethodPost, "/v1/bookings", deskTok, map[string]any{
		"customerName": "Original Holder",
		"serviceId":    1,
		"specialistId": 1,
		"roomId":       1,
		"equipmentId":  1,
		"startAt":      targetDate + "T14:00:00Z",
	})
	if rb.StatusCode != 201 {
		t.Fatalf("booking failed: %d %v", rb.StatusCode, dbResp)
	}
	bID := int(dbResp["booking"].(map[string]any)["id"].(float64))

	rc, dc := env.doJSON(t, http.MethodPost, fmt.Sprintf("/v1/bookings/%d/cancel", bID), deskTok, nil)
	if rc.StatusCode != 200 {
		t.Fatalf("cancel failed: %d %v", rc.StatusCode, dc)
	}
	matches, _ := dc["waitlistMatches"].([]any)
	if len(matches) != 1 || matches[0].(map[string]any)["customerName"] != "VIP Waitlist Client" {
		t.Fatalf("expected 1 waitlist match for VIP Waitlist Client, got %v", dc["waitlistMatches"])
	}

	// Cancel waitlist entry cleanly
	rDel, _ := env.doJSON(t, http.MethodPost, fmt.Sprintf("/v1/waitlist/%d/cancel", wlID), deskTok, nil)
	if rDel.StatusCode != 200 {
		t.Fatalf("cancel waitlist failed: %d", rDel.StatusCode)
	}
}

func TestIntegration_UtilizationAnalyticsCSVAndLiveSSE(t *testing.T) {
	env := setupTestEnv(t)
	adminTok := env.login(t, "admin@slotmatrix.dev", "Admin@2026")

	// 1) Utilization analytics
	ru, du := env.doJSON(t, http.MethodGet, "/v1/analytics/utilization", adminTok, nil)
	if ru.StatusCode != 200 || int(du["activeBookingsCount"].(float64)) != 4 {
		t.Fatalf("unexpected utilization report: %d %v", ru.StatusCode, du)
	}

	// 2) Bookings & Commissions CSV export
	for _, ep := range []struct {
		path   string
		header string
	}{
		{"/v1/bookings/export.csv", "booking_code,customer_name,service_name"},
		{"/v1/commissions/export.csv", "booking_code,recipient_name,recipient_role"},
	} {
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+ep.path, nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", ep.path, err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "text/csv") || !strings.Contains(string(raw), ep.header) {
			t.Fatalf("invalid CSV on %s: status=%d ct=%s body=%s", ep.path, res.StatusCode, res.Header.Get("Content-Type"), string(raw))
		}
	}

	// 3) Live SSE Stream receives real-time WAITLIST_ADDED push
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, env.ts.URL+"/v1/events/stream?token="+adminTok, nil)
	sseRes, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseRes.Body.Close()

	reader := bufio.NewReader(sseRes.Body)
	line1, _ := reader.ReadString('\n')
	line2, _ := reader.ReadString('\n')
	_, _ = reader.ReadString('\n') // blank line
	if !strings.HasPrefix(line1, "event: connected") || !strings.Contains(line2, "admin@slotmatrix.dev") {
		t.Fatalf("unexpected SSE handshake: %q %q", line1, line2)
	}

	// Trigger live mutation
	rw, _ := env.doJSON(t, http.MethodPost, "/v1/waitlist", adminTok, map[string]any{
		"customerName": "SSE Probe Patient",
		"serviceId":    1,
	})
	if rw.StatusCode != 201 {
		t.Fatalf("waitlist SSE trigger failed: %d", rw.StatusCode)
	}

	var gotEvent, gotData string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("SSE read error waiting for live event: %v", err)
		}
		if strings.HasPrefix(line, "event: slotmatrix_event") {
			gotEvent = strings.TrimSpace(line)
		} else if strings.HasPrefix(line, "data: ") && gotEvent != "" {
			gotData = strings.TrimSpace(line)
			break
		}
	}
	if !strings.Contains(gotData, "WAITLIST_ADDED") {
		t.Fatalf("expected WAITLIST_ADDED in SSE payload, got %q", gotData)
	}
}
