package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caodinhluong/slotmatrix/internal/db"
	"github.com/caodinhluong/slotmatrix/internal/engine"
	"github.com/caodinhluong/slotmatrix/internal/lock"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type Server struct {
	pool  *pgxpool.Pool
	redis *redis.Client
	seq   atomic.Int64
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	ctx := context.Background()
	port := envOr("API_PORT", "8085")
	dbURL := envOr("DATABASE_URL", "postgres://slotmatrix:slotmatrix_dev@localhost:5440/slotmatrix?sslmode=disable")
	redisAddr := envOr("REDIS_ADDR", "localhost:6383")
	autoSeed := strings.ToLower(envOr("AUTO_SEED", "true")) != "false"

	var pool *pgxpool.Pool
	var err error
	for attempt := 1; attempt <= 20; attempt++ {
		pool, err = pgxpool.New(ctx, dbURL)
		if err == nil {
			if pingErr := pool.Ping(ctx); pingErr == nil {
				break
			}
			pool.Close()
		}
		log.Printf("waiting for postgres (%d/20)...", attempt)
		time.Sleep(time.Second)
	}
	if err != nil {
		log.Fatalf("postgres init failed: %v", err)
	}
	defer pool.Close()

	if err := db.InitAndSeed(ctx, pool, autoSeed); err != nil {
		log.Fatalf("schema/seed failed: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr})
	if err := rdb.Ping(ctx).Err(); err != nil {
		log.Printf("warning: redis unavailable (%v) — falling back to PostgreSQL btree_gist only", err)
		rdb = nil
	}

	srv := &Server{pool: pool, redis: rdb}
	srv.seq.Store(time.Now().Unix() % 100000)

	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)

	r.Get("/health", srv.handleHealth)
	r.Get("/v1/resources", srv.handleResources)
	r.Get("/v1/availability", srv.handleAvailability)
	r.Get("/v1/bookings", srv.handleListBookings)
	r.Post("/v1/bookings", srv.handleCreateBooking)
	r.Post("/v1/bookings/{id}/complete", srv.handleCompleteBooking)
	r.Post("/v1/bookings/{id}/cancel", srv.handleCancelBooking)
	r.Post("/v1/bookings/race-test", srv.handleRaceTest)
	r.Get("/v1/packages", srv.handleListPackages)
	r.Get("/v1/commissions", srv.handleListCommissions)

	log.Printf("SlotMatrix Go API listening on :%s", port)
	if err := http.ListenAndServe(":"+port, r); err != nil {
		log.Fatal(err)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var gistExt bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname = 'btree_gist')`).Scan(&gistExt)

	var bookingsCount, packagesCount int
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bookings`).Scan(&bookingsCount)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM customer_packages`).Scan(&packagesCount)

	redisOK := s.redis != nil && s.redis.Ping(ctx).Err() == nil
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"database":      "connected",
		"btreeGist":     gistExt,
		"redisLock":     redisOK,
		"bookingsCount": bookingsCount,
		"packagesCount": packagesCount,
	})
}

func (s *Server) handleResources(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	type specDTO struct {
		ID             int      `json:"id"`
		Name           string   `json:"name"`
		Title          string   `json:"title"`
		SkillTags      []string `json:"skillTags"`
		CommissionRate float64  `json:"commissionRate"`
		ColorHex       string   `json:"colorHex"`
	}
	type roomDTO struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		RoomType string `json:"roomType"`
		Floor    string `json:"floor"`
	}
	type equipDTO struct {
		ID            int    `json:"id"`
		Name          string `json:"name"`
		EquipmentType string `json:"equipmentType"`
		SerialCode    string `json:"serialCode"`
	}
	type svcDTO struct {
		ID                int    `json:"id"`
		Name              string `json:"name"`
		Category          string `json:"category"`
		DurationMinutes   int    `json:"durationMinutes"`
		BufferMinutes     int    `json:"bufferMinutes"`
		RequiredSkillTag  string `json:"requiredSkillTag"`
		RequiredRoomType  string `json:"requiredRoomType"`
		RequiredEquipType string `json:"requiredEquipType"`
		PriceVND          int64  `json:"priceVnd"`
	}

	specs := []specDTO{}
	rows, err := s.pool.Query(ctx, `SELECT id, name, title, skill_tags, commission_rate, color_hex FROM specialists ORDER BY id`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	for rows.Next() {
		var x specDTO
		if err := rows.Scan(&x.ID, &x.Name, &x.Title, &x.SkillTags, &x.CommissionRate, &x.ColorHex); err == nil {
			specs = append(specs, x)
		}
	}
	rows.Close()

	rooms := []roomDTO{}
	rows, _ = s.pool.Query(ctx, `SELECT id, name, room_type, floor FROM rooms ORDER BY id`)
	for rows.Next() {
		var x roomDTO
		if err := rows.Scan(&x.ID, &x.Name, &x.RoomType, &x.Floor); err == nil {
			rooms = append(rooms, x)
		}
	}
	rows.Close()

	equips := []equipDTO{}
	rows, _ = s.pool.Query(ctx, `SELECT id, name, equipment_type, serial_code FROM equipment ORDER BY id`)
	for rows.Next() {
		var x equipDTO
		if err := rows.Scan(&x.ID, &x.Name, &x.EquipmentType, &x.SerialCode); err == nil {
			equips = append(equips, x)
		}
	}
	rows.Close()

	svcs := []svcDTO{}
	rows, _ = s.pool.Query(ctx, `SELECT id, name, category, duration_minutes, buffer_minutes, required_skill_tag, required_room_type, required_equip_type, price_vnd FROM services ORDER BY id`)
	for rows.Next() {
		var x svcDTO
		if err := rows.Scan(&x.ID, &x.Name, &x.Category, &x.DurationMinutes, &x.BufferMinutes, &x.RequiredSkillTag, &x.RequiredRoomType, &x.RequiredEquipType, &x.PriceVND); err == nil {
			svcs = append(svcs, x)
		}
	}
	rows.Close()

	writeJSON(w, http.StatusOK, map[string]any{
		"specialists": specs,
		"rooms":       rooms,
		"equipment":   equips,
		"services":    svcs,
	})
}

func parseDateOrToday(raw string) time.Time {
	if raw != "" {
		if t, err := time.Parse("2006-01-02", raw); err == nil {
			return t.UTC()
		}
	}
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Server) handleAvailability(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	serviceID, err := strconv.Atoi(r.URL.Query().Get("serviceId"))
	if err != nil || serviceID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "serviceId query param is required"})
		return
	}
	var filterSpecID *int
	if rawSpec := r.URL.Query().Get("specialistId"); rawSpec != "" {
		if id, err := strconv.Atoi(rawSpec); err == nil && id > 0 {
			filterSpecID = &id
		}
	}

	day := parseDateOrToday(r.URL.Query().Get("date"))
	dayStart := day.Add(9 * time.Hour)
	dayEnd := day.Add(19 * time.Hour)

	var svc engine.ServiceSpec
	err = s.pool.QueryRow(ctx, `
		SELECT id, name, duration_minutes, buffer_minutes, required_skill_tag, required_room_type, required_equip_type, price_vnd
		FROM services WHERE id = $1
	`, serviceID).Scan(&svc.ID, &svc.Name, &svc.DurationMinutes, &svc.BufferMinutes, &svc.RequiredSkillTag, &svc.RequiredRoomType, &svc.RequiredEquipType, &svc.PriceVND)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "service not found"})
		return
	}

	var specs []engine.SpecialistCandidate
	rows, _ := s.pool.Query(ctx, `SELECT id, name, skill_tags, commission_rate FROM specialists ORDER BY id`)
	for rows.Next() {
		var x engine.SpecialistCandidate
		_ = rows.Scan(&x.ID, &x.Name, &x.SkillTags, &x.CommissionRate)
		specs = append(specs, x)
	}
	rows.Close()

	var rooms []engine.RoomCandidate
	rows, _ = s.pool.Query(ctx, `SELECT id, name, room_type FROM rooms ORDER BY id`)
	for rows.Next() {
		var x engine.RoomCandidate
		_ = rows.Scan(&x.ID, &x.Name, &x.RoomType)
		rooms = append(rooms, x)
	}
	rows.Close()

	var equips []engine.EquipmentCandidate
	rows, _ = s.pool.Query(ctx, `SELECT id, name, equipment_type FROM equipment ORDER BY id`)
	for rows.Next() {
		var x engine.EquipmentCandidate
		_ = rows.Scan(&x.ID, &x.Name, &x.EquipmentType)
		equips = append(equips, x)
	}
	rows.Close()

	var occupied []engine.ExistingReservation
	rows, _ = s.pool.Query(ctx, `
		SELECT specialist_id, room_id, equipment_id, start_at, buffer_end_at
		FROM bookings
		WHERE status IN ('CONFIRMED', 'COMPLETED')
		  AND start_at < $2 AND buffer_end_at > $1
	`, dayStart, dayEnd)
	for rows.Next() {
		var res engine.ExistingReservation
		_ = rows.Scan(&res.SpecialistID, &res.RoomID, &res.EquipmentID, &res.Occupied.Start, &res.Occupied.End)
		occupied = append(occupied, res)
	}
	rows.Close()

	slots := engine.FindAvailable3DSlots(dayStart, dayEnd, 30, svc, specs, rooms, equips, occupied, filterSpecID)
	writeJSON(w, http.StatusOK, map[string]any{
		"date":    day.Format("2006-01-02"),
		"service": svc,
		"slots":   slots,
	})
}

func (s *Server) handleListBookings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dateParam := r.URL.Query().Get("date")

	query := `
		SELECT
			b.id, b.booking_code, b.customer_name, b.customer_phone, b.consultant_name,
			b.service_id, sv.name, sv.duration_minutes, sv.buffer_minutes,
			b.specialist_id, sp.name, sp.color_hex,
			b.room_id, rm.name,
			b.equipment_id, COALESCE(eq.name, ''),
			b.package_id,
			b.start_at, b.end_at, b.buffer_end_at,
			b.session_value_vnd, b.status, b.notes, b.created_at
		FROM bookings b
		JOIN services sv ON sv.id = b.service_id
		JOIN specialists sp ON sp.id = b.specialist_id
		JOIN rooms rm ON rm.id = b.room_id
		LEFT JOIN equipment eq ON eq.id = b.equipment_id
	`
	var rows pgx.Rows
	var err error
	if dateParam != "" {
		day := parseDateOrToday(dateParam)
		rows, err = s.pool.Query(ctx, query+` WHERE b.start_at >= $1 AND b.start_at < $2 ORDER BY b.start_at ASC`, day, day.Add(24*time.Hour))
	} else {
		rows, err = s.pool.Query(ctx, query+` ORDER BY b.start_at ASC`)
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	type bookingDTO struct {
		ID              int       `json:"id"`
		BookingCode     string    `json:"bookingCode"`
		CustomerName    string    `json:"customerName"`
		CustomerPhone   string    `json:"customerPhone"`
		ConsultantName  string    `json:"consultantName"`
		ServiceID       int       `json:"serviceId"`
		ServiceName     string    `json:"serviceName"`
		DurationMinutes int       `json:"durationMinutes"`
		BufferMinutes   int       `json:"bufferMinutes"`
		SpecialistID    int       `json:"specialistId"`
		SpecialistName  string    `json:"specialistName"`
		SpecialistColor string    `json:"specialistColor"`
		RoomID          int       `json:"roomId"`
		RoomName        string    `json:"roomName"`
		EquipmentID     *int      `json:"equipmentId"`
		EquipmentName   string    `json:"equipmentName"`
		PackageID       *int      `json:"packageId"`
		StartAt         time.Time `json:"startAt"`
		EndAt           time.Time `json:"endAt"`
		BufferEndAt     time.Time `json:"bufferEndAt"`
		SessionValueVND int64     `json:"sessionValueVnd"`
		Status          string    `json:"status"`
		Notes           string    `json:"notes"`
		CreatedAt       time.Time `json:"createdAt"`
	}

	items := []bookingDTO{}
	for rows.Next() {
		var b bookingDTO
		if err := rows.Scan(
			&b.ID, &b.BookingCode, &b.CustomerName, &b.CustomerPhone, &b.ConsultantName,
			&b.ServiceID, &b.ServiceName, &b.DurationMinutes, &b.BufferMinutes,
			&b.SpecialistID, &b.SpecialistName, &b.SpecialistColor,
			&b.RoomID, &b.RoomName,
			&b.EquipmentID, &b.EquipmentName,
			&b.PackageID,
			&b.StartAt, &b.EndAt, &b.BufferEndAt,
			&b.SessionValueVND, &b.Status, &b.Notes, &b.CreatedAt,
		); err == nil {
			items = append(items, b)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookings": items})
}

type createBookingReq struct {
	CustomerName    string `json:"customerName"`
	CustomerPhone   string `json:"customerPhone"`
	ConsultantName  string `json:"consultantName"`
	ServiceID       int    `json:"serviceId"`
	SpecialistID    int    `json:"specialistId"`
	RoomID          int    `json:"roomId"`
	EquipmentID     *int   `json:"equipmentId"`
	PackageID       *int   `json:"packageId"`
	StartAt         string `json:"startAt"` // RFC3339
	Notes           string `json:"notes"`
	BypassRedisLock bool   `json:"bypassRedisLock"` // For race-test proving DB btree_gist safety even without Redis
}

type bookingConflictError struct {
	Layer     string
	Dimension string
	Detail    string
}

func (e *bookingConflictError) Error() string { return e.Detail }

func (s *Server) createBookingAtomic(ctx context.Context, req createBookingReq) (int, string, int64, error) {
	if strings.TrimSpace(req.CustomerName) == "" || req.ServiceID <= 0 || req.SpecialistID <= 0 || req.RoomID <= 0 {
		return 0, "", 0, fmt.Errorf("customerName, serviceId, specialistId, and roomId are required")
	}
	startAt, err := time.Parse(time.RFC3339, req.StartAt)
	if err != nil {
		return 0, "", 0, fmt.Errorf("invalid RFC3339 startAt timestamp")
	}
	startAt = startAt.UTC()

	var durMin, bufMin int
	var reqEquipType string
	var svcPrice int64
	err = s.pool.QueryRow(ctx, `
		SELECT duration_minutes, buffer_minutes, required_equip_type, price_vnd
		FROM services WHERE id = $1
	`, req.ServiceID).Scan(&durMin, &bufMin, &reqEquipType, &svcPrice)
	if err != nil {
		return 0, "", 0, fmt.Errorf("service %d not found", req.ServiceID)
	}
	if reqEquipType != "" && req.EquipmentID == nil {
		return 0, "", 0, fmt.Errorf("service requires equipment of type %s", reqEquipType)
	}

	endAt := startAt.Add(time.Duration(durMin) * time.Minute)
	bufferEndAt := endAt.Add(time.Duration(bufMin) * time.Minute)

	// Layer 1: Ordered Multi-Key Redis Distributed Lock across Specialist + Room + Equipment
	if s.redis != nil && !req.BypassRedisLock {
		bucket := startAt.Format("20060102T1504")
		lockKeys := []string{
			fmt.Sprintf("slotlock:spec:%d:%s", req.SpecialistID, bucket),
			fmt.Sprintf("slotlock:room:%d:%s", req.RoomID, bucket),
		}
		if req.EquipmentID != nil {
			lockKeys = append(lockKeys, fmt.Sprintf("slotlock:equip:%d:%s", *req.EquipmentID, bucket))
		}
		ml, busyKey, lockErr := lock.AcquireOrderedLocks(ctx, s.redis, lockKeys, 3*time.Second)
		if lockErr != nil {
			return 0, "", 0, lockErr
		}
		if busyKey != "" {
			dim := "RESOURCE_LOCK"
			if strings.Contains(busyKey, ":spec:") {
				dim = "SPECIALIST_CONFLICT"
			} else if strings.Contains(busyKey, ":room:") {
				dim = "ROOM_CONFLICT"
			} else if strings.Contains(busyKey, ":equip:") {
				dim = "EQUIPMENT_CONFLICT"
			}
			return 0, "", 0, &bookingConflictError{
				Layer:     "redis_lock",
				Dimension: dim,
				Detail:    fmt.Sprintf("Concurrent checkout collision blocked at Redis lock (%s)", busyKey),
			}
		}
		defer ml.Release(ctx)
	}

	// Layer 2: PostgreSQL Serializable-Safe Transaction + btree_gist 3D Exclusion Constraints
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, "", 0, err
	}
	defer tx.Rollback(ctx)

	sessionValue := svcPrice
	var pkgRemainingAfter int
	if req.PackageID != nil {
		var pkgServiceID, rem int
		var perSessionVal int64
		err = tx.QueryRow(ctx, `
			SELECT service_id, remaining_sessions, price_per_session_vnd
			FROM customer_packages
			WHERE id = $1
			FOR UPDATE
		`, *req.PackageID).Scan(&pkgServiceID, &rem, &perSessionVal)
		if err != nil {
			return 0, "", 0, fmt.Errorf("package %d not found", *req.PackageID)
		}
		if pkgServiceID != req.ServiceID {
			return 0, "", 0, fmt.Errorf("package %d is not valid for service %d", *req.PackageID, req.ServiceID)
		}
		if rem <= 0 {
			return 0, "", 0, fmt.Errorf("package %d has 0 remaining sessions", *req.PackageID)
		}
		sessionValue = perSessionVal
		pkgRemainingAfter = rem - 1
		_, err = tx.Exec(ctx, `UPDATE customer_packages SET remaining_sessions = $1 WHERE id = $2`, pkgRemainingAfter, *req.PackageID)
		if err != nil {
			return 0, "", 0, err
		}
	}

	code := fmt.Sprintf("SM-%s-%05d", startAt.Format("0102"), s.seq.Add(1))
	var bookingID int
	err = tx.QueryRow(ctx, `
		INSERT INTO bookings (
			booking_code, customer_name, customer_phone, consultant_name,
			service_id, specialist_id, room_id, equipment_id, package_id,
			start_at, end_at, buffer_end_at, session_value_vnd, status, notes
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'CONFIRMED',$14)
		RETURNING id
	`, code, strings.TrimSpace(req.CustomerName), strings.TrimSpace(req.CustomerPhone), strings.TrimSpace(req.ConsultantName),
		req.ServiceID, req.SpecialistID, req.RoomID, req.EquipmentID, req.PackageID,
		startAt, endAt, bufferEndAt, sessionValue, strings.TrimSpace(req.Notes)).Scan(&bookingID)

	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23P01" {
			dim := "3D_RESOURCE_CONFLICT"
			switch pgErr.ConstraintName {
			case "excl_specialist_time":
				dim = "SPECIALIST_CONFLICT"
			case "excl_room_time":
				dim = "ROOM_CONFLICT"
			case "excl_equipment_time":
				dim = "EQUIPMENT_CONFLICT"
			}
			return 0, "", 0, &bookingConflictError{
				Layer:     "postgres_btree_gist",
				Dimension: dim,
				Detail:    fmt.Sprintf("Double-booking rejected by PostgreSQL btree_gist constraint %s", pgErr.ConstraintName),
			}
		}
		return 0, "", 0, err
	}

	if req.PackageID != nil {
		_, err = tx.Exec(ctx, `
			INSERT INTO package_ledger_entries (package_id, booking_id, delta, reason, balance_after)
			VALUES ($1, $2, -1, $3, $4)
		`, *req.PackageID, bookingID, fmt.Sprintf("SESSION_USED (%s)", code), pkgRemainingAfter)
		if err != nil {
			return 0, "", 0, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, "", 0, err
	}
	return bookingID, code, sessionValue, nil
}

func (s *Server) handleCreateBooking(w http.ResponseWriter, r *http.Request) {
	var req createBookingReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	id, code, val, err := s.createBookingAtomic(r.Context(), req)
	if err != nil {
		var confErr *bookingConflictError
		if errors.As(err, &confErr) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":             confErr.Detail,
				"blockedByLayer":    confErr.Layer,
				"conflictDimension": confErr.Dimension,
			})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"booking": map[string]any{
			"id":              id,
			"bookingCode":     code,
			"sessionValueVnd": val,
			"status":          "CONFIRMED",
		},
	})
}

func (s *Server) handleCompleteBooking(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid booking id"})
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	var status, consultantName, specName string
	var specID int
	var sessionVal int64
	var specRate float64
	err = tx.QueryRow(ctx, `
		SELECT b.status, b.consultant_name, b.specialist_id, sp.name, sp.commission_rate, b.session_value_vnd
		FROM bookings b
		JOIN specialists sp ON sp.id = b.specialist_id
		WHERE b.id = $1
		FOR UPDATE OF b
	`, id).Scan(&status, &consultantName, &specID, &specName, &specRate, &sessionVal)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "booking not found"})
		return
	}
	if status != "CONFIRMED" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": fmt.Sprintf("cannot complete booking in status %s", status)})
		return
	}

	_, err = tx.Exec(ctx, `UPDATE bookings SET status = 'COMPLETED', completed_at = NOW() WHERE id = $1`, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	hasCons := strings.TrimSpace(consultantName) != ""
	calc := engine.ComputeCommissions(sessionVal, specRate, hasCons)

	_, err = tx.Exec(ctx, `
		INSERT INTO commission_entries (booking_id, recipient_name, recipient_role, specialist_id, base_value_vnd, rate, amount_vnd)
		VALUES ($1, $2, 'SPECIALIST', $3, $4, $5, $6)
	`, id, specName, specID, calc.BaseSessionValueVND, specRate, calc.SpecialistAmountVND)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	if hasCons && calc.ConsultantAmountVND > 0 {
		_, err = tx.Exec(ctx, `
			INSERT INTO commission_entries (booking_id, recipient_name, recipient_role, specialist_id, base_value_vnd, rate, amount_vnd)
			VALUES ($1, $2, 'CONSULTANT', NULL, $3, 0.05, $4)
		`, id, consultantName, calc.BaseSessionValueVND, calc.ConsultantAmountVND)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"bookingId":           id,
		"status":              "COMPLETED",
		"specialistAmountVnd": calc.SpecialistAmountVND,
		"consultantAmountVnd": calc.ConsultantAmountVND,
	})
}

func (s *Server) handleCancelBooking(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid booking id"})
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	var status, code string
	var pkgID *int
	var startAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT status, booking_code, package_id, start_at
		FROM bookings WHERE id = $1 FOR UPDATE
	`, id).Scan(&status, &code, &pkgID, &startAt)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "booking not found"})
		return
	}
	if status != "CONFIRMED" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": fmt.Sprintf("cannot cancel booking in status %s", status)})
		return
	}

	_, err = tx.Exec(ctx, `UPDATE bookings SET status = 'CANCELLED', cancelled_at = NOW() WHERE id = $1`, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	refunded := false
	if pkgID != nil {
		var rem int
		_ = tx.QueryRow(ctx, `SELECT remaining_sessions FROM customer_packages WHERE id = $1 FOR UPDATE`, *pkgID).Scan(&rem)
		if engine.EligibleForPackageRefund(startAt, time.Now().UTC()) {
			rem++
			refunded = true
			_, _ = tx.Exec(ctx, `UPDATE customer_packages SET remaining_sessions = $1 WHERE id = $2`, rem, *pkgID)
			_, _ = tx.Exec(ctx, `
				INSERT INTO package_ledger_entries (package_id, booking_id, delta, reason, balance_after)
				VALUES ($1, $2, 1, $3, $4)
			`, *pkgID, id, fmt.Sprintf("SESSION_REFUNDED (%s >=2h notice)", code), rem)
		} else {
			_, _ = tx.Exec(ctx, `
				INSERT INTO package_ledger_entries (package_id, booking_id, delta, reason, balance_after)
				VALUES ($1, $2, 0, $3, $4)
			`, *pkgID, id, fmt.Sprintf("LATE_CANCEL_FORFEITED (%s <2h notice)", code), rem)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"bookingId":       id,
		"status":          "CANCELLED",
		"packageRefunded": refunded,
		"slotReleased":    true,
	})
}

