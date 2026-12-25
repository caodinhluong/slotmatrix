package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caodinhluong/slotmatrix/internal/auth"
	"github.com/caodinhluong/slotmatrix/internal/csvx"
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
	pool        *pgxpool.Pool
	redis       *redis.Client
	jwtSecret   string
	broadcaster *Broadcaster
}

func New(pool *pgxpool.Pool, rdb *redis.Client, jwtSecret string) *Server {
	if strings.TrimSpace(jwtSecret) == "" {
		jwtSecret = "slotmatrix-v2-dev-jwt-secret-change-in-prod"
	}
	return &Server{
		pool:        pool,
		redis:       rdb,
		jwtSecret:   jwtSecret,
		broadcaster: NewBroadcaster(),
	}
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)

	// Public endpoints
	r.Get("/health", s.handleHealth)
	r.Post("/v1/auth/login", s.handleLogin)

	// Authenticated endpoints (3-tier RBAC checked inside handlers)
	r.Get("/v1/auth/me", s.handleMe)
	r.Get("/v1/resources", s.handleResources)
	r.Get("/v1/availability", s.handleAvailability)
	r.Get("/v1/bookings", s.handleListBookings)
	r.Get("/v1/bookings/export.csv", s.handleExportBookingsCSV)
	r.Post("/v1/bookings", s.handleCreateBooking)
	r.Patch("/v1/bookings/{id}/reschedule", s.handleRescheduleBooking)
	r.Post("/v1/bookings/{id}/complete", s.handleCompleteBooking)
	r.Post("/v1/bookings/{id}/cancel", s.handleCancelBooking)
	r.Post("/v1/bookings/race-test", s.handleRaceTest)

	r.Get("/v1/packages", s.handleListPackages)
	r.Post("/v1/packages", s.handleCreatePackage)
	r.Get("/v1/commissions", s.handleListCommissions)
	r.Get("/v1/commissions/export.csv", s.handleExportCommissionsCSV)

	r.Get("/v1/waitlist", s.handleListWaitlist)
	r.Post("/v1/waitlist", s.handleCreateWaitlist)
	r.Post("/v1/waitlist/{id}/cancel", s.handleCancelWaitlist)

	r.Get("/v1/analytics/utilization", s.handleUtilizationAnalytics)
	r.Get("/v1/audit-logs", s.handleAuditLogs)
	r.Get("/v1/events/stream", s.handleEventsStream)

	return r
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request, minRole auth.Role) (*auth.Claims, bool) {
	token := ""
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		token = strings.TrimSpace(authHeader[7:])
	}
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("token"))
	}

	claims, ok := auth.VerifyJWT(token, s.jwtSecret)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Missing or invalid authentication token."})
		return nil, false
	}
	if !auth.RoleHasAtLeast(claims.Role, minRole) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": fmt.Sprintf("Role %s lacks permission; requires %s or higher.", claims.Role, minRole),
		})
		return nil, false
	}
	return claims, true
}

