package db

import (
	"context"
	"fmt"
	"time"

	"github.com/caodinhluong/slotmatrix/internal/auth"
	"github.com/jackc/pgx/v5/pgxpool"
)

const SchemaSQL = `
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE SEQUENCE IF NOT EXISTS booking_code_seq START WITH 1000 INCREMENT BY 1;

CREATE TABLE IF NOT EXISTS users (
    id SERIAL PRIMARY KEY,
    email TEXT UNIQUE NOT NULL,
    full_name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('VIEWER', 'RECEPTIONIST', 'CLINIC_ADMIN')),
    password_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS specialists (
    id SERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    title TEXT NOT NULL,
    skill_tags TEXT[] NOT NULL,
    commission_rate DOUBLE PRECISION NOT NULL DEFAULT 0.20,
    color_hex TEXT NOT NULL DEFAULT '#6366f1'
);

CREATE TABLE IF NOT EXISTS rooms (
    id SERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    room_type TEXT NOT NULL,
    floor TEXT NOT NULL DEFAULT 'Floor 2'
);

CREATE TABLE IF NOT EXISTS equipment (
    id SERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    equipment_type TEXT NOT NULL,
    serial_code TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS services (
    id SERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    category TEXT NOT NULL,
    duration_minutes INT NOT NULL,
    buffer_minutes INT NOT NULL DEFAULT 15,
    required_skill_tag TEXT NOT NULL,
    required_room_type TEXT NOT NULL,
    required_equip_type TEXT NOT NULL DEFAULT '',
    price_vnd BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS customer_packages (
    id SERIAL PRIMARY KEY,
    customer_name TEXT NOT NULL,
    customer_phone TEXT NOT NULL,
    service_id INT NOT NULL REFERENCES services(id),
    package_name TEXT NOT NULL,
    total_sessions INT NOT NULL,
    remaining_sessions INT NOT NULL CHECK (remaining_sessions >= 0),
    price_per_session_vnd BIGINT NOT NULL,
    purchased_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS bookings (
    id SERIAL PRIMARY KEY,
    booking_code TEXT UNIQUE NOT NULL,
    customer_name TEXT NOT NULL,
    customer_phone TEXT NOT NULL DEFAULT '',
    consultant_name TEXT NOT NULL DEFAULT '',
    service_id INT NOT NULL REFERENCES services(id),
    specialist_id INT NOT NULL REFERENCES specialists(id),
    room_id INT NOT NULL REFERENCES rooms(id),
    equipment_id INT REFERENCES equipment(id),
    package_id INT REFERENCES customer_packages(id),
    start_at TIMESTAMPTZ NOT NULL,
    end_at TIMESTAMPTZ NOT NULL,
    buffer_end_at TIMESTAMPTZ NOT NULL,
    occupied_range TSTZRANGE GENERATED ALWAYS AS (tstzrange(start_at, buffer_end_at, '[)')) STORED,
    session_value_vnd BIGINT NOT NULL,
    status TEXT NOT NULL DEFAULT 'CONFIRMED' CHECK (status IN ('CONFIRMED', 'COMPLETED', 'CANCELLED')),
    notes TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ,
    cancelled_at TIMESTAMPTZ,
    CONSTRAINT chk_booking_times CHECK (end_at > start_at AND buffer_end_at >= end_at),
    CONSTRAINT excl_specialist_time EXCLUDE USING gist (
        specialist_id WITH =,
        occupied_range WITH &&
    ) WHERE (status IN ('CONFIRMED', 'COMPLETED')),
    CONSTRAINT excl_room_time EXCLUDE USING gist (
        room_id WITH =,
        occupied_range WITH &&
    ) WHERE (status IN ('CONFIRMED', 'COMPLETED')),
    CONSTRAINT excl_equipment_time EXCLUDE USING gist (
        equipment_id WITH =,
        occupied_range WITH &&
    ) WHERE (equipment_id IS NOT NULL AND status IN ('CONFIRMED', 'COMPLETED'))
);

CREATE INDEX IF NOT EXISTS idx_bookings_start_at ON bookings(start_at);

CREATE TABLE IF NOT EXISTS package_ledger_entries (
    id SERIAL PRIMARY KEY,
    package_id INT NOT NULL REFERENCES customer_packages(id) ON DELETE CASCADE,
    booking_id INT REFERENCES bookings(id) ON DELETE SET NULL,
    delta INT NOT NULL,
    reason TEXT NOT NULL,
    balance_after INT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS commission_entries (
    id SERIAL PRIMARY KEY,
    booking_id INT NOT NULL REFERENCES bookings(id) ON DELETE CASCADE,
    recipient_name TEXT NOT NULL,
    recipient_role TEXT NOT NULL CHECK (recipient_role IN ('SPECIALIST', 'CONSULTANT')),
    specialist_id INT REFERENCES specialists(id),
    base_value_vnd BIGINT NOT NULL,
    rate DOUBLE PRECISION NOT NULL,
    amount_vnd BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS waitlist_entries (
    id SERIAL PRIMARY KEY,
    customer_name TEXT NOT NULL,
    customer_phone TEXT NOT NULL DEFAULT '',
    service_id INT NOT NULL REFERENCES services(id),
    preferred_date TEXT NOT NULL,
    preferred_window TEXT NOT NULL DEFAULT 'ANYTIME',
    notes TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'WAITING' CHECK (status IN ('WAITING', 'BOOKED', 'CANCELLED')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_waitlist_service_date ON waitlist_entries(service_id, preferred_date, status);

CREATE TABLE IF NOT EXISTS audit_logs (
    id SERIAL PRIMARY KEY,
    actor_email TEXT NOT NULL,
    actor_role TEXT NOT NULL,
    action TEXT NOT NULL,
    entity_id TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at DESC);
`