type raceTestReq struct {
	Concurrency     int    `json:"concurrency"`
	ServiceID       int    `json:"serviceId"`
	SpecialistID    int    `json:"specialistId"`
	RoomID          int    `json:"roomId"`
	EquipmentID     *int   `json:"equipmentId"`
	StartAt         string `json:"startAt"`
	BypassRedisLock bool   `json:"bypassRedisLock"`
}

func (s *Server) handleRaceTest(w http.ResponseWriter, r *http.Request) {
	var req raceTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if req.Concurrency < 2 {
		req.Concurrency = 15
	}
	if req.Concurrency > 50 {
		req.Concurrency = 50
	}

	started := time.Now()
	var wg sync.WaitGroup
	startBarrier := make(chan struct{})

	var winners atomic.Int32
	var redisBlocked atomic.Int32
	var pgGistBlocked atomic.Int32
	var otherErrors atomic.Int32
	var winnerCodeMu sync.Mutex
	winnerCodes := []string{}

	for i := 0; i < req.Concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startBarrier
			_, code, _, err := s.createBookingAtomic(r.Context(), createBookingReq{
				CustomerName:    fmt.Sprintf("Race Client #%02d", idx+1),
				CustomerPhone:   "0900-RACE-TEST",
				ServiceID:       req.ServiceID,
				SpecialistID:    req.SpecialistID,
				RoomID:          req.RoomID,
				EquipmentID:     req.EquipmentID,
				StartAt:         req.StartAt,
				Notes:           "Live concurrency stress-test goroutine",
				BypassRedisLock: req.BypassRedisLock,
			})
			if err == nil {
				winners.Add(1)
				winnerCodeMu.Lock()
				winnerCodes = append(winnerCodes, code)
				winnerCodeMu.Unlock()
				return
			}
			var confErr *bookingConflictError
			if errors.As(err, &confErr) {
				if confErr.Layer == "redis_lock" {
					redisBlocked.Add(1)
				} else {
					pgGistBlocked.Add(1)
				}
				return
			}
			otherErrors.Add(1)
		}(i)
	}

	// Release all N goroutines simultaneously
	close(startBarrier)
	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{
		"concurrency":             req.Concurrency,
		"bypassRedisLock":         req.BypassRedisLock,
		"winners":                 winners.Load(),
		"winnerBookingCodes":      winnerCodes,
		"blockedByRedisLock":      redisBlocked.Load(),
		"blockedByPostgresGist":   pgGistBlocked.Load(),
		"otherErrors":             otherErrors.Load(),
		"doubleBookingsPrevented": int(redisBlocked.Load() + pgGistBlocked.Load()),
		"elapsedMs":               time.Since(started).Milliseconds(),
	})
}

