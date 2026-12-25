package lock

import (
	"context"
	"testing"
	"time"
)

func TestBuildIntervalLockKeys_CoversEntireWindowAndCatchesPartialOverlap(t *testing.T) {
	eq := 1
	t1000 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	t1100 := t1000.Add(60 * time.Minute) // 45m treatment + 15m sterilization buffer
	t1030 := t1000.Add(30 * time.Minute)
	t1130 := t1030.Add(60 * time.Minute)

	// 4 buckets (10:00, 10:15, 10:30, 10:45) x 3 dimensions = 12 sorted keys
	keysA := BuildIntervalLockKeys(1, 1, &eq, t1000, t1100, 15*time.Minute)
	if len(keysA) != 12 {
		t.Fatalf("expected 12 interval lock keys (4 buckets x 3 resources), got %d", len(keysA))
	}

	// Partial overlap: different specialist & room, SAME shared PicoSure #1 at 10:30..11:30
	keysB := BuildIntervalLockKeys(2, 2, &eq, t1030, t1130, 15*time.Minute)
	setA := make(map[string]bool, len(keysA))
	for _, k := range keysA {
		setA[k] = true
	}

	var sharedEquipKeys int
	for _, k := range keysB {
		if setA[k] {
			sharedEquipKeys++
		}
	}
	if sharedEquipKeys != 2 { // 10:30 and 10:45 equipment buckets overlap!
		t.Fatalf("expected 2 overlapping equipment bucket keys (10:30 & 10:45), got %d", sharedEquipKeys)
	}
}

func TestBuildIntervalLockKeys_DefaultBucketAndNilEquipment(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	keys := BuildIntervalLockKeys(3, 4, nil, t0, t0, 0) // end <= start defaults to 1 bucket of 15m
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys (spec + room), got %d: %v", len(keys), keys)
	}
}

func TestAcquireOrderedLocks_NilClientNoopSafe(t *testing.T) {
	ml, busy, err := AcquireOrderedLocks(context.Background(), nil, []string{"b", "a", "", "a"}, time.Second)
	if err != nil || busy != "" || ml == nil {
		t.Fatalf("expected nil-client lock to be safe no-op, got ml=%v busy=%q err=%v", ml, busy, err)
	}
	ml.Release(context.Background())

	dedup := DeduplicateAndSort([]string{"z", "a", "", "a", "m"})
	if len(dedup) != 3 || dedup[0] != "a" || dedup[1] != "m" || dedup[2] != "z" {
		t.Fatalf("unexpected dedup result: %v", dedup)
	}
}
