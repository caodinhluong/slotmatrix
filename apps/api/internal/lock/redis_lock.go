package lock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Atomic all-or-nothing multi-key lock acquisition script (single RTT, zero partial lock leaks).
// Returns "" on success, or the first conflicting key name if already locked.
var acquireMultiLua = redis.NewScript(`
for i = 1, #KEYS do
	if redis.call("EXISTS", KEYS[i]) == 1 then
		return KEYS[i]
	end
end
for i = 1, #KEYS do
	redis.call("SET", KEYS[i], ARGV[1], "PX", ARGV[2])
end
return ""
`)

// Atomic multi-key release script: only deletes keys still owned by ARGV[1] token.
var releaseMultiLua = redis.NewScript(`
local released = 0
for i = 1, #KEYS do
	if redis.call("GET", KEYS[i]) == ARGV[1] then
		redis.call("DEL", KEYS[i])
		released = released + 1
	end
end
return released
`)

type MultiLock struct {
	client *redis.Client
	keys   []string
	token  string
}

func randomToken() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// BuildIntervalLockKeys generates sorted 15-minute bucket lock keys across the entire
// occupied interval [startAt, bufferEndAt) for Specialist, Room, and optional Equipment.
// This closes partial-overlap race windows (e.g. 10:00-11:00 vs 10:30-11:30) at the Redis layer.
func BuildIntervalLockKeys(
	specialistID int,
	roomID int,
	equipmentID *int,
	startAt time.Time,
	bufferEndAt time.Time,
	bucketSize time.Duration,
) []string {
	if bucketSize <= 0 {
		bucketSize = 15 * time.Minute
	}
	startUTC := startAt.UTC().Truncate(bucketSize)
	endUTC := bufferEndAt.UTC()
	if !endUTC.After(startUTC) {
		endUTC = startUTC.Add(bucketSize)
	}

	keys := make([]string, 0, 12)
	for cur := startUTC; cur.Before(endUTC); cur = cur.Add(bucketSize) {
		bucket := cur.Format("20060102T1504")
		if specialistID > 0 {
			keys = append(keys, fmt.Sprintf("slotlock:spec:%d:%s", specialistID, bucket))
		}
		if roomID > 0 {
			keys = append(keys, fmt.Sprintf("slotlock:room:%d:%s", roomID, bucket))
		}
		if equipmentID != nil && *equipmentID > 0 {
			keys = append(keys, fmt.Sprintf("slotlock:equip:%d:%s", *equipmentID, bucket))
		}
	}
	return DeduplicateAndSort(keys)
}

func DeduplicateAndSort(keys []string) []string {
	dedup := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			dedup = append(dedup, k)
		}
	}
	sort.Strings(dedup)
	return dedup
}

// AcquireOrderedLocks acquires all resource-interval keys atomically in one Redis Lua script call.
// If any key is already held, no locks are acquired and the first conflicting key is returned.
func AcquireOrderedLocks(ctx context.Context, client *redis.Client, keys []string, ttl time.Duration) (*MultiLock, string, error) {
	if client == nil || len(keys) == 0 {
		return &MultiLock{}, "", nil
	}
	dedup := DeduplicateAndSort(keys)
	if len(dedup) == 0 {
		return &MultiLock{}, "", nil
	}
	if ttl <= 0 {
		ttl = 3 * time.Second
	}

	token := randomToken()
	ttlMs := strconv.FormatInt(ttl.Milliseconds(), 10)
	busyKey, err := acquireMultiLua.Run(ctx, client, dedup, token, ttlMs).Text()
	if err != nil {
		return nil, "", fmt.Errorf("redis atomic multi-lock error: %w", err)
	}
	if busyKey != "" {
		return nil, busyKey, nil
	}
	return &MultiLock{client: client, keys: dedup, token: token}, "", nil
}

func (m *MultiLock) Release(ctx context.Context) {
	if m == nil || m.client == nil || len(m.keys) == 0 {
		return
	}
	_, _ = releaseMultiLua.Run(ctx, m.client, m.keys, m.token).Result()
}
