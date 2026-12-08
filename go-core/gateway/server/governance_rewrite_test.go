package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestGovernanceRewriteReachesTheUpstream pins that a declared rewrite changes
// what the upstream parses, not just what a config file says. The body is read
// at the upstream and the field is asserted there.
func TestGovernanceRewriteReachesTheUpstream(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{
		Name: "ask-for-usage", Point: gateway.StageRequest, Kind: gateway.KindRewrite,
		Path: "stream_options.include_usage", Value: "true",
	}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusOK {
		t.Fatalf("the request must pass: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("exactly one upstream request: %d", len(*seen))
	}
	var forwarded map[string]any
	if err := json.Unmarshal([]byte((*seen)[0]), &forwarded); err != nil {
		t.Fatalf("the upstream must receive JSON: %v (%s)", err, (*seen)[0])
	}
	options, ok := forwarded["stream_options"].(map[string]any)
	if !ok {
		t.Fatalf("the field was not injected: %s", (*seen)[0])
	}
	if options["include_usage"] != true {
		t.Fatalf("the value was not injected: %v", options)
	}
	// Every other field of the caller body survives: a rewrite is an edit,
	// not a replacement.
	if forwarded["model"] != "m" {
		t.Fatalf("the model was lost: %v", forwarded)
	}
}

// TestGovernanceRewriteIsRecordedInTheLedger pins that a stage which changed a
// request is named in the record of that request. Without it the ledger cannot
// answer why an upstream saw a field the client never sent.
func TestGovernanceRewriteIsRecordedInTheLedger(t *testing.T) {
	up, _ := upstreamRecorder(t)
	stages := []gateway.StageConfig{{
		Name: "ask-for-usage", Point: gateway.StageRequest, Kind: gateway.KindRewrite,
		Path: "model", Value: "\"m\"",
	}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the request must pass: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	found := false
	for _, tag := range entries[0].Tags {
		if tag == governanceAppliedPrefix+"ask-for-usage" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the applied stage must be named in the ledger: %+v", entries[0].Tags)
	}
}

// TestGovernanceRewriteSkipIsRecorded pins the one case where a declared
// rewrite does not run: a multipart body has no JSON fields to set. Skipping it
// silently would leave a ledger that cannot tell "no rule matched" from "a rule
// was configured and this body could not carry it".
func TestGovernanceRewriteSkipIsRecorded(t *testing.T) {
	up, _ := upstreamRecorder(t)
	stages := []gateway.StageConfig{{
		Name: "ask-for-usage", Point: gateway.StageRequest, Kind: gateway.KindRewrite,
		Path: "stream_options.include_usage", Value: "true",
	}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	const boundary = "X-BOUNDARY"
	body := "--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"model\"\r\n\r\nm\r\n" +
		"--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"a.wav\"\r\n" +
		"Content-Type: audio/wav\r\n\r\naudio-bytes\r\n" +
		"--" + boundary + "--\r\n"
	r := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("the multipart request must pass: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	found := false
	for _, tag := range entries[0].Tags {
		if tag == governanceSkipPrefix+"ask-for-usage" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the skip must be recorded: %+v", entries[0].Tags)
	}
}

// TestGovernanceSkipStageKeepsTheRequestServed is the end-to-end half of the
// degradation policy: a stage declared skip that cannot apply must not turn a
// servable request into a 500, and the ledger must say the stage was skipped.
//
// The multipart endpoint is the natural case: its body has no JSON fields, so
// a field rewrite can never apply there. Without the policy the operator has
// to choose between breaking every image request and removing the stage.
func TestGovernanceSkipStageKeepsTheRequestServed(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{
		Name: "annotate", Point: gateway.StageRequest, Kind: gateway.KindRewrite,
		Path: "stream_options.include_usage", Value: "true", OnError: gateway.OnErrorSkip,
	}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	const boundary = "X-BOUNDARY"
	body := "--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"model\"\r\n\r\nm\r\n" +
		"--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"a.wav\"\r\n" +
		"Content-Type: audio/wav\r\n\r\naudio-bytes\r\n" +
		"--" + boundary + "--\r\n"
	r := endpointReq("/v1/audio/transcriptions", body)
	r.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	w := endpointServe(t, s, r)
	if w.Code != http.StatusOK {
		t.Fatalf("a skip stage must not refuse: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the request must reach the upstream: %d", len(*seen))
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	found := false
	for _, tag := range entries[0].Tags {
		if tag == "rewrite_skipped:annotate" {
			found = true
		}
		if tag == "annotate" {
			t.Fatalf("a skipped stage must not be recorded as applied: %+v", entries[0].Tags)
		}
	}
	if !found {
		t.Fatalf("the skip must be recorded: %+v", entries[0].Tags)
	}
}

// TestGovernanceRewriteSequenceAtImageIngress observes both the forwarded body
// and the resulting attempt. A skipped rewrite must not reset earlier edits,
// and a refused rewrite must stop the request before dispatch.
func TestGovernanceRewriteSequenceAtImageIngress(t *testing.T) {
	const body = "{\"model\":\"m\",\"prompt\":\"synthetic image\",\"n\":1}"
	for _, policy := range []string{gateway.OnErrorSkip, gateway.OnErrorRefuse} {
		t.Run(policy, func(t *testing.T) {
			up, seen := upstreamRecorder(t)
			stages := []gateway.StageConfig{
				{Name: "keep-size", Point: gateway.StageRequest, Kind: gateway.KindRewrite, Path: "size", Value: "\"512x512\""},
				{Name: "z-first", Point: gateway.StageRequest, Kind: gateway.KindRewrite, Path: "n", Value: "2"},
				{Name: "conflict", Point: gateway.StageRequest, Kind: gateway.KindRewrite, Path: "model.detail", Value: "true", OnError: policy},
				{Name: "a-last", Point: gateway.StageRequest, Kind: gateway.KindRewrite, Path: "n", Value: "3"},
			}
			s := newTestServer(t, governConfig(up.URL, true, stages))
			w := endpointServe(t, s, endpointReq("/v1/images/generations", body))
			entries := reconcile(t, s)
			if policy == gateway.OnErrorRefuse {
				if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "rewrite path parent is not a JSON object") {
					t.Fatalf("type conflict must be refused: HTTP=%d body=%q", w.Code, w.Body.String())
				}
				if len(*seen) != 0 || len(entries) != 0 {
					t.Fatalf("refused image request reached dispatch: upstream calls=%d entries=%d", len(*seen), len(entries))
				}
				return
			}
			if w.Code != http.StatusOK || len(*seen) != 1 || len(entries) != 1 {
				t.Fatalf("skip must serve one request: HTTP=%d calls=%d entries=%d", w.Code, len(*seen), len(entries))
			}
			var forwarded struct {
				Model string `json:"model"`
				N     int    `json:"n"`
				Size  string `json:"size"`
			}
			if err := json.Unmarshal([]byte((*seen)[0]), &forwarded); err != nil {
				t.Fatalf("decode forwarded request: %v", err)
			}
			if forwarded.Model != "m" || forwarded.N != 3 || forwarded.Size != "512x512" {
				t.Fatalf("upstream must see the last rewrite and keep the earlier size: %+v", forwarded)
			}
			// Only rewrite outcomes are part of this contract; route and
			// guardrails tags may coexist in the same entry.
			var rewrites []string
			for _, tag := range entries[0].Tags {
				if strings.HasPrefix(tag, governanceAppliedPrefix) || strings.HasPrefix(tag, governanceSkipPrefix) {
					rewrites = append(rewrites, tag)
				}
			}
			want := []string{"rewrite_applied:keep-size", "rewrite_applied:z-first", "rewrite_applied:a-last", "rewrite_skipped:conflict"}
			if !slices.Equal(rewrites, want) {
				t.Fatalf("rewrite tags = %v, want %v (all tags: %v)", rewrites, want, entries[0].Tags)
			}
		})
	}
}
