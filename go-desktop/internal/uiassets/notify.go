package uiassets

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
)

func deeplinkEventType(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "completed", "complete", "done":
		return "completed"
	case "attention", "confirm", "wait":
		return "attention"
	case "costspike", "cost", "budget", "alert":
		return "costSpike"
	case "question":
		return "question"
	case "failure":
		return "failure"
	case "review":
		return "review"
	case "schedule":
		return "schedule"
	case "chief":
		return "chief"
	default:
		return "completed"
	}
}

func (a *API) notifyExternal(w http.ResponseWriter, body json.RawMessage) {
	// NOT-01 measures this stretch: the structured hook reaching the local HTTP
	// handler, then the event being enqueued. The closure is armed before any
	// parsing so the interval covers what the requirement names.
	done := a.StartNotifyIntake()
	var request struct {
		Agent   string `json:"agent"`
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid notification arguments")
		return
	}
	profiles := agents.BuiltinProfiles()
	var profile *agents.AgentProfile
	for index := range profiles {
		candidate := profiles[index]
		if strings.EqualFold(candidate.ID, strings.TrimSpace(request.Agent)) {
			profile = &candidate
			break
		}
	}
	if profile == nil || a.TaskEvents == nil {
		writeJSON(w, false)
		return
	}
	now := a.now().UnixMilli()
	event := events.Event{
		ID: fmt.Sprintf("deeplink-%d", now), AgentID: profile.ID, AgentName: profile.Name,
		EventType: deeplinkEventType(request.Kind), Timestamp: now, ExternallyDelivered: true,
		Target: agents.Resolve(agents.Profile{ID: profile.ID, Bundles: profile.BundleIDs}, nil),
	}
	if request.Message != "" {
		value := request.Message
		event.Message = &value
	}
	if request.Detail != "" {
		value := request.Detail
		event.Detail = &value
	}
	if err := a.TaskEvents.Push(event); err != nil {
		writeJSON(w, false)
		return
	}
	// Recorded only after Push returned: a refused event never entered the queue,
	// so its acceptance time is not part of this latency.
	done()
	writeJSON(w, true)
}

func (a *API) clearLatestEvent(w http.ResponseWriter) {
	if a.TaskEvents != nil {
		a.TaskEvents.Ack()
	}
	writeJSON(w, nil)
}

var _ = time.Now