func (s *Server) recordAudit(ctx context.Context, actor *auth.Claims, action, entityID, summary string) {
	email := "system"
	role := "SYSTEM"
	if actor != nil {
		email = actor.Email
		role = string(actor.Role)
	}
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO audit_logs (actor_email, actor_role, action, entity_id, summary)
		VALUES ($1, $2, $3, $4, $5)
	`, email, role, action, entityID, summary)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var gistExt bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname = 'btree_gist')`).Scan(&gistExt)

	var bookingsCount, packagesCount, waitlistCount int
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bookings`).Scan(&bookingsCount)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM customer_packages`).Scan(&packagesCount)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM waitlist_entries WHERE status = 'WAITING'`).Scan(&waitlistCount)

	redisOK := s.redis != nil && s.redis.Ping(ctx).Err() == nil
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"version":       "2.0.0",
		"database":      "connected",
		"btreeGist":     gistExt,
		"redisLock":     redisOK,
		"bookingsCount": bookingsCount,
		"packagesCount": packagesCount,
		"waitlistCount": waitlistCount,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	email := strings.ToLower(strings.TrimSpace(req.Email))
	var id int
	var fullName, roleStr, passHash string
	err := s.pool.QueryRow(r.Context(), `
		SELECT id, full_name, role, password_hash
		FROM users
		WHERE LOWER(email) = $1
	`, email).Scan(&id, &fullName, &roleStr, &passHash)
	if err != nil || !auth.VerifyPassword(req.Password, passHash) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid email or password."})
		return
	}

	token, err := auth.SignJWT(id, email, fullName, auth.Role(roleStr), s.jwtSecret, 12*time.Hour)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "token generation failed"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"user": map[string]any{
			"id":       id,
			"email":    email,
			"fullName": fullName,
			"role":     roleStr,
		},
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.requireAuth(w, r, auth.RoleViewer)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       claims.UserID,
		"email":    claims.Email,
		"fullName": claims.FullName,
		"role":     claims.Role,
	})
}

func (s *Server) handleResources(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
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
	if rows != nil {
		for rows.Next() {
			var x roomDTO
			if err := rows.Scan(&x.ID, &x.Name, &x.RoomType, &x.Floor); err == nil {
				rooms = append(rooms, x)
			}
		}
		rows.Close()
	}

	equips := []equipDTO{}
	rows, _ = s.pool.Query(ctx, `SELECT id, name, equipment_type, serial_code FROM equipment ORDER BY id`)
	if rows != nil {
		for rows.Next() {
			var x equipDTO
			if err := rows.Scan(&x.ID, &x.Name, &x.EquipmentType, &x.SerialCode); err == nil {
				equips = append(equips, x)
			}
		}
		rows.Close()
	}

	svcs := []svcDTO{}
	rows, _ = s.pool.Query(ctx, `SELECT id, name, category, duration_minutes, buffer_minutes, required_skill_tag, required_room_type, required_equip_type, price_vnd FROM services ORDER BY id`)
	if rows != nil {
		for rows.Next() {
			var x svcDTO
			if err := rows.Scan(&x.ID, &x.Name, &x.Category, &x.DurationMinutes, &x.BufferMinutes, &x.RequiredSkillTag, &x.RequiredRoomType, &x.RequiredEquipType, &x.PriceVND); err == nil {
				svcs = append(svcs, x)
			}
		}
		rows.Close()
	}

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
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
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

	specs, rooms, equips := s.loadCandidates(ctx)

	var occupied []engine.ExistingReservation
	rows, _ := s.pool.Query(ctx, `
		SELECT specialist_id, room_id, equipment_id, start_at, buffer_end_at
		FROM bookings
		WHERE status IN ('CONFIRMED', 'COMPLETED')
		  AND start_at < $2 AND buffer_end_at > $1
	`, dayStart, dayEnd)
	if rows != nil {
		for rows.Next() {
			var res engine.ExistingReservation
			_ = rows.Scan(&res.SpecialistID, &res.RoomID, &res.EquipmentID, &res.Occupied.Start, &res.Occupied.End)
			occupied = append(occupied, res)
		}
		rows.Close()
	}

	slots := engine.FindAvailable3DSlots(dayStart, dayEnd, 30, svc, specs, rooms, equips, occupied, filterSpecID)
	writeJSON(w, http.StatusOK, map[string]any{
		"date":    day.Format("2006-01-02"),
		"service": svc,
		"slots":   slots,
	})
}

func (s *Server) loadCandidates(ctx context.Context) ([]engine.SpecialistCandidate, []engine.RoomCandidate, []engine.EquipmentCandidate) {
	var specs []engine.SpecialistCandidate
	if rows, err := s.pool.Query(ctx, `SELECT id, name, skill_tags, commission_rate FROM specialists ORDER BY id`); err == nil {
		for rows.Next() {
			var x engine.SpecialistCandidate
			_ = rows.Scan(&x.ID, &x.Name, &x.SkillTags, &x.CommissionRate)
			specs = append(specs, x)
		}
		rows.Close()
	}

	var rooms []engine.RoomCandidate
	if rows, err := s.pool.Query(ctx, `SELECT id, name, room_type FROM rooms ORDER BY id`); err == nil {
		for rows.Next() {
			var x engine.RoomCandidate
			_ = rows.Scan(&x.ID, &x.Name, &x.RoomType)
			rooms = append(rooms, x)
		}
		rows.Close()
	}

	var equips []engine.EquipmentCandidate
	if rows, err := s.pool.Query(ctx, `SELECT id, name, equipment_type FROM equipment ORDER BY id`); err == nil {
		for rows.Next() {
			var x engine.EquipmentCandidate
			_ = rows.Scan(&x.ID, &x.Name, &x.EquipmentType)
			equips = append(equips, x)
		}
		rows.Close()
	}
	return specs, rooms, equips
}

func (s *Server) handleListBookings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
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

func (s *Server) handleExportBookingsCSV(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT
			b.booking_code, b.customer_name, sv.name, sp.name, rm.name, COALESCE(eq.name, ''),
			b.start_at, b.end_at, b.buffer_end_at, b.session_value_vnd, b.status
		FROM bookings b
		JOIN services sv ON sv.id = b.service_id
		JOIN specialists sp ON sp.id = b.specialist_id
		JOIN rooms rm ON rm.id = b.room_id
		LEFT JOIN equipment eq ON eq.id = b.equipment_id
		ORDER BY b.start_at ASC
	`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	var csvRows []csvx.BookingRow
	for rows.Next() {
		var row csvx.BookingRow
		if err := rows.Scan(
			&row.BookingCode, &row.CustomerName, &row.ServiceName, &row.SpecialistName,
			&row.RoomName, &row.EquipmentName, &row.StartAt, &row.EndAt, &row.BufferEndAt,
			&row.SessionValueVND, &row.Status,
		); err == nil {
			csvRows = append(csvRows, row)
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="slotmatrix-bookings.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(csvx.ExportBookingsCSV(csvRows)))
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
	BypassRedisLock bool   `json:"bypassRedisLock"`
}

type bookingConflictError struct {
	Layer     string
	Dimension string
	Detail    string
}

func (e *bookingConflictError) Error() string { return e.Detail }

func classifyRedisBusyKey(busyKey string) string {
	switch {
	case strings.Contains(busyKey, ":spec:"):
		return "SPECIALIST_CONFLICT"
	case strings.Contains(busyKey, ":room:"):
		return "ROOM_CONFLICT"
	case strings.Contains(busyKey, ":equip:"):
		return "EQUIPMENT_CONFLICT"
	default:
		return "RESOURCE_LOCK"
	}
}

func classifyGistConstraint(name string) string {
	switch name {
	case "excl_specialist_time":
		return "SPECIALIST_CONFLICT"
	case "excl_room_time":
		return "ROOM_CONFLICT"
	case "excl_equipment_time":
		return "EQUIPMENT_CONFLICT"
	default:
		return "3D_RESOURCE_CONFLICT"
	}
}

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

	// Layer 1: Atomic Interval-Bucketed Redis Lua Multi-Lock across entire [startAt, bufferEndAt)
	if s.redis != nil && !req.BypassRedisLock {
		lockKeys := lock.BuildIntervalLockKeys(req.SpecialistID, req.RoomID, req.EquipmentID, startAt, bufferEndAt, 15*time.Minute)
		ml, busyKey, lockErr := lock.AcquireOrderedLocks(ctx, s.redis, lockKeys, 3*time.Second)
		if lockErr != nil {
			return 0, "", 0, lockErr
		}
		if busyKey != "" {
			return 0, "", 0, &bookingConflictError{
				Layer:     "redis_lock",
				Dimension: classifyRedisBusyKey(busyKey),
				Detail:    fmt.Sprintf("Concurrent checkout collision blocked at Redis Lua lock (%s)", busyKey),
			}
		}
		defer ml.Release(ctx)
	}

	// Layer 2: PostgreSQL Transaction + FOR UPDATE package deduction + btree_gist 3D Exclusion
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
			return 0, "", 0, &bookingConflictError{
				Layer:     "package_ledger",
				Dimension: "PACKAGE_DEPLETED",
				Detail:    fmt.Sprintf("Package %d has 0 remaining sessions", *req.PackageID),
			}
		}
		sessionValue = perSessionVal
		pkgRemainingAfter = rem - 1
		_, err = tx.Exec(ctx, `UPDATE customer_packages SET remaining_sessions = $1 WHERE id = $2`, pkgRemainingAfter, *req.PackageID)
		if err != nil {
			return 0, "", 0, err
		}
	}

	var seqNum int64
	if err := tx.QueryRow(ctx, `SELECT nextval('booking_code_seq')`).Scan(&seqNum); err != nil {
		return 0, "", 0, err
	}
	code := fmt.Sprintf("SM-%s-%04d", startAt.Format("0102"), seqNum)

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
		if errors.As(err, &pgErr) && (pgErr.Code == "23P01" || pgErr.Code == "40P01" || pgErr.Code == "40001") {
			dim := classifyGistConstraint(pgErr.ConstraintName)
			detail := fmt.Sprintf("Double-booking rejected by PostgreSQL btree_gist constraint %s", pgErr.ConstraintName)
			if pgErr.Code != "23P01" {
				dim = "GIST_LOCK_CONTENTION"
				detail = fmt.Sprintf("Concurrent 3D GiST exclusion contention rejected by PostgreSQL (SQLSTATE %s)", pgErr.Code)
			}
			return 0, "", 0, &bookingConflictError{
				Layer:     "postgres_btree_gist",
				Dimension: dim,
				Detail:    detail,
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
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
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

	s.recordAudit(r.Context(), actor, "BOOKING_CREATED", code,
		fmt.Sprintf("Booked %s for %s (service #%d, value %d VND)", code, strings.TrimSpace(req.CustomerName), req.ServiceID, val))
	s.broadcaster.Publish("BOOKING_CREATED", fmt.Sprintf("Booked %s for %s", code, strings.TrimSpace(req.CustomerName)), actor.Email, code)

	writeJSON(w, http.StatusCreated, map[string]any{
		"booking": map[string]any{
			"id":              id,
			"bookingCode":     code,
			"sessionValueVnd": val,
			"status":          "CONFIRMED",
		},
	})
}

func (s *Server) handleRescheduleBooking(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
	ctx := r.Context()
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid booking id"})
		return
	}

	var req struct {
		StartAt      string `json:"startAt"`
		SpecialistID *int   `json:"specialistId"`
		RoomID       *int   `json:"roomId"`
		EquipmentID  *int   `json:"equipmentId"`
		Notes        string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	newStart, err := time.Parse(time.RFC3339, req.StartAt)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid RFC3339 startAt timestamp"})
		return
	}
	newStart = newStart.UTC()

	// Pre-read current booking + service duration/buffer to compute target lock keys
	var status, code string
	var curSpecID, curRoomID, durMin, bufMin int
	var curEquipID *int
	err = s.pool.QueryRow(ctx, `
		SELECT b.status, b.booking_code, b.specialist_id, b.room_id, b.equipment_id, sv.duration_minutes, sv.buffer_minutes
		FROM bookings b
		JOIN services sv ON sv.id = b.service_id
		WHERE b.id = $1
	`, id).Scan(&status, &code, &curSpecID, &curRoomID, &curEquipID, &durMin, &bufMin)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "booking not found"})
		return
	}
	if status != "CONFIRMED" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": fmt.Sprintf("cannot reschedule booking in status %s", status)})
		return
	}

	targetSpec := curSpecID
	if req.SpecialistID != nil && *req.SpecialistID > 0 {
		targetSpec = *req.SpecialistID
	}
	targetRoom := curRoomID
	if req.RoomID != nil && *req.RoomID > 0 {
		targetRoom = *req.RoomID
	}
	targetEquip := curEquipID
	if req.EquipmentID != nil {
		targetEquip = req.EquipmentID
	}

	newEnd := newStart.Add(time.Duration(durMin) * time.Minute)
	newBufEnd := newEnd.Add(time.Duration(bufMin) * time.Minute)

	// Acquire Redis Atomic Lua Multi-Interval Lock for target slot
	if s.redis != nil {
		lockKeys := lock.BuildIntervalLockKeys(targetSpec, targetRoom, targetEquip, newStart, newBufEnd, 15*time.Minute)
		ml, busyKey, lockErr := lock.AcquireOrderedLocks(ctx, s.redis, lockKeys, 3*time.Second)
		if lockErr != nil {
			writeJSON(w, 500, map[string]string{"error": lockErr.Error()})
			return
		}
		if busyKey != "" {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":             fmt.Sprintf("Target slot locked in Redis (%s)", busyKey),
				"blockedByLayer":    "redis_lock",
				"conflictDimension": classifyRedisBusyKey(busyKey),
			})
			return
		}
		defer ml.Release(ctx)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	var lockedStatus string
	if err := tx.QueryRow(ctx, `SELECT status FROM bookings WHERE id = $1 FOR UPDATE`, id).Scan(&lockedStatus); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "booking not found"})
		return
	}
	if lockedStatus != "CONFIRMED" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": fmt.Sprintf("cannot reschedule booking in status %s", lockedStatus)})
		return
	}

	_, err = tx.Exec(ctx, `
		UPDATE bookings
		SET specialist_id = $1, room_id = $2, equipment_id = $3,
		    start_at = $4, end_at = $5, buffer_end_at = $6,
		    notes = CASE WHEN $7 <> '' THEN $7 ELSE notes END
		WHERE id = $8
	`, targetSpec, targetRoom, targetEquip, newStart, newEnd, newBufEnd, strings.TrimSpace(req.Notes), id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == "23P01" || pgErr.Code == "40P01" || pgErr.Code == "40001") {
			dim := classifyGistConstraint(pgErr.ConstraintName)
			if pgErr.Code != "23P01" {
				dim = "GIST_LOCK_CONTENTION"
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":             fmt.Sprintf("Reschedule rejected by PostgreSQL btree_gist (%s)", pgErr.Code),
				"blockedByLayer":    "postgres_btree_gist",
				"conflictDimension": dim,
			})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	s.recordAudit(ctx, actor, "BOOKING_RESCHEDULED", code,
		fmt.Sprintf("Atomically rescheduled %s to %s (spec #%d, room #%d)", code, newStart.Format(time.RFC3339), targetSpec, targetRoom))
	s.broadcaster.Publish("BOOKING_RESCHEDULED", fmt.Sprintf("Rescheduled %s to %s", code, newStart.Format("15:04 UTC")), actor.Email, code)

	writeJSON(w, http.StatusOK, map[string]any{
		"bookingId":    id,
		"bookingCode":  code,
		"startAt":      newStart,
		"endAt":        newEnd,
		"bufferEndAt":  newBufEnd,
		"specialistId": targetSpec,
		"roomId":       targetRoom,
		"equipmentId":  targetEquip,
	})
}

