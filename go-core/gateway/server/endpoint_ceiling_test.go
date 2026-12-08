package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

const mediaCeilingRequest = "{\"model\":\"m\",\"prompt\":\"synthetic image\"}"
const mediaCeilingReply = "{\"data\":[{\"url\":\"https://media.invalid/image.png\"}]}"

func TestMediaEndpointRequestCeiling(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, mediaCeilingReply)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	ep, ok := gateway.LookupEndpoint(gateway.EndpointImagesGenerations)
	if !ok {
		t.Fatal("image generation endpoint is missing")
	}
	// Exercise the real endpoint handler with a small per-family bound.
	ep.MaxRequest = int64(len(mediaCeilingRequest))

	recorder := httptest.NewRecorder()
	s.serveEndpoint(recorder, endpointReq(ep.HTTPPath, mediaCeilingRequest+" "), ep)
	if recorder.Code != http.StatusRequestEntityTooLarge || calls.Load() != 0 {
		t.Fatalf("over limit: status=%d upstream calls=%d", recorder.Code, calls.Load())
	}
	entries, err := s.ledger.Reconcile()
	if err != nil || len(entries) != 0 {
		t.Fatalf("a refused request must not create an upstream attempt: %v, %v", entries, err)
	}

	recorder = httptest.NewRecorder()
	s.serveEndpoint(recorder, endpointReq(ep.HTTPPath, mediaCeilingRequest), ep)
	if recorder.Code != http.StatusOK || calls.Load() != 1 || recorder.Body.String() != mediaCeilingReply {
		t.Fatalf("at limit: status=%d upstream calls=%d body=%q", recorder.Code, calls.Load(), recorder.Body.String())
	}
}

func TestMediaEndpointReplyCeiling(t *testing.T) {
	s := &Server{}
	cases := []struct {
		name  string
		body  string
		write func(http.ResponseWriter, *http.Response, gateway.EndpointSpec) (ledger.Status, string, map[string]int64)
	}{
		{"json_image", mediaCeilingReply, func(w http.ResponseWriter, r *http.Response, ep gateway.EndpointSpec) (ledger.Status, string, map[string]int64) {
			return s.writeEndpointJSON(w, r.Body, ep, nil)
		}},
		{"plain_transcription", "synthetic transcription", func(w http.ResponseWriter, r *http.Response, ep gateway.EndpointSpec) (ledger.Status, string, map[string]int64) {
			status, reason := s.writeEndpointText(w, r, ep, nil)
			return status, reason, nil
		}},
		{"binary_speech", "ID3\x00\x01", s.writeBinaryReply},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ep := gateway.EndpointSpec{MaxReply: int64(len(tc.body))}
			response := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}
			recorder := httptest.NewRecorder()
			status, reason, _ := tc.write(recorder, response, ep)
			if status != ledger.StatusOK || reason != "" || recorder.Code != http.StatusOK || recorder.Body.String() != tc.body {
				t.Fatalf("at limit: status=%s reason=%q HTTP=%d body=%q", status, reason, recorder.Code, recorder.Body.String())
			}

			response.Body = io.NopCloser(strings.NewReader(tc.body + " "))
			recorder = httptest.NewRecorder()
			status, reason, usage := tc.write(recorder, response, ep)
			if status != ledger.StatusFailed || reason != "upstream_body" || recorder.Code != http.StatusBadGateway || usage != nil {
				t.Fatalf("over limit: status=%s reason=%q HTTP=%d usage=%v", status, reason, recorder.Code, usage)
			}
			if got := recorder.Body.String(); got != "upstream reply too large or unreadable\n" {
				t.Fatalf("an oversized reply must produce only the refusal, got %q", got)
			}
		})
	}
}

func TestMediaEndpointCancellationReachesUpstream(t *testing.T) {
	entered, cancelled, release := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			select {
			case cancelled <- struct{}{}:
			default:
			}
		case <-release:
		}
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	ctx, cancel := context.WithCancel(t.Context())
	req := endpointReq("/v1/images/generations", mediaCeilingRequest).WithContext(ctx)
	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	const wait = 5 * time.Second
	defer func() {
		cancel()
		close(release)
		select {
		case <-done:
		case <-time.After(wait):
			t.Error("image handler did not stop during cleanup")
		}
	}()
	go func() {
		defer close(done)
		s.Handler().ServeHTTP(recorder, req)
	}()

	select {
	case <-entered:
	case <-time.After(wait):
		t.Fatal("image request did not reach the upstream")
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(wait):
		t.Fatal("client cancellation did not reach the image upstream")
	}
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("cancelled image request did not finish")
	}
	entries, err := s.ledger.Reconcile()
	if err != nil || len(entries) != 1 || entries[0].Status == ledger.StatusOK || len(entries[0].Usage) != 0 {
		t.Fatalf("cancelled image request must leave one unsuccessful attempt with unknown usage: %v, %v", entries, err)
	}
}
