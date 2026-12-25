# SlotMatrix v2.0 — 3D Multi-Resource Booking & Conflict-Lock Engine

**SlotMatrix** is a production-grade clinic & studio scheduling engine built with **Go 1.23**, **PostgreSQL 16 (`btree_gist`)**, **Redis 7 (Atomic Lua Multi-Interval Locks)**, and **React 19 + Tailwind v4**. It solves real-time 3-dimensional scheduling across **Specialist × Room × Shared Medical Equipment** with mandatory sterilization turnover buffers, **atomic in-place rescheduling**, **3-tier clinic RBAC**, **prepaid treatment package ledgers (`FOR UPDATE`)**, **immutable split commissions**, **priority waitlist auto-matching**, **utilization analytics**, **RFC 4180 formula-safe CSV exports**, and **real-time multi-desk Server-Sent Events (SSE)**.

---

## Architecture Overview

```mermaid
flowchart LR
    Web["React 19 + Tailwind v4\n5-Tab Clinic Console\n(AuthGate + LIVE SSE)"] -->|HS256 JWT Bearer + EventSource| API["Go 1.23 Chi Server\ninternal/server"]

    subgraph Domain["Pure Go Engines (91.7% Stmt Cov)"]
        Solver["internal/engine\n3D Availability + Utilization + Commissions"]
        Auth["internal/auth\nPBKDF2-SHA256 + HS256 JWT + RBAC"]
        Csv["internal/csvx\nRFC 4180 + Formula-Injection Guard"]
        Lock["internal/lock\n15m Interval Buckets + Atomic Lua"]
    end

    API --> Domain
    Lock -->|Single-RTT Atomic Lua Acquire/Release| Redis[("Redis 7\nFast-Path Conflict Shield")]
    API -->|TX + FOR UPDATE + btree_gist + Sequence| PG[("PostgreSQL 16\n3D Exclusion + Ledgers + Waitlist + Audit")]
    API -->|Go Fan-Out Channels| SSE["Live SSE Broadcaster\n/v1/events/stream"]
    SSE --> Web
```

---

## Core Engineering Highlights (v2.0.0)

| Capability | Implementation Details |
| :--- | :--- |
| **Dual-Layer 3D Conflict Lock** | **Layer 1**: Redis 7 atomic single-RTT Lua script locks sorted 15-minute buckets across the full `[startAt, bufferEndAt)` window for Specialist, Room, and Equipment (closing partial-overlap windows). **Layer 2**: PostgreSQL `btree_gist` `EXCLUDE USING gist` constraints on generated `TSTZRANGE` enforce mathematical zero double-booking even if Redis is bypassed. |
| **3D Availability Solver** | `engine.FindAvailable3DSlots` intersects qualified skill tags, compatible room types, shared bottleneck equipment, and mandatory sterilization buffers across business hours (`09:00–19:00 UTC`). |
| **Atomic In-Place Reschedule** | `PATCH /v1/bookings/{id}/reschedule` moves a `CONFIRMED` booking without cancel-and-rebook risk; `btree_gist` rejects overlapping targets (`409`) while keeping the original slot intact. |
| **3-Tier Clinic RBAC & Audit** | Pure-Go PBKDF2-HMAC-SHA256 + HS256 JWT across `VIEWER < RECEPTIONIST < CLINIC_ADMIN`, logging every mutation and race stress run to immutable `audit_logs`. |
| **Package Ledger & Waitlist Auto-Match** | `SELECT ... FOR UPDATE` prevents negative package sessions under parallel redemption races (`409 PACKAGE_DEPLETED`). Cancellations apply `>=2h` refund vs `<2h` forfeit policy and automatically return matching `WAITING` waitlist entries. |
| **Immutable Split Commissions & CSV** | Completing a session posts separated `SPECIALIST` and `CONSULTANT` (`5%`) journal rows anchored to amortized package or retail value, exportable via RFC 4180 formula-safe CSV (`/v1/bookings/export.csv`, `/v1/commissions/export.csv`). |
| **Utilization Analytics & Live SSE** | Per-specialist, per-room, and per-equipment utilization %, buffer overhead, bottleneck alerts (`>=70%`), and instant multi-desk SSE push (`/v1/events/stream`). |