func (s *Server) handleCompleteBooking(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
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

	var status, code, consultantName, specName string
	var specID int
	var sessionVal int64
	var specRate float64
	err = tx.QueryRow(ctx, `
		SELECT b.status, b.booking_code, b.consultant_name, b.specialist_id, sp.name, sp.commission_rate, b.session_value_vnd
		FROM bookings b
		JOIN specialists sp ON sp.id = b.specialist_id
		WHERE b.id = $1
		FOR UPDATE OF b
	`, id).Scan(&status, &code, &consultantName, &specID, &specName, &specRate, &sessionVal)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "booking not found"})
		return
	}
	if status != "CONFIRMED" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": fmt.Sprintf("cannot complete booking in status %s", status)})
		return
	}

	if _, err := tx.Exec(ctx, `UPDATE bookings SET status = 'COMPLETED', completed_at = NOW() WHERE id = $1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	hasCons := strings.TrimSpace(consultantName) != ""
	calc := engine.ComputeCommissions(sessionVal, specRate, hasCons)

	if _, err := tx.Exec(ctx, `
		INSERT INTO commission_entries (booking_id, recipient_name, recipient_role, specialist_id, base_value_vnd, rate, amount_vnd)
		VALUES ($1, $2, 'SPECIALIST', $3, $4, $5, $6)
	`, id, specName, specID, calc.BaseSessionValueVND, specRate, calc.SpecialistAmountVND); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	if hasCons && calc.ConsultantAmountVND > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO commission_entries (booking_id, recipient_name, recipient_role, specialist_id, base_value_vnd, rate, amount_vnd)
			VALUES ($1, $2, 'CONSULTANT', NULL, $3, 0.05, $4)
		`, id, consultantName, calc.BaseSessionValueVND, calc.ConsultantAmountVND); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	s.recordAudit(ctx, actor, "BOOKING_COMPLETED", code,
		fmt.Sprintf("Completed %s and posted commissions (specialist %d VND, consultant %d VND)", code, calc.SpecialistAmountVND, calc.ConsultantAmountVND))
	s.broadcaster.Publish("BOOKING_COMPLETED", fmt.Sprintf("Completed %s — commissions posted", code), actor.Email, code)

	writeJSON(w, http.StatusOK, map[string]any{
		"bookingId":           id,
		"bookingCode":         code,
		"status":              "COMPLETED",
		"specialistAmountVnd": calc.SpecialistAmountVND,
		"consultantAmountVnd": calc.ConsultantAmountVND,
	})
}