func (s *Server) handleListPackages(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type ledgerDTO struct {
		ID           int       `json:"id"`
		PackageID    int       `json:"packageId"`
		BookingID    *int      `json:"bookingId"`
		Delta        int       `json:"delta"`
		Reason       string    `json:"reason"`
		BalanceAfter int       `json:"balanceAfter"`
		CreatedAt    time.Time `json:"createdAt"`
	}
	type pkgDTO struct {
		ID                 int         `json:"id"`
		CustomerName       string      `json:"customerName"`
		CustomerPhone      string      `json:"customerPhone"`
		ServiceID          int         `json:"serviceId"`
		ServiceName        string      `json:"serviceName"`
		PackageName        string      `json:"packageName"`
		TotalSessions      int         `json:"totalSessions"`
		RemainingSessions  int         `json:"remainingSessions"`
		PricePerSessionVND int64       `json:"pricePerSessionVnd"`
		Ledger             []ledgerDTO `json:"ledger"`
	}

	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.customer_name, p.customer_phone, p.service_id, s.name, p.package_name,
		       p.total_sessions, p.remaining_sessions, p.price_per_session_vnd
		FROM customer_packages p
		JOIN services s ON s.id = p.service_id
		ORDER BY p.id
	`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	pkgs := []pkgDTO{}
	pkgIdx := map[int]int{}
	for rows.Next() {
		var p pkgDTO
		if err := rows.Scan(&p.ID, &p.CustomerName, &p.CustomerPhone, &p.ServiceID, &p.ServiceName, &p.PackageName, &p.TotalSessions, &p.RemainingSessions, &p.PricePerSessionVND); err == nil {
			p.Ledger = []ledgerDTO{}
			pkgIdx[p.ID] = len(pkgs)
			pkgs = append(pkgs, p)
		}
	}

	lrows, _ := s.pool.Query(ctx, `
		SELECT id, package_id, booking_id, delta, reason, balance_after, created_at
		FROM package_ledger_entries
		ORDER BY created_at DESC, id DESC
	`)
	if lrows != nil {
		defer lrows.Close()
		for lrows.Next() {
			var l ledgerDTO
			if err := lrows.Scan(&l.ID, &l.PackageID, &l.BookingID, &l.Delta, &l.Reason, &l.BalanceAfter, &l.CreatedAt); err == nil {
				if idx, ok := pkgIdx[l.PackageID]; ok {
					pkgs[idx].Ledger = append(pkgs[idx].Ledger, l)
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"packages": pkgs})
}

func (s *Server) handleListCommissions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type entryDTO struct {
		ID            int       `json:"id"`
		BookingID     int       `json:"bookingId"`
		BookingCode   string    `json:"bookingCode"`
		RecipientName string    `json:"recipientName"`
		RecipientRole string    `json:"recipientRole"`
		BaseValueVND  int64     `json:"baseValueVnd"`
		Rate          float64   `json:"rate"`
		AmountVND     int64     `json:"amountVnd"`
		CreatedAt     time.Time `json:"createdAt"`
	}
	type summaryDTO struct {
		RecipientName string `json:"recipientName"`
		RecipientRole string `json:"recipientRole"`
		EntriesCount  int    `json:"entriesCount"`
		TotalVND      int64  `json:"totalVnd"`
	}

	entries := []entryDTO{}
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.booking_id, b.booking_code, c.recipient_name, c.recipient_role,
		       c.base_value_vnd, c.rate, c.amount_vnd, c.created_at
		FROM commission_entries c
		JOIN bookings b ON b.id = c.booking_id
		ORDER BY c.created_at DESC, c.id DESC
	`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	for rows.Next() {
		var e entryDTO
		if err := rows.Scan(&e.ID, &e.BookingID, &e.BookingCode, &e.RecipientName, &e.RecipientRole, &e.BaseValueVND, &e.Rate, &e.AmountVND, &e.CreatedAt); err == nil {
			entries = append(entries, e)
		}
	}
	rows.Close()

	summaries := []summaryDTO{}
	srows, _ := s.pool.Query(ctx, `
		SELECT recipient_name, recipient_role, COUNT(*)::int, SUM(amount_vnd)::bigint
		FROM commission_entries
		GROUP BY recipient_name, recipient_role
		ORDER BY SUM(amount_vnd) DESC
	`)
	if srows != nil {
		for srows.Next() {
			var sm summaryDTO
			if err := srows.Scan(&sm.RecipientName, &sm.RecipientRole, &sm.EntriesCount, &sm.TotalVND); err == nil {
				summaries = append(summaries, sm)
			}
		}
		srows.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"summary": summaries,
		"entries": entries,
	})
}
