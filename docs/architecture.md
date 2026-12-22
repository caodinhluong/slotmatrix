# SlotMatrix Architecture & Concurrency Design

## 1. PostgreSQL `btree_gist` 3D Exclusion Constraints

Application-level `SELECT COUNT(*) ... WHERE overlaps` checks fail under read-committed concurrency (TOCTOU race conditions). SlotMatrix pushes the final correctness invariant directly into PostgreSQL's GiST index locking mechanism using a stored generated `TSTZRANGE` that includes mandatory room/machine sterilization turnover time:

```sql
occupied_range TSTZRANGE GENERATED ALWAYS AS (tstzrange(start_at, buffer_end_at, '[)')) STORED,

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
```

Because cancelled rows fall outside the partial predicate `WHERE (status IN ('CONFIRMED', 'COMPLETED'))`, cancelling an appointment instantaneously releases all 3 resource dimensions without deleting historical booking records.

---

## 2. Deadlock-Free Ordered Redis Multi-Key Locking

When a booking touches 3 independent resources (`specialist`, `room`, `equipment`), acquiring locks in arbitrary order risks classic AB/BA deadlocks between overlapping requests. `internal/lock/redis_lock.go`:
1. Deduplicates and lexicographically sorts all resource lock keys (`slotlock:equip:...`, `slotlock:room:...`, `slotlock:spec:...`).
2. Acquires each key with `SET key token NX PX 3000`.
3. Immediately rolls back any already-held keys via an atomic Lua compare-and-delete script if any subsequent key is contended.

---

## 3. Atomic Package Deduction & Rollback Coupling

Treatment package deductions execute in the **same PostgreSQL transaction** as the `bookings` insert:
1. `SELECT remaining_sessions, price_per_session_vnd FROM customer_packages WHERE id = $1 FOR UPDATE`
2. Decrement `remaining_sessions` (`CHECK (remaining_sessions >= 0)`).
3. Insert `bookings` — if any of the three `EXCLUDE USING gist` constraints throws `23P01`, the transaction rolls back atomically, restoring `remaining_sessions` with zero drift.
4. Append immutable `package_ledger_entries` row (`-1`, `SESSION_USED`).