func (s *Server) handleCancelBooking(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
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
	var serviceID int
	var pkgID *int
	var startAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT status, booking_code, service_id, package_id, start_at
		FROM bookings WHERE id = $1 FOR UPDATE
	`, id).Scan(&status, &code, &serviceID, &pkgID, &startAt)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "booking not found"})
		return
	}
	if status != "CONFIRMED" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": fmt.Sprintf("cannot cancel booking in status %s", status)})
		return
	}

	if _, err := tx.Exec(ctx, `UPDATE bookings SET status = 'CANCELLED', cancelled_at = NOW() WHERE id = $1`, id); err != nil {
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

	// Auto-match waiting clients for the freed service + date
	type matchDTO struct {
		ID              int    `json:"id"`
		CustomerName    string `json:"customerName"`
		CustomerPhone   string `json:"customerPhone"`
		PreferredWindow string `json:"preferredWindow"`
	}
	matches := []matchDTO{}
	slotDate := startAt.UTC().Format("2006-01-02")
	if mrows, err := s.pool.Query(ctx, `
		SELECT id, customer_name, customer_phone, preferred_window
		FROM waitlist_entries
		WHERE service_id = $1 AND preferred_date = $2 AND status = 'WAITING'
		ORDER BY created_at ASC
		LIMIT 5
	`, serviceID, slotDate); err == nil {
		for mrows.Next() {
			var m matchDTO
			if err := mrows.Scan(&m.ID, &m.CustomerName, &m.CustomerPhone, &m.PreferredWindow); err == nil {
				matches = append(matches, m)
			}
		}
		mrows.Close()
	}

	s.recordAudit(ctx, actor, "BOOKING_CANCELLED", code,
		fmt.Sprintf("Cancelled %s (packageRefunded=%v, waitlistMatches=%d)", code, refunded, len(matches)))
	s.broadcaster.Publish("BOOKING_CANCELLED", fmt.Sprintf("Cancelled %s — slot freed (%d waitlist match)", code, len(matches)), actor.Email, code)

	writeJSON(w, http.StatusOK, map[string]any{
		"bookingId":       id,
		"bookingCode":     code,
		"status":          "CANCELLED",
		"packageRefunded": refunded,
		"slotReleased":    true,
		"waitlistMatches": matches,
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
	actor, ok := s.requireAuth(w, r, auth.RoleClinicAdmin)
	if !ok {
		return
	}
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

	close(startBarrier)
	wg.Wait()

	elapsed := time.Since(started).Milliseconds()
	s.recordAudit(r.Context(), actor, "RACE_TEST_EXECUTED", req.StartAt,
		fmt.Sprintf("Ran %d-way concurrency race (bypassRedis=%v): %d winner, %d Redis blocked, %d PG btree_gist blocked in %dms",
			req.Concurrency, req.BypassRedisLock, winners.Load(), redisBlocked.Load(), pgGistBlocked.Load(), elapsed))
	s.broadcaster.Publish("RACE_TEST_FINISHED",
		fmt.Sprintf("%d-way race finished: %d winner / %d collisions prevented", req.Concurrency, winners.Load(), redisBlocked.Load()+pgGistBlocked.Load()),
		actor.Email, req.StartAt)

	writeJSON(w, http.StatusOK, map[string]any{
		"concurrency":             req.Concurrency,
		"bypassRedisLock":         req.BypassRedisLock,
		"winners":                 winners.Load(),
		"winnerBookingCodes":      winnerCodes,
		"blockedByRedisLock":      redisBlocked.Load(),
		"blockedByPostgresGist":   pgGistBlocked.Load(),
		"otherErrors":             otherErrors.Load(),
		"doubleBookingsPrevented": int(redisBlocked.Load() + pgGistBlocked.Load()),
		"elapsedMs":               elapsed,
	})
}

func (s *Server) handleListPackages(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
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
		ORDER BY p.id DESC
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

func (s *Server) handleCreatePackage(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
	var req struct {
		CustomerName       string `json:"customerName"`
		CustomerPhone      string `json:"customerPhone"`
		ServiceID          int    `json:"serviceId"`
		PackageName        string `json:"packageName"`
		TotalSessions      int    `json:"totalSessions"`
		PricePerSessionVND int64  `json:"pricePerSessionVnd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.CustomerName) == "" || strings.TrimSpace(req.PackageName) == "" || req.ServiceID <= 0 || req.TotalSessions <= 0 || req.PricePerSessionVND <= 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "customerName, packageName, serviceId, totalSessions > 0, and pricePerSessionVnd > 0 are required"})
		return
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	var pkgID int
	err = tx.QueryRow(ctx, `
		INSERT INTO customer_packages (customer_name, customer_phone, service_id, package_name, total_sessions, remaining_sessions, price_per_session_vnd)
		VALUES ($1, $2, $3, $4, $5, $5, $6)
		RETURNING id
	`, strings.TrimSpace(req.CustomerName), strings.TrimSpace(req.CustomerPhone), req.ServiceID, strings.TrimSpace(req.PackageName), req.TotalSessions, req.PricePerSessionVND).Scan(&pkgID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO package_ledger_entries (package_id, delta, reason, balance_after)
		VALUES ($1, $2, $3, $2)
	`, pkgID, req.TotalSessions, fmt.Sprintf("PACKAGE_PURCHASED (%d sessions @ %d VND)", req.TotalSessions, req.PricePerSessionVND))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	pkgRef := fmt.Sprintf("PKG-%d", pkgID)
	s.recordAudit(ctx, actor, "PACKAGE_CREATED", pkgRef,
		fmt.Sprintf("Sold %s (%d sessions) to %s", strings.TrimSpace(req.PackageName), req.TotalSessions, strings.TrimSpace(req.CustomerName)))
	s.broadcaster.Publish("PACKAGE_CREATED", fmt.Sprintf("Sold %d-session package to %s", req.TotalSessions, strings.TrimSpace(req.CustomerName)), actor.Email, pkgRef)

	writeJSON(w, http.StatusCreated, map[string]any{
		"package": map[string]any{
			"id":                 pkgID,
			"customerName":       strings.TrimSpace(req.CustomerName),
			"packageName":        strings.TrimSpace(req.PackageName),
			"totalSessions":      req.TotalSessions,
			"remainingSessions":  req.TotalSessions,
			"pricePerSessionVnd": req.PricePerSessionVND,
		},
	})
}

func (s *Server) handleListCommissions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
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

func (s *Server) handleExportCommissionsCSV(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT b.booking_code, c.recipient_name, c.recipient_role, c.base_value_vnd, c.rate, c.amount_vnd, c.created_at
		FROM commission_entries c
		JOIN bookings b ON b.id = c.booking_id
		ORDER BY c.created_at DESC, c.id DESC
	`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	var csvRows []csvx.CommissionRow
	for rows.Next() {
		var row csvx.CommissionRow
		if err := rows.Scan(&row.BookingCode, &row.RecipientName, &row.RecipientRole, &row.BaseValueVND, &row.Rate, &row.AmountVND, &row.CreatedAt); err == nil {
			csvRows = append(csvRows, row)
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="slotmatrix-commissions.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(csvx.ExportCommissionsCSV(csvRows)))
}

func (s *Server) handleListWaitlist(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
	type waitDTO struct {
		ID              int       `json:"id"`
		CustomerName    string    `json:"customerName"`
		CustomerPhone   string    `json:"customerPhone"`
		ServiceID       int       `json:"serviceId"`
		ServiceName     string    `json:"serviceName"`
		PreferredDate   string    `json:"preferredDate"`
		PreferredWindow string    `json:"preferredWindow"`
		Notes           string    `json:"notes"`
		Status          string    `json:"status"`
		CreatedAt       time.Time `json:"createdAt"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT w.id, w.customer_name, w.customer_phone, w.service_id, s.name,
		       w.preferred_date, w.preferred_window, w.notes, w.status, w.created_at
		FROM waitlist_entries w
		JOIN services s ON s.id = w.service_id
		ORDER BY CASE WHEN w.status = 'WAITING' THEN 0 ELSE 1 END, w.created_at DESC
	`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	list := []waitDTO{}
	for rows.Next() {
		var x waitDTO
		if err := rows.Scan(&x.ID, &x.CustomerName, &x.CustomerPhone, &x.ServiceID, &x.ServiceName, &x.PreferredDate, &x.PreferredWindow, &x.Notes, &x.Status, &x.CreatedAt); err == nil {
			list = append(list, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"waitlist": list})
}

func (s *Server) handleCreateWaitlist(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
	var req struct {
		CustomerName    string `json:"customerName"`
		CustomerPhone   string `json:"customerPhone"`
		ServiceID       int    `json:"serviceId"`
		PreferredDate   string `json:"preferredDate"`
		PreferredWindow string `json:"preferredWindow"`
		Notes           string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.CustomerName) == "" || req.ServiceID <= 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "customerName and serviceId are required"})
		return
	}
	prefDate := parseDateOrToday(req.PreferredDate).Format("2006-01-02")
	prefWin := strings.TrimSpace(req.PreferredWindow)
	if prefWin == "" {
		prefWin = "ANYTIME"
	}

	var id int
	err := s.pool.QueryRow(r.Context(), `
		INSERT INTO waitlist_entries (customer_name, customer_phone, service_id, preferred_date, preferred_window, notes, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'WAITING')
		RETURNING id
	`, strings.TrimSpace(req.CustomerName), strings.TrimSpace(req.CustomerPhone), req.ServiceID, prefDate, prefWin, strings.TrimSpace(req.Notes)).Scan(&id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	ref := fmt.Sprintf("WL-%d", id)
	s.recordAudit(r.Context(), actor, "WAITLIST_ADDED", ref,
		fmt.Sprintf("Queued %s on waitlist for service #%d (%s %s)", strings.TrimSpace(req.CustomerName), req.ServiceID, prefDate, prefWin))
	s.broadcaster.Publish("WAITLIST_ADDED", fmt.Sprintf("Added %s to waitlist (%s)", strings.TrimSpace(req.CustomerName), prefDate), actor.Email, ref)

	writeJSON(w, http.StatusCreated, map[string]any{
		"entry": map[string]any{
			"id":              id,
			"customerName":    strings.TrimSpace(req.CustomerName),
			"serviceId":       req.ServiceID,
			"preferredDate":   prefDate,
			"preferredWindow": prefWin,
			"status":          "WAITING",
		},
	})
}

func (s *Server) handleCancelWaitlist(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAuth(w, r, auth.RoleReceptionist)
	if !ok {
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid waitlist id"})
		return
	}
	tag, err := s.pool.Exec(r.Context(), `UPDATE waitlist_entries SET status = 'CANCELLED' WHERE id = $1 AND status = 'WAITING'`, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "active waitlist entry not found"})
		return
	}
	ref := fmt.Sprintf("WL-%d", id)
	s.recordAudit(r.Context(), actor, "WAITLIST_CANCELLED", ref, fmt.Sprintf("Cancelled waitlist entry %s", ref))
	s.broadcaster.Publish("WAITLIST_CANCELLED", fmt.Sprintf("Removed waitlist entry %s", ref), actor.Email, ref)

	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "CANCELLED"})
}

