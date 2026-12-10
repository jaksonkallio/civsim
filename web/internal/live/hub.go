// Package live fans out "these players changed" notifications from ingest to open SSE streams.
// It carries only identifiers: subscribers re-read what they display from the database, so the
// live view and a page refresh can never disagree.
package live

import "sync"

// Change says that new stats were stored for some players of a world, or that its Chronicle
// gained entries.
type Change struct {
	WorldID    string
	PlayerUIDs []string
	Chronicle  bool
}

// Has reports whether the change touches the given player.
func (c Change) Has(playerUID string) bool {
	for _, uid := range c.PlayerUIDs {
		if uid == playerUID {
			return true
		}
	}
	return false
}

// subscriberBuffer bounds how far a slow subscriber can fall behind. A full buffer drops the
// change, which is harmless: streams also refresh on a timer.
const subscriberBuffer = 64

type Hub struct {
	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

func NewHub() *Hub {
	return &Hub{subs: map[*Subscription]struct{}{}}
}

type Subscription struct {
	C       <-chan Change
	c       chan Change
	worldID string
	hub     *Hub
}

// Subscribe returns a subscription to changes in one world. Close it when done.
func (h *Hub) Subscribe(worldID string) *Subscription {
	c := make(chan Change, subscriberBuffer)
	s := &Subscription{C: c, c: c, worldID: worldID, hub: h}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

func (s *Subscription) Close() {
	s.hub.mu.Lock()
	delete(s.hub.subs, s)
	s.hub.mu.Unlock()
}

// PlayersChanged publishes a change to every subscriber of the world. It never blocks.
func (h *Hub) PlayersChanged(worldID string, playerUIDs []string) {
	if len(playerUIDs) == 0 {
		return
	}
	h.publish(Change{WorldID: worldID, PlayerUIDs: playerUIDs})
}

// ChronicleChanged publishes that the world's Chronicle gained entries. It never blocks.
func (h *Hub) ChronicleChanged(worldID string) {
	h.publish(Change{WorldID: worldID, Chronicle: true})
}

func (h *Hub) publish(ch Change) {
	worldID := ch.WorldID
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if s.worldID != worldID {
			continue
		}
		select {
		case s.c <- ch:
		default:
		}
	}
}