---

## Demo Accounts (Seeded Automatically)

| Role | Email | Password | Permissions |
| :--- | :--- | :--- | :--- |
| **Clinic Director** | `admin@slotmatrix.dev` | `Admin@2026` | Full access: bookings, atomic reschedule, live N-goroutine race tester, utilization analytics & governance audit trail. |
| **Front Desk** | `desk@slotmatrix.dev` | `Desk@2026` | Day-to-day ops: 3D booking, reschedule, complete/cancel, sell treatment packages & manage priority waitlist. |
| **Finance Auditor** | `viewer@slotmatrix.dev` | `Viewer@2026` | Read-only visibility across 3D matrix, package/commission ledgers, utilization heatmaps, CSV exports & LIVE SSE. |

---

## Quick Start

### Option 1 — Full Docker Compose Stack

```bash
cp .env.example .env
make up
```

- **Clinic Console (React 19)**: http://localhost:5177
- **Go 1.23 API Health**: http://localhost:8085/health

Tear down cleanly:

```bash
make down
```

### Option 2 — Local Development

```bash
# 1. Start PostgreSQL 16 (:5440) + Redis 7 (:6383)
docker compose up -d postgres redis

# 2. Run Go API (:8085)
cd apps/api && go run ./cmd/server

# 3. Run React 19 Vite Console (:5177)
cd apps/web && npm install && npm run dev
```

---

## 5-Layer Automated Verification Suite

All 5 layers execute in CI (`.github/workflows/ci.yml`) and are reproducible locally via `Makefile`:

| Layer | Suite | Scope | Verified Result |
| :--- | :--- | :--- | :--- |
| **Layer 1** | Go Unit + `go vet` + Coverage | `internal/auth` (`94.3%`), `internal/engine` (`97.9%`), `internal/csvx` (`100.0%`), `internal/lock` (`63.8%`) | **13 / 13 passed** (**`91.7%`** combined statement coverage, `0` vet issues) |
| **Layer 2** | React 19 Vitest + `tsc` + Vite Build | RBAC/timeline geometry/utilization helpers, strict TypeScript check, production bundle | **3 / 3 passed**, **0 TS errors**, clean production build |
| **Layer 3** | Real PostgreSQL 16 + Redis 7 Integration (`internal/server`) | 3-tier RBAC, 3D + sterilization buffer conflict rejection, atomic reschedule, package sale/refund/forfeit & commissions, waitlist auto-match, utilization/CSV & Live SSE | **6 / 6 passed** |
| **Layer 4** | Real PostgreSQL 16 + Redis 7 Concurrency Stress (`internal/server`) | 20-way same-slot storm (Redis Lua + PG, `0.27s`), 20-way partial-overlap storm bypassing Redis (raw PG `btree_gist`, `8.49s`), 10-way package depletion race (stock=3 -> `3` `201` / `7` `409`, stock=`0`) | **3 / 3 passed** (`0` double-bookings, `0` HTTP `500`s) |
| **Layer 5** | Playwright Real Chromium Full-Stack E2E | 3 end-to-end journeys: Viewer RBAC locks -> Admin Switch & LIVE SSE; Waitlist -> 3D Book -> Atomic Reschedule -> Complete & Commission -> Package Sale -> Cancel Auto-Match; Live 20-Goroutine Race -> Utilization & Audit Trail | **3 / 3 passed** (`6.1s`) |

---

## Architecture Decision Records

- [ADR 001 — Dual-Layer Concurrency Control: Atomic Redis Lua Multi-Interval Locks + PostgreSQL `btree_gist`](docs/adr/001-dual-layer-atomic-lua-interval-locks-and-btree-gist.md)
- [ADR 002 — Three-Tier Clinic RBAC, Atomic In-Place Reschedule & Immutable Financial Ledgers](docs/adr/002-three-tier-clinic-rbac-atomic-reschedule-and-ledgers.md)
