package server

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"
)

type LiveEvent struct {
	EventType string `json:"eventType"`
	Message   string `json:"message"`
	Actor     string `json:"actor"`
	EntityID  string `json:"entityId,omitempty"`
	Timestamp string `json:"timestamp"`
}

type Broadcaster struct {
	mu     sync.RWMutex
	subs   map[int64]chan string
	nextID atomic.Int64
}

func NewBroadcaster() *Broadcaster {
	return &Broadcaster{
		subs: make(map[int64]chan string),
	}
}

func (b *Broadcaster) Subscribe() (int64, <-chan string) {
	id := b.nextID.Add(1)
	ch := make(chan string, 32)
	b.mu.Lock()
	b.subs[id] = ch
	b.mu.Unlock()
	return id, ch
}

func (b *Broadcaster) Unsubscribe(id int64) {
	b.mu.Lock()
	if ch, ok := b.subs[id]; ok {
		delete(b.subs, id)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *Broadcaster) Publish(eventType, message, actor, entityID string) {
	payload, err := json.Marshal(LiveEvent{
		EventType: eventType,
		Message:   message,
		Actor:     actor,
		EntityID:  entityID,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	data := string(payload)
	b.mu.RLock()
	for _, ch := range b.subs {
		select {
		case ch <- data:
		default:
			// drop if slow consumer buffer full
		}
	}
	b.mu.RUnlock()
}
