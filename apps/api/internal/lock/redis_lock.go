package lock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"time"

	"github.com/redis/go-redis/v9"
)

var releaseLua = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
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

// AcquireOrderedLocks acquires Redis SET NX PX locks in strictly sorted key order
// across (specialist, room, equipment) to prevent deadlocks under concurrent spikes.
// If any resource lock is already held, all previously acquired keys are released immediately.
func AcquireOrderedLocks(ctx context.Context, client *redis.Client, keys []string, ttl time.Duration) (*MultiLock, string, error) {
	if client == nil || len(keys) == 0 {
		return &MultiLock{}, "", nil
	}
	dedup := make([]string, 0, len(keys))
	seen := map[string]struct{}{}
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

	token := randomToken()
	acquired := make([]string, 0, len(dedup))

	for _, key := range dedup {
		ok, err := client.SetNX(ctx, key, token, ttl).Result()
		if err != nil {
			// Roll back partial locks on Redis error
			(&MultiLock{client: client, keys: acquired, token: token}).Release(ctx)
			return nil, "", fmt.Errorf("redis lock error on %s: %w", key, err)
		}
		if !ok {
			(&MultiLock{client: client, keys: acquired, token: token}).Release(ctx)
			return nil, key, nil
		}
		acquired = append(acquired, key)
	}

	return &MultiLock{client: client, keys: acquired, token: token}, "", nil
}

func (m *MultiLock) Release(ctx context.Context) {
	if m == nil || m.client == nil || len(m.keys) == 0 {
		return
	}
	for _, k := range m.keys {
		_, _ = releaseLua.Run(ctx, m.client, []string{k}, m.token).Result()
	}
}
