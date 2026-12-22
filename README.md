# SlotMatrix — 3D Multi-Resource Booking Engine & `btree_gist` Conflict Lock

**SlotMatrix** is a high-concurrency multi-resource scheduling and financial ledger engine built with **Go 1.23**, **PostgreSQL 16 (`btree_gist` exclusion constraints)**, **Redis 7 (ordered distributed hold locks)**, and a **React 19 3D Timeline Resource Matrix**.

Built for medical spas, aesthetic clinics, and rehabilitation centers where a single appointment must atomically lock **3 physical dimensions at once** — **Specialist × Treatment Room × Shared Medical Equipment** plus mandatory **sterilization turnover buffers** — with mathematical zero-double-booking guarantees, atomic multi-session **Treatment Package deduction/refunds**, and an **immutable separated Commission Ledger**.

---

## Core Engineering Highlights (Beyond CRUD)

1. **Dual-Layer 3D Conflict Lock (Redis + PostgreSQL `btree_gist` Kernel)**
   - **Layer 1 — Ordered Multi-Key Redis Lock**: Acquires `SET NX PX` hold locks across `(specialist, room, equipment)` in strictly lexicographical key order (preventing AB/BA deadlocks) and releases via an atomic Lua compare-and-delete script.
   - **Layer 2 — PostgreSQL `EXCLUDE USING gist` Hard Invariant**: Even if Redis is down or bypassed, PostgreSQL enforces three independent exclusion constraints over a stored generated `occupied_range TSTZRANGE` (`[start_at, end_at + buffer_minutes)`):
     - `excl_specialist_time`
     - `excl_room_time`
     - `excl_equipment_time`
   - Any concurrent race condition triggers SQLSTATE `23P01` (`exclusion_violation`), mapped to HTTP `409 Conflict` identifying the exact colliding resource dimension (`SPECIALIST_CONFLICT`, `ROOM_CONFLICT`, or `EQUIPMENT_CONFLICT`).

2. **Built-In Live Concurrency Race Simulator (`POST /v1/bookings/race-test`)**
   - Releases up to **50 simultaneous Go goroutines** behind a channel barrier targeting the exact same 3D slot — with a toggle to **bypass Redis** and stress-test PostgreSQL's raw `btree_gist` kernel directly. Guarantees strictly **1 winner and `N-1` blocked collisions**.

3. **3D Availability Intersection Solver**
   - Intersects qualified specialists (`skill_tags`), compatible rooms (`room_type`), required bottleneck equipment (`equipment_type`), and existing `occupied_range` intervals (including sterilization turnover buffers) to surface guaranteed conflict-free 3D slot combinations.

4. **Atomic Package Session Ledger & Immutable Commission Journal**
   - Booking with a treatment package locks `customer_packages` with `SELECT ... FOR UPDATE`, atomically deducts `-1` session, writes a `package_ledger_entries` row, and commits alongside the `bookings` insert — if `btree_gist` rejects the slot, the deduction rolls back with zero leaked sessions.
   - Cancelling frees the exclusion constraint immediately (`WHERE status IN ('CONFIRMED', 'COMPLETED')`) and refunds `+1` session automatically when cancelled ≥ 2 hours before start.
   - Completing a session posts separated immutable **Specialist** and **Consultant** commission entries computed on the amortized package value (never retroactively altered by future price edits).

---

## Architecture Overview

```mermaid
flowchart LR
    UI["React 19 3D Timeline Matrix & Race Simulator"] --> API["Go 1.23 API (chi + pgx/v5)"]
    API -->|"1. Sorted Multi-Key SET NX PX"| REDIS[("Redis 7 Distributed Lock")]
    API -->|"2. Atomic Tx: FOR UPDATE Package + Insert Booking"| PG[("PostgreSQL 16 (btree_gist)")]
    PG -->|"3x EXCLUDE USING gist (23P01 Guard)"| API
    API -->|"3. Complete -> Immutable Postings"| COMM["Commission Ledger (Specialist + Consultant)"]
```

See [docs/architecture.md](docs/architecture.md) for constraint DDL, deadlock-free lock ordering, and rollback guarantees.

---

## Tech Stack

| Layer | Technology |
| :--- | :--- |
| **Backend API** | Go 1.23, `chi/v5`, `pgx/v5`, `go-redis/v9` |
| **Database & Locking** | PostgreSQL 16 (`btree_gist` + `TSTZRANGE` generated column + 3x `EXCLUDE USING gist`), Redis 7 Lua Locks |
| **Frontend UI** | React 19, Vite 6, TypeScript, Tailwind CSS v4, Lucide |
| **Testing & CI** | Go `go test`, TypeScript `tsc` + Vite build, GitHub Actions |
| **Infrastructure** | Docker Compose (`postgres:5440`, `redis:6383`, `api:8085`, `web:5177`) |

---

## Quickstart (One Command)

```bash
cp .env.example .env
docker compose up --build
```

Auto-seeds **4 specialists, 4 rooms, 3 shared medical devices, 4 services with turnover buffers, 3 customer packages**, and **4 sample bookings**:
- **3D Timeline Matrix & Race Tester**: http://localhost:5177
- **Go API Health**: http://localhost:8085/health

---

## Running Tests Locally

```bash
# Go solver & commission unit tests
cd apps/api
go test -v ./...

# React frontend typecheck & build
cd apps/web
npm install
npm run build
```

---

## License

MIT
