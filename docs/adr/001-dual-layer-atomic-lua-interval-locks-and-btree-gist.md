# ADR 001: Dual-Layer Concurrency Control — Atomic Redis Lua Multi-Interval Locks + PostgreSQL `btree_gist`

- **Status**: Accepted (v2.0.0)
- **Context**: A multi-resource aesthetic/rehab clinic booking must atomically lock **three independent dimensions simultaneously** (`Specialist × Room × Shared Medical Equipment`) across the entire occupied interval `[start_at, end_at + sterilization_buffer)`. Double-booking any single dimension (e.g., two different doctors booking two different rooms that both require the clinic's sole `PicoSure Pro Laser #1` at overlapping times `10:00–11:00` and `10:30–11:30`) causes physical clinic collisions.

## Problems Identified in v1 MVP

1. **Start-Minute Redis Bucket Blind Spot**: Locking only `slotlock:<dim>:<id>:<startAt>` failed to block partial-interval overlaps (`10:00` vs `10:30`) at the Redis tier.
2. **Multi-RTT Partial Lock Acquisition**: Issuing sequential `SET NX` calls per resource key introduced unnecessary round-trips and transient partial locks on collision.
3. **PostgreSQL Multi-GiST Speculative Deadlock (`40P01`)**: When Redis is bypassed under high concurrency (e.g., 20 simultaneous overlapping INSERTs hitting all 3 `EXCLUDE USING gist` indexes), PostgreSQL raises both `23P01` (`exclusion_violation`) and `40P01` (`deadlock_detected`) while enforcing serializability across multiple GiST trees.

## Decisions

1. **Layer 1 — Interval-Bucketed Atomic Redis Lua Multi-Lock (`internal/lock/redis_lock.go`)**:
   - `BuildIntervalLockKeys` projects `[startAt, bufferEndAt)` into 15-minute buckets across Specialist, Room, and optional Equipment (e.g., a 60m occupied laser session generates 12 sorted keys).
   - `acquireMultiLua` checks `EXISTS` across all keys in one atomic Lua script before setting any key (`SET ... PX`), guaranteeing **zero partial locks** and catching partial-interval overlaps in a single Redis round-trip.
   - `releaseMultiLua` verifies ownership token equality across all keys atomically before deletion.

2. **Layer 2 — PostgreSQL `btree_gist` 3D Exclusion Constraints + Sequence (`internal/db/schema.go`)**:
   - A generated `TSTZRANGE` column `occupied_range = tstzrange(start_at, buffer_end_at, '[)')` is guarded by three conditional `EXCLUDE USING gist` constraints (`excl_specialist_time`, `excl_room_time`, `excl_equipment_time`) for `status IN ('CONFIRMED', 'COMPLETED')`.
   - Both SQLSTATE `23P01` and multi-GiST contention `40P01`/`40001` map cleanly to **HTTP `409 Conflict`** (`blockedByLayer: "postgres_btree_gist"`), guaranteeing mathematical correctness even if Redis is completely unavailable.
   - Booking codes allocate from `booking_code_seq` (`nextval('booking_code_seq')`) rather than in-memory counters.

## Benchmark Evidence (Layer 4 Stress Tests)

- **20-way Same-Slot Storm (Redis Lua + PG `btree_gist`)**: `1` winner, `19` `409 Conflict`, `0` 500s — completed in **`0.27s`**.
- **20-way Partial-Overlap Storm (`bypassRedisLock=true`, raw PG `btree_gist`)**: `1` winner, `19` `409 Conflict` (`postgres_btree_gist`), `0` 500s — completed in **`8.49s`**, proving both raw DB safety and the **~31× latency shield** delivered by Redis Lua!
