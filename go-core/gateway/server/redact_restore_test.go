package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/redact"
)

const restorePhone = "139" + "0013" + "9000"

// echoUpstream answers with whatever the request said, so the reply contains the
// placeholders that actually left the machine.
func echoUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := ReadAll(r.Body)
		answer, _ := json.Marshal(map[string]any{
			"id":      "x",
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": string(body)}}},
		})
		w.Header().Set("Content-Type", "application/json")
		w.Write(answer)
	}))
	t.Cleanup(up.Close)
	return up
}

// TestReplyRestoresTheValuesItRedacted is the end to end property: what leaves
// is redacted, what arrives back is the original.
func TestReplyRestoresTheValuesItRedacted(t *testing.T) {
	up := echoUpstream(t)
	s := newTestServer(t, testConfig(up.URL))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req(`{"model":"m","messages":[{"role":"user","content":"联系 `+restorePhone+`"}]}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), restorePhone) {
		t.Fatalf("the client must receive the original value, got: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "[[PHONE_") {
		t.Fatalf("a placeholder reached the client: %s", w.Body.String())
	}
}

// TestRestoreDoesNotTouchFraming pins that only the data payload is rewritten:
// a restore that also rewrites event: or the blank line would change the shape
// of the stream rather than its content.
func TestRestoreDoesNotTouchFraming(t *testing.T) {
	r := &restorer{redactor: redactWithMapping(t, map[string]string{"[[PHONE_1]]": restorePhone})}
	frame := []byte("event: delta\ndata: {\"text\":\"[[PHONE_1]]\"}\n\n")
	got := string(restoreBytes(frame, r))
	if !strings.Contains(got, restorePhone) {
		t.Fatalf("the payload was not restored: %q", got)
	}
	if !strings.HasPrefix(got, "event: delta\ndata: ") || !strings.HasSuffix(got, "\n\n") {
		t.Fatalf("framing changed: %q", got)
	}
}

// TestRestoreLeavesNonJSONPayloadsAlone keeps a blind string replacement out of
// the protocol: a data line that is not JSON is copied unchanged.
func TestRestoreLeavesNonJSONPayloadsAlone(t *testing.T) {
	r := &restorer{redactor: redactWithMapping(t, map[string]string{"[[PHONE_1]]": restorePhone})}
	frame := []byte("data: [[PHONE_1]] not json\n\n")
	if got := string(restoreBytes(frame, r)); got != string(frame) {
		t.Fatalf("non-JSON payload was rewritten: %q", got)
	}
}

// TestRestoreSkipsUnredactedRequests pins the honest boundary: when the body
// was never redacted, a reply that legitimately contains [[KIND_N]] must not be
// rewritten.
func TestRestoreSkipsUnredactedRequests(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"text":"[[PHONE_1]]"}`)
	}))
	t.Cleanup(up.Close)
	s := newTestServer(t, testConfig(up.URL))
	r := req(`{"model":"m","messages":[]}`)
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "[[PHONE_1]]") {
		t.Fatalf("an unredacted reply was rewritten: %s", w.Body.String())
	}
}

