// Package events is a small in-process publish/subscribe bus used by the API
// event stream and by the notifier.
package events

import "sync"

// Event types.
const (
	// TypeReading carries a sensor.Reading.
	TypeReading = "reading"
	// TypeState carries the session state (or nil when there is none).
	TypeState = "state"
	// TypePoint carries a new point of the session history.
	TypePoint = "point"
	// TypeLog carries a new entry of the session log.
	TypeLog = "log"
)

// Event is one message on the bus.
type Event struct {
	Type string
	Data any
}

// Bus delivers the published events to all subscribers. A subscriber that
// does not keep up loses events instead of blocking the publisher.
type Bus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

// New returns an empty bus.
func New() *Bus {
	return &Bus{subs: map[chan Event]struct{}{}}
}

// Subscribe returns a channel with the events and a function to cancel the
// subscription.
func (b *Bus) Subscribe(buffer int) (<-chan Event, func()) {
	ch := make(chan Event, buffer)

	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once

	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			b.mu.Unlock()
			close(ch)
		})
	}
}

// Publish sends the event to all subscribers without blocking.
func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}