func (s *Server) handleUtilizationAnalytics(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleViewer); !ok {
		return
	}
	ctx := r.Context()
	day := parseDateOrToday(r.URL.Query().Get("date"))
	specs, rooms, equips := s.loadCandidates(ctx)

	var utilBookings []engine.UtilizationBooking
	rows, err := s.pool.Query(ctx, `
		SELECT b.specialist_id, b.room_id, b.equipment_id, sv.duration_minutes, sv.buffer_minutes, b.session_value_vnd, b.status
		FROM bookings b
		JOIN services sv ON sv.id = b.service_id
		WHERE b.start_at >= $1 AND b.start_at < $2
	`, day, day.Add(24*time.Hour))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	for rows.Next() {
		var u engine.UtilizationBooking
		if err := rows.Scan(&u.SpecialistID, &u.RoomID, &u.EquipmentID, &u.DurationMinutes, &u.BufferMinutes, &u.SessionValueVND, &u.Status); err == nil {
			utilBookings = append(utilBookings, u)
		}
	}
	rows.Close()

	report := engine.ComputeUtilization(day.Format("2006-01-02"), 600, specs, rooms, equips, utilBookings)
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAuth(w, r, auth.RoleClinicAdmin); !ok {
		return
	}
	type logDTO struct {
		ID         int       `json:"id"`
		ActorEmail string    `json:"actorEmail"`
		ActorRole  string    `json:"actorRole"`
		Action     string    `json:"action"`
		EntityID   string    `json:"entityId"`
		Summary    string    `json:"summary"`
		CreatedAt  time.Time `json:"createdAt"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT id, actor_email, actor_role, action, entity_id, summary, created_at
		FROM audit_logs
		ORDER BY created_at DESC, id DESC
		LIMIT 100
	`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	logs := []logDTO{}
	for rows.Next() {
		var l logDTO
		if err := rows.Scan(&l.ID, &l.ActorEmail, &l.ActorRole, &l.Action, &l.EntityID, &l.Summary, &l.CreatedAt); err == nil {
			logs = append(logs, l)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleEventsStream(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.requireAuth(w, r, auth.RoleViewer)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	initData, _ := json.Marshal(map[string]any{
		"status": "connected",
		"user":   claims.Email,
		"role":   claims.Role,
	})
	_, _ = fmt.Fprintf(w, "event: connected\ndata: %s\n\n", initData)
	flusher.Flush()

	subID, ch := s.broadcaster.Subscribe()
	defer s.broadcaster.Unsubscribe(subID)

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case payload, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "event: slotmatrix_event\ndata: %s\n\n", payload)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