// TestRestoreSurvivesAProcessRestart is the cross-request half: the mapping is
// read from the sealed file, not from the redactor that wrote it.
func TestRestoreSurvivesAProcessRestart(t *testing.T) {
	dir := t.TempDir()
	up := echoUpstream(t)
	cfg := testConfig(up.URL)
	cfg.Redaction.MappingRef = ""
	first := newTestServer(t, cfg)
	if err := first.UseRedactionStore(dir, []byte("test-key")); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	first.Handler().ServeHTTP(w, req(`{"model":"m","messages":[{"role":"user","content":"联系 `+restorePhone+`"}]}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), restorePhone) {
		t.Fatalf("same-process restore: %d %q", w.Code, w.Body.String())
	}

	// A second process: a fresh server, same directory, no memory of the first.
	second := newTestServer(t, cfg)
	if err := second.UseRedactionStore(dir, []byte("test-key")); err != nil {
		t.Fatal(err)
	}
	mapping, err := second.redactions.Snapshot()
	if err != nil || len(mapping) == 0 {
		t.Fatalf("the mapping was not persisted: %+v, %v", mapping, err)
	}
	redacted, result, err := RedactJSON([]byte(`{"model":"m","messages":[{"role":"user","content":"联系 `+restorePhone+`"}]}`), second.redact)
	if err != nil {
		t.Fatal(err)
	}
	// The placeholder numbering restarts at 1 for the new process, and the
	// stored table names the same token, so the restore still resolves.
	if tokens := placeholdersOf(result.Spans); len(tokens) == 0 {
		t.Fatalf("nothing was redacted: %s", redacted)
	}
	restore := second.restorer(true)
	if restored := string(restoreJSON(redacted, restore)); !strings.Contains(restored, restorePhone) {
		t.Fatalf("a new process could not restore: %s", restored)
	}
}

// TestSealedMappingIsRequiredForPersistence pins the failure-closed rule: a
// directory without a key is refused rather than written in clear.
func TestSealedMappingIsRequiredForPersistence(t *testing.T) {
	s := newTestServer(t, testConfig("https://example.com"))
	if err := s.UseRedactionStore(t.TempDir(), nil); err == nil {
		t.Fatal("a store without a key must be refused")
	}
}

func redactWithMapping(t *testing.T, mapping map[string]string) *redact.Redactor {
	t.Helper()
	redactor := redact.New(redact.Config{})
	redactor.LoadMapping(mapping)
	return redactor
}

var _ = config.Default
var _ = gateway.ProtocolChat

// TestCacheHitRestoresTheRedactedAnswer pins the third restore point: a stored
// answer holds the redacted bytes, so a hit that skipped the restore would hand
// this client placeholders for a value it never sent.
func TestCacheHitRestoresTheRedactedAnswer(t *testing.T) {
	dir := t.TempDir()
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		body := ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"echo":%s}`, string(body))
	}))
	t.Cleanup(up.Close)

	cfg := testConfig(up.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)
	if err := s.UseRedactionStore(dir, []byte("test-key")); err != nil {
		t.Fatal(err)
	}
	request := `{"model":"m","messages":[{"role":"user","content":"联系 ` + restorePhone + `"}]}`
	first := httptest.NewRecorder()
	s.Handler().ServeHTTP(first, req(request))
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), restorePhone) {
		t.Fatalf("first answer: %d %q", first.Code, first.Body.String())
	}
	second := httptest.NewRecorder()
	s.Handler().ServeHTTP(second, req(request))
	if second.Code != http.StatusOK {
		t.Fatalf("second answer: %d", second.Code)
	}
	if second.Header().Get("X-AgentIsland-Cache") != "hit" {
		t.Fatalf("the second request must come from cache: %v", second.Header())
	}
	if !strings.Contains(second.Body.String(), restorePhone) {
		t.Fatalf("a cache hit served a placeholder: %s", second.Body.String())
	}
	if strings.Contains(second.Body.String(), "[[PHONE_") {
		t.Fatalf("a placeholder reached the client through the cache: %s", second.Body.String())
	}
	if hits != 1 {
		t.Fatalf("the upstream must be called once, got %d", hits)
	}
}

// TestNestedJSONStringIsRestored pins the case a reader actually hits: a reply
// field that quotes the request as a JSON string. Restoring only the outer
// document would leave the placeholder inside it, and a blind replace would
// break the escaping that keeps the outer document valid.
func TestNestedJSONStringIsRestored(t *testing.T) {
	prepared := &restorer{redactor: redactWithMapping(t, map[string]string{"[[PHONE_1]]": restorePhone})}
	outer := "{\"content\":\"{\\\"messages\\\":[{\\\"content\\\":\\\"联系 [[PHONE_1]]\\\"}]}\"}"
	got := string(restoreJSON([]byte(outer), prepared))
	var decoded map[string]any
	if err := json.Unmarshal([]byte(got), &decoded); err != nil {
		t.Fatalf("the restored answer is not valid JSON: %v (%s)", err, got)
	}
	content, _ := decoded["content"].(string)
	if !strings.Contains(content, restorePhone) {
		t.Fatalf("the nested value was not restored: %s", got)
	}
	if strings.Contains(content, "[[PHONE_") {
		t.Fatalf("a placeholder survived inside the quoted document: %s", got)
	}
	// The quoted document must still parse: a blind replace would have emitted
	// the raw value and left the escaping inconsistent.
	var inner map[string]any
	if err := json.Unmarshal([]byte(content), &inner); err != nil {
		t.Fatalf("the quoted document broke: %v (%s)", err, content)
	}
}

// TestCacheStoresTheRedactedAnswer pins which bytes the cache keeps.
//
// A hit is replayed to whoever asks next, and that caller may never have sent
// the values this request restored. The stored bytes are therefore the redacted
// form, and a hit is restored from the reader's own mapping rather than from
// whatever the writer happened to hold.
func TestCacheStoresTheRedactedAnswer(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(ReadAll(r.Body))
	}))
	t.Cleanup(up.Close)
	cfg := testConfig(up.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)
	request := `{"model":"m","messages":[{"role":"user","content":"联系 ` + restorePhone + `"}]}`
	recorder := httptest.NewRecorder()
	s.Handler().ServeHTTP(recorder, req(request))
	if recorder.Code != http.StatusOK {
		t.Fatalf("first answer: %d %q", recorder.Code, recorder.Body.String())
	}
	// What the cache holds, read directly: the redacted form, never the value.
	redacted, _, err := RedactJSON([]byte(request), s.redact)
	if err != nil {
		t.Fatal(err)
	}
	key := gateway.NewCacheKey("up", "m", string(gateway.ProtocolChat), redacted)
	entry := s.cache.Lookup(key, s.cacheRevision())
	if !entry.Hit {
		t.Fatal("the answer was not stored")
	}
	if strings.Contains(string(entry.Answer), restorePhone) {
		t.Fatalf("the cache holds the original value: %s", entry.Answer)
	}
	if !strings.Contains(string(entry.Answer), "[[PHONE_") {
		t.Fatalf("the cached answer is not the redacted form: %s", entry.Answer)
	}
}