func ResetAndReseed(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, SchemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	_, err := pool.Exec(ctx, `
		TRUNCATE TABLE
			audit_logs,
			waitlist_entries,
			commission_entries,
			package_ledger_entries,
			bookings,
			customer_packages,
			services,
			equipment,
			rooms,
			specialists,
			users
		RESTART IDENTITY CASCADE;
		ALTER SEQUENCE booking_code_seq RESTART WITH 1000;
	`)
	if err != nil {
		return fmt.Errorf("truncate tables: %w", err)
	}
	return InitAndSeed(ctx, pool, true)
}

func InitAndSeed(ctx context.Context, pool *pgxpool.Pool, autoSeed bool) error {
	if _, err := pool.Exec(ctx, SchemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	if !autoSeed {
		return nil
	}

	// 1. Seed 3-tier clinic RBAC demo users idempotently
	var userCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return err
	}
	if userCount == 0 {
		adminHash, err := auth.HashPassword("Admin@2026")
		if err != nil {
			return err
		}
		deskHash, err := auth.HashPassword("Desk@2026")
		if err != nil {
			return err
		}
		viewerHash, err := auth.HashPassword("Viewer@2026")
		if err != nil {
			return err
		}
		_, err = pool.Exec(ctx, `
			INSERT INTO users (email, full_name, role, password_hash) VALUES
			('admin@slotmatrix.dev', 'Dr. Nguyen Minh Chau (Clinic Director)', 'CLINIC_ADMIN', $1),
			('desk@slotmatrix.dev', 'Tran Ngoc Mai (Front Desk)', 'RECEPTIONIST', $2),
			('viewer@slotmatrix.dev', 'Le Quang Vinh (Finance Auditor)', 'VIEWER', $3)
		`, adminHash, deskHash, viewerHash)
		if err != nil {
			return err
		}
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM specialists`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// 2. Specialists
	_, err = tx.Exec(ctx, `
		INSERT INTO specialists (name, title, skill_tags, commission_rate, color_hex) VALUES
		('Dr. Nguyen Minh Chau', 'Lead Dermatologist', ARRAY['LASER','HIFU','DERM'], 0.25, '#6366f1'),
		('Dr. Tran Quoc Huy', 'Aesthetic Physician', ARRAY['LASER','DERM','INJECTABLE'], 0.22, '#0ea5e9'),
		('Le Thanh Ngan', 'Senior Rehab Therapist', ARRAY['PHYSIO','FACIAL'], 0.18, '#10b981'),
		('Pham Bao Tram', 'Clinical Specialist', ARRAY['FACIAL','HIFU'], 0.16, '#f59e0b')
	`)
	if err != nil {
		return err
	}

	// 3. Rooms
	_, err = tx.Exec(ctx, `
		INSERT INTO rooms (name, room_type, floor) VALUES
		('VIP Laser Suite 01', 'LASER_SUITE', 'Floor 2'),
		('VIP Laser Suite 02', 'LASER_SUITE', 'Floor 2'),
		('HIFU & Skin Care Room 03', 'TREATMENT_ROOM', 'Floor 3'),
		('Physio Rehab Studio 04', 'PHYSIO_ROOM', 'Floor 3')
	`)
	if err != nil {
		return err
	}

	// 4. Equipment (Shared Bottleneck Resources!)
	_, err = tx.Exec(ctx, `
		INSERT INTO equipment (name, equipment_type, serial_code) VALUES
		('PicoSure Pro Laser #1', 'PICOSURE', 'PS-PRO-2025-01'),
		('Ultherapy Prime HIFU #1', 'ULTHERAPY', 'ULT-2025-09'),
		('Shockwave Rehab Unit #1', 'SHOCKWAVE', 'SW-2025-04')
	`)
	if err != nil {
		return err
	}

	// 5. Services (each with treatment duration + sterilization buffer!)
	_, err = tx.Exec(ctx, `
		INSERT INTO services (name, category, duration_minutes, buffer_minutes, required_skill_tag, required_room_type, required_equip_type, price_vnd) VALUES
		('PicoSure Pro Laser Toning', 'Laser', 45, 15, 'LASER', 'LASER_SUITE', 'PICOSURE', 3200000),
		('Ultherapy Prime Lifting', 'HIFU', 60, 15, 'HIFU', 'TREATMENT_ROOM', 'ULTHERAPY', 8500000),
		('Deep Shockwave Spine Rehab', 'Physio', 45, 15, 'PHYSIO', 'PHYSIO_ROOM', 'SHOCKWAVE', 1400000),
		('HydraClinical Barrier Facial', 'Facial', 60, 10, 'FACIAL', 'TREATMENT_ROOM', '', 1200000)
	`)
	if err != nil {
		return err
	}

	// 6. Customer Treatment Packages + Initial Purchase Ledger
	_, err = tx.Exec(ctx, `
		INSERT INTO customer_packages (customer_name, customer_phone, service_id, package_name, total_sessions, remaining_sessions, price_per_session_vnd) VALUES
		('Nguyen Thao Linh', '0903-888-112', 1, '10-Session PicoSure Melasma Protocol', 10, 7, 2400000),
		('Tran Minh Khang', '0918-442-901', 3, '6-Session Lumbar Shockwave Rehab', 6, 4, 1150000),
		('Vo Ngoc Han', '0989-120-554', 2, '3-Session Ultherapy Annual Lift', 3, 2, 7200000)
	`)
	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO package_ledger_entries (package_id, delta, reason, balance_after) VALUES
		(1, 10, 'PACKAGE_PURCHASED (10 sessions @ 2,400,000 VND)', 10),
		(1, -3, 'HISTORICAL_SESSIONS_COMPLETED', 7),
		(2, 6, 'PACKAGE_PURCHASED (6 sessions @ 1,150,000 VND)', 6),
		(2, -2, 'HISTORICAL_SESSIONS_COMPLETED', 4),
		(3, 3, 'PACKAGE_PURCHASED (3 sessions @ 7,200,000 VND)', 3),
		(3, -1, 'HISTORICAL_SESSIONS_COMPLETED', 2)
	`)
	if err != nil {
		return err
	}

	// 7. Seed 4 realistic bookings for TODAY (UTC day 09:00..19:00 timeline)
	now := time.Now().UTC()
	base := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	todayStr := base.Format("2006-01-02")

	type seedB struct {
		code       string
		customer   string
		phone      string
		consultant string
		serviceID  int
		specID     int
		roomID     int
		equipID    *int
		pkgID      *int
		startHour  int
		startMin   int
		durMin     int
		bufMin     int
		valVND     int64
		status     string
	}
	eq1, eq2, eq3 := 1, 2, 3
	pkg1, pkg2 := 1, 2

	seeds := []seedB{
		{"SM-SEED-001", "Nguyen Thao Linh", "0903-888-112", "Ms. Yen (Sales)", 1, 1, 1, &eq1, &pkg1, 9, 0, 45, 15, 2400000, "COMPLETED"},
		{"SM-SEED-002", "Do Hoang Phuc", "0909-111-234", "Ms. Vy (Sales)", 2, 1, 3, &eq2, nil, 10, 30, 60, 15, 8500000, "CONFIRMED"},
		{"SM-SEED-003", "Tran Minh Khang", "0918-442-901", "", 3, 3, 4, &eq3, &pkg2, 10, 0, 45, 15, 1150000, "CONFIRMED"},
		{"SM-SEED-004", "Bui Khanh An", "0977-654-321", "Ms. Yen (Sales)", 1, 2, 2, &eq1, nil, 13, 30, 45, 15, 3200000, "CONFIRMED"},
	}

	for _, b := range seeds {
		st := base.Add(time.Duration(b.startHour)*time.Hour + time.Duration(b.startMin)*time.Minute)
		en := st.Add(time.Duration(b.durMin) * time.Minute)
		bf := en.Add(time.Duration(b.bufMin) * time.Minute)
		var compAt *time.Time
		if b.status == "COMPLETED" {
			t := en
			compAt = &t
		}
		var bookingID int
		err = tx.QueryRow(ctx, `
			INSERT INTO bookings (
				booking_code, customer_name, customer_phone, consultant_name,
				service_id, specialist_id, room_id, equipment_id, package_id,
				start_at, end_at, buffer_end_at, session_value_vnd, status, completed_at
			)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			RETURNING id
		`, b.code, b.customer, b.phone, b.consultant, b.serviceID, b.specID, b.roomID, b.equipID, b.pkgID, st, en, bf, b.valVND, b.status, compAt).Scan(&bookingID)
		if err != nil {
			return err
		}

		if b.status == "COMPLETED" {
			_, err = tx.Exec(ctx, `
				INSERT INTO commission_entries (booking_id, recipient_name, recipient_role, specialist_id, base_value_vnd, rate, amount_vnd)
				VALUES
				($1, 'Dr. Nguyen Minh Chau', 'SPECIALIST', 1, 2400000, 0.25, 600000),
				($1, 'Ms. Yen (Sales)', 'CONSULTANT', NULL, 2400000, 0.05, 120000)
			`, bookingID)
			if err != nil {
				return err
			}
		}
	}

	// 8. Seed initial waitlist entries + system audit entry
	_, err = tx.Exec(ctx, `
		INSERT INTO waitlist_entries (customer_name, customer_phone, service_id, preferred_date, preferred_window, notes, status) VALUES
		('Dang Thu Ha (VIP)', '0908-777-211', 1, $1, 'AFTERNOON', 'Waiting for PicoSure Laser slot cancellation', 'WAITING'),
		('Hoang Gia Bao', '0912-333-890', 2, $1, 'MORNING', 'Interested in Ultherapy Prime Lifting', 'WAITING')
	`, todayStr)
	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO audit_logs (actor_email, actor_role, action, entity_id, summary) VALUES
		('admin@slotmatrix.dev', 'CLINIC_ADMIN', 'SYSTEM_SEED', 'SLOTMATRIX-V2', 'Initialized 4 specialists, 4 rooms, 3 shared machines, 3 packages, 4 bookings, and 2 waitlist entries.')
	`)
	if err != nil {
		return err
	}

	return tx.Commit(ctx)
}
