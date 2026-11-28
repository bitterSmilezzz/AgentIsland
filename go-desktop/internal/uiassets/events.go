package uiassets

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// eventEnvelope is the single SSE frame shape. Naming every event in the
// payload keeps one connection serving all names, including names added later.
type eventEnvelope struct {
	Event   string `json:"event"`
	Payload any    `json:"payload"`
}

type eventSubscriber struct {
	shell      string
	events     chan eventEnvelope
	navigation chan struct{}
}

// eventHub fans updates out to each WebView. Workbench navigation is retained
// until drained, so a reconnect or lazy window can catch up.
type eventHub struct {
	mu                sync.Mutex
	subscribers       map[*eventSubscriber]struct{}
	pendingNavigation []string
}

func (h *eventHub) broadcast(name string, payload any) {
	h.publish("", name, payload)
}

func (h *eventHub) publish(shell, name string, payload any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for subscriber := range h.subscribers {
		if shell != "" && subscriber.shell != shell {
			continue
		}
		select {
		case subscriber.events <- eventEnvelope{Event: name, Payload: payload}:
		default:
		}
	}
}

func (h *eventHub) enqueueNavigation(action string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	const limit = 32
	if len(h.pendingNavigation) == limit {
		copy(h.pendingNavigation, h.pendingNavigation[1:])
		h.pendingNavigation = h.pendingNavigation[:limit-1]
	}
	h.pendingNavigation = append(h.pendingNavigation, action)
	for subscriber := range h.subscribers {
		if subscriber.shell == workbenchShell {
			subscriber.notifyNavigation()
		}
	}
}

func (h *eventHub) drainNavigation(shell string) []string {
	if shell != workbenchShell {
		return []string{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	pending := h.pendingNavigation
	h.pendingNavigation = nil
	if len(pending) == 0 {
		return []string{}
	}
	return pending
}

func (s *eventSubscriber) notifyNavigation() {
	select {
	case s.navigation <- struct{}{}:
	default:
	}
}

func (h *eventHub) subscribe(shell string) *eventSubscriber {
	subscriber := &eventSubscriber{shell: shell, events: make(chan eventEnvelope, 8), navigation: make(chan struct{}, 1)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subscribers == nil {
		h.subscribers = make(map[*eventSubscriber]struct{})
	}
	h.subscribers[subscriber] = struct{}{}
	if shell == workbenchShell && len(h.pendingNavigation) != 0 {
		subscriber.notifyNavigation()
	}
	return subscriber
}

func (h *eventHub) unsubscribe(subscriber *eventSubscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subscribers, subscriber)
}

// events streams published events until the client disconnects.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "events requires GET")
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeError(w, http.StatusForbidden, "events requires a same-site request")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "events require streaming")
		return
	}
	subscriber := a.Events.subscribe(r.URL.Query().Get("shell"))
	defer a.Events.unsubscribe(subscriber)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := w.Write([]byte(": keep-alive\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case <-subscriber.navigation:
			if !writeEvent(w, flusher, eventEnvelope{Event: navigationEvent, Payload: map[string]bool{"pending": true}}) {
				return
			}
		case event := <-subscriber.events:
			if !writeEvent(w, flusher, event) {
				return
			}
		}
	}
}

func writeEvent(w http.ResponseWriter, flusher http.Flusher, event eventEnvelope) bool {
	payload, err := json.Marshal(event)
	if err != nil {
		return true
	}
	if _, err := w.Write([]byte("data: " + string(payload) + "\n\n")); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

// resetNavigation forgets queued workbench intents after the window is gone.
func (h *eventHub) resetNavigation() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pendingNavigation = nil
}
