# ADR 002: Three-Tier Clinic RBAC, Atomic In-Place Reschedule & Immutable Financial Ledgers

- **Status**: Accepted (v2.0.0)
- **Context**: Clinic front-desk operations blend scheduling mutations with financial ledger accountability (prepaid multi-session packages and split specialist/consultant commissions) and high-load diagnostic tools.

## Decisions

1. **Zero-Dependency Pure-Go Auth & 3-Tier RBAC (`internal/auth/auth.go`)**:
   - Passwords are stored as `pbkdf2_sha256$10000$<16-byte-hex-salt>$<32-byte-dk>` verified via `hmac.Equal`.
   - HS256 JWT tokens carry `VIEWER < RECEPTIONIST < CLINIC_ADMIN` roles:
     - `VIEWER`: Read-only access to the 3D Timeline Matrix, Packages/Commissions ledgers, Waitlist, Utilization Analytics, RFC 4180 CSV exports, and Live SSE stream.
     - `RECEPTIONIST`: All `VIEWER` capabilities plus atomic Booking creation, in-place Reschedule, Completion, Cancellation, Package sales, and Waitlist management.
     - `CLINIC_ADMIN`: Full access including live N-goroutine Concurrency Race Testing (`/v1/bookings/race-test`) and the Governance Audit Trail (`/v1/audit-logs`).

2. **Atomic In-Place Reschedule (`PATCH /v1/bookings/{id}/reschedule`)**:
   - Rather than forcing Cancel + Re-book (which risks forfeiting a `<2h` package session or losing the original slot if the target slot is taken), SlotMatrix acquires Redis Lua interval locks on the target slot, locks the booking row (`FOR UPDATE`), and updates `start_at`/`end_at`/`buffer_end_at` in place.
   - PostgreSQL `btree_gist` automatically excludes the booking's own row and rolls back cleanly (`409 Conflict`) if any dimension collides, preserving the original reservation untouched.

3. **Row-Locked Package Ledger, Commission Immutability & Waitlist Auto-Match**:
   - Redeeming a prepaid package executes `SELECT ... FROM customer_packages WHERE id = $1 FOR UPDATE`, decrements `remaining_sessions` (`CHECK >= 0`), and appends an immutable `package_ledger_entries` row inside the same transaction as the booking INSERT.
   - Cancelling a booking refunds `+1` session only if `start_at - cancelled_at >= 2h` and automatically queries `waitlist_entries` matching `(service_id, preferred_date, 'WAITING')` for immediate front-desk promotion.
   - Completing a booking posts immutable `SPECIALIST` and optional `CONSULTANT` (`5%`) entries into `commission_entries` based on the session's amortized package or retail value.
