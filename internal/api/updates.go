package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Canonical SSE invalidation topic names emitted by GET /api/v1/updates.
const (
	TopicCameras    = "cameras"
	TopicOverview   = "overview"
	TopicEvents     = "events"
	TopicRecordings = "recordings"
	TopicStorage    = "storage"
	TopicBackups    = "backups"
	TopicSettings   = "settings"
	TopicUsers      = "users"
	TopicKeys       = "keys"
	TopicLogs       = "logs"

	sseSubscriberBuffer = 32
	sseKeepalivePeriod  = 15 * time.Second
	stateChangeDebounce = 150 * time.Millisecond
)

type sseUpdateMessage struct {
	Topic string `json:"topic"`
	TS    string `json:"ts"`
}

type updateSubscriber struct {
	mu      sync.Mutex
	pending map[string]struct{}
	ch      chan string
}

func newUpdateSubscriber() *updateSubscriber {
	return &updateSubscriber{
		pending: make(map[string]struct{}),
		ch:      make(chan string, sseSubscriberBuffer),
	}
}

func (sub *updateSubscriber) enqueue(topic string) {
	sub.mu.Lock()
	if _, exists := sub.pending[topic]; exists {
		sub.mu.Unlock()
		return
	}
	sub.pending[topic] = struct{}{}
	sub.mu.Unlock()

	select {
	case sub.ch <- topic:
	default:
		sub.mu.Lock()
		delete(sub.pending, topic)
		sub.mu.Unlock()
	}
}

func (sub *updateSubscriber) ack(topic string) {
	sub.mu.Lock()
	delete(sub.pending, topic)
	sub.mu.Unlock()
}

type updateBroker struct {
	mu             sync.Mutex
	closed         bool
	subscribers    map[*updateSubscriber]struct{}
	lastSent       map[string]time.Time
	debounceTimers map[string]*time.Timer
}

func newUpdateBroker() *updateBroker {
	return &updateBroker{
		subscribers:    make(map[*updateSubscriber]struct{}),
		lastSent:       make(map[string]time.Time),
		debounceTimers: make(map[string]*time.Timer),
	}
}

func (b *updateBroker) subscribe() *updateSubscriber {
	sub := newUpdateSubscriber()
	b.mu.Lock()
	if !b.closed {
		b.subscribers[sub] = struct{}{}
	}
	b.mu.Unlock()
	return sub
}

func (b *updateBroker) unsubscribe(sub *updateSubscriber) {
	b.mu.Lock()
	delete(b.subscribers, sub)
	b.mu.Unlock()
}

func (b *updateBroker) notify(topics ...string) {
	if len(topics) == 0 {
		return
	}
	b.mu.Lock()
	if b.closed || len(b.subscribers) == 0 {
		b.mu.Unlock()
		return
	}
	subs := make([]*updateSubscriber, 0, len(b.subscribers))
	for sub := range b.subscribers {
		subs = append(subs, sub)
	}
	b.mu.Unlock()

	for _, topic := range topics {
		if topic == "" {
			continue
		}
		for _, sub := range subs {
			sub.enqueue(topic)
		}
	}
}

func (b *updateBroker) notifyDebounced(window time.Duration, topics ...string) {
	if window <= 0 {
		b.notify(topics...)
		return
	}
	now := time.Now()
	var immediate []string

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	for _, topic := range topics {
		if topic == "" {
			continue
		}
		last := b.lastSent[topic]
		if last.IsZero() || now.Sub(last) >= window {
			b.lastSent[topic] = now
			if timer, ok := b.debounceTimers[topic]; ok {
				timer.Stop()
				delete(b.debounceTimers, topic)
			}
			immediate = append(immediate, topic)
			continue
		}
		if _, scheduled := b.debounceTimers[topic]; scheduled {
			continue
		}
		delay := window - now.Sub(last)
		t := topic
		b.debounceTimers[t] = time.AfterFunc(delay, func() {
			b.flushDebounced(t)
		})
	}
	b.mu.Unlock()

	if len(immediate) > 0 {
		b.notify(immediate...)
	}
}

func (b *updateBroker) flushDebounced(topic string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	delete(b.debounceTimers, topic)
	b.lastSent[topic] = time.Now()
	b.mu.Unlock()

	b.notify(topic)
}

func (b *updateBroker) close() {
	b.mu.Lock()
	b.closed = true
	for topic, timer := range b.debounceTimers {
		timer.Stop()
		delete(b.debounceTimers, topic)
	}
	clear(b.subscribers)
	b.mu.Unlock()
}

// NotifyUpdate broadcasts one or more topic invalidations to connected SSE clients.
func (s *Server) NotifyUpdate(topics ...string) {
	if s == nil || s.updates == nil {
		return
	}
	s.updates.notify(topics...)
}

// NotifyCameraStateChange broadcasts debounced camera and overview invalidations
// in response to media.Hub state, metadata, or recording transitions.
func (s *Server) NotifyCameraStateChange(_ string) {
	if s == nil || s.updates == nil {
		return
	}
	s.updates.notifyDebounced(stateChangeDebounce, TopicCameras, TopicOverview)
}

func (s *Server) handleUpdatesSSE(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	sub := s.updates.subscribe()
	defer s.updates.unsubscribe(sub)

	w.WriteHeader(http.StatusOK)
	if err := writeSSETopic(w, rc, "ready"); err != nil {
		return nil
	}

	keepalive := time.NewTicker(sseKeepalivePeriod)
	defer keepalive.Stop()

	reqDone := r.Context().Done()
	srvDone := s.streamCtx.Done()

	for {
		select {
		case <-reqDone:
			return nil
		case <-srvDone:
			return nil
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return nil
			}
			_ = rc.Flush()
		case topic := <-sub.ch:
			sub.ack(topic)
			if err := writeSSETopic(w, rc, topic); err != nil {
				return nil
			}
		}
	}
}

func writeSSETopic(w http.ResponseWriter, rc *http.ResponseController, topic string) error {
	payload, err := json.Marshal(sseUpdateMessage{
		Topic: topic,
		TS:    time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
		return err
	}
	_ = rc.Flush()
	return nil
}
