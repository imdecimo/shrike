// Package realtime is a per-event in-memory event hub: a monotonic seq per
// event, a replay ring, and topic-filtered subscribers.
package realtime

import (
	"context"
	"errors"
	"sync"
	"time"
)

var ErrInvalidTopic = errors.New("realtime: 未知主题")

var topics = map[string]bool{
	"scoreboard": true, "gameboxes": true, "submissions": true,
	"bulletins": true, "round": true,
}

func ValidTopic(topic string) bool { return topics[topic] }

type Event struct {
	Topic string    `json:"topic"`
	Seq   uint64    `json:"seq"`
	Type  string    `json:"type"`
	Data  any       `json:"data"`
	At    time.Time `json:"at"`
}

type SnapshotFunc func(ctx context.Context, eventID int64, topic string) (any, error)

type Hub struct {
	mu     sync.Mutex
	states map[int64]*state
	// seqs keeps the last published seq per event after its state is
	// reclaimed, so a recreated state never rewinds and replays a seq a
	// client has already consumed.
	seqs     map[int64]uint64
	snapshot SnapshotFunc
	ringSize int
	buffer   int
}

type state struct {
	seq  uint64
	ring []Event
	subs map[*Subscriber]struct{}
}

type Subscriber struct {
	hub       *Hub
	eventID   int64
	topics    map[string]bool
	ch        chan Event
	closeOnce sync.Once
}

func New(ringSize, buffer int) *Hub {
	if ringSize <= 0 {
		ringSize = 512
	}
	if buffer <= 0 {
		buffer = 64
	}
	return &Hub{states: map[int64]*state{}, seqs: map[int64]uint64{}, ringSize: ringSize, buffer: buffer}
}

func (h *Hub) SetSnapshot(fn SnapshotFunc) {
	h.mu.Lock()
	h.snapshot = fn
	h.mu.Unlock()
}

func (h *Hub) stateLocked(eventID int64) *state {
	st := h.states[eventID]
	if st == nil {
		st = &state{seq: h.seqs[eventID], subs: map[*Subscriber]struct{}{}}
		h.states[eventID] = st
	}
	return st
}

func (h *Hub) Publish(eventID int64, topic string, data any) {
	if !ValidTopic(topic) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.stateLocked(eventID)
	st.seq++
	h.seqs[eventID] = st.seq
	ev := Event{Topic: topic, Seq: st.seq, Type: "event", Data: data, At: time.Now().UTC()}
	st.ring = append(st.ring, ev)
	if len(st.ring) > h.ringSize {
		st.ring = append([]Event(nil), st.ring[len(st.ring)-h.ringSize:]...)
	}
	for sub := range st.subs {
		if !sub.topics[topic] {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			delete(st.subs, sub)
			sub.closeOnce.Do(func() { close(sub.ch) })
		}
	}
}

func (h *Hub) Subscribe(ctx context.Context, eventID int64, requested []string, since uint64) (*Subscriber, []Event, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if len(requested) == 0 {
		return nil, nil, false, ErrInvalidTopic
	}
	topicSet := make(map[string]bool, len(requested))
	for _, topic := range requested {
		if !ValidTopic(topic) {
			return nil, nil, false, ErrInvalidTopic
		}
		topicSet[topic] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.stateLocked(eventID)
	needSnapshot := since == 0 || len(st.ring) == 0 || since > st.seq || since+1 < st.ring[0].Seq
	var replay []Event
	if !needSnapshot {
		for _, ev := range st.ring {
			if ev.Seq > since && topicSet[ev.Topic] {
				replay = append(replay, ev)
			}
		}
	}
	sub := &Subscriber{hub: h, eventID: eventID, topics: topicSet, ch: make(chan Event, h.buffer)}
	st.subs[sub] = struct{}{}
	return sub, replay, needSnapshot, nil
}

func (h *Hub) CurrentSeq(eventID int64) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st := h.states[eventID]; st != nil {
		return st.seq
	}
	return h.seqs[eventID]
}

func (h *Hub) Snapshot(ctx context.Context, eventID int64, topic string) (any, error) {
	if !ValidTopic(topic) {
		return nil, ErrInvalidTopic
	}
	h.mu.Lock()
	fn := h.snapshot
	h.mu.Unlock()
	if fn == nil {
		return nil, errors.New("realtime: snapshot provider 未配置")
	}
	return fn(ctx, eventID, topic)
}

func (s *Subscriber) Events() <-chan Event { return s.ch }

func (s *Subscriber) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if st := s.hub.states[s.eventID]; st != nil {
		delete(st.subs, s)
		if len(st.subs) == 0 {
			delete(s.hub.states, s.eventID)
		}
	}
	s.closeOnce.Do(func() { close(s.ch) })
}
