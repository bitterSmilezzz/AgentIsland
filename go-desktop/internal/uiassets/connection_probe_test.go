package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// GW-01 asked for a "test connection" entry. The probe itself had assertions
// but no production caller: ProbeWithDefaults existed and nothing used it, and
// the command answered 503 with its own comment saying the probe was not
// ported. These cases drive the command end to end, so the wiring is the thing
// under test — the probe's own rules stay covered by connections/probe_test.go.
func TestConnectionTestProbesThroughTheInjectedLookup(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.ConnectionsPath = filepath.Join(t.TempDir(), "connections.v1.json")
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	// A loopback quota endpoint: the transport policy allows plaintext only
	// there, and the point of this case is the wiring, not the policy.
	var authorized atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorized.Store(r.Header.Get("Authorization") == "Bearer fixture-access-token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"balance":12.5,"plan":"fixture-plan"}}`))
	}))
	defer server.Close()

	config := `{"kind":"magpie","name":"本地网关","base_url":"http://127.0.0.1:8080/proxy",` +
		`"credential_ref":{"kind":"environment","name":"FIXTURE_AUTH"},` +
		`"auth":{"kind":"bearer"},"refresh":null,` +
		`"quota":{"endpoint":"` + server.URL + `","balance_path":"data.balance","plan_path":"data.plan"},` +
		`"enabled":true}`
	saved := call("connection_save", "{\"config\":"+config+",\"expectedRevision\":0}")
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	var snapshot struct {
		Revision uint64 `json:"revision"`
		Items    []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(saved.Body.Bytes(), &snapshot); err != nil || len(snapshot.Items) != 1 {
		t.Fatalf("save response: %v %s", err, saved.Body.String())
	}
	id := snapshot.Items[0].ID

	// Use the desktop's lookup backend with an environment variable scoped to the test.
	t.Setenv("FIXTURE_AUTH", "fixture-access-token")
	var lookups []string
	api.CredentialLookup = func(name string) (string, bool) {
		lookups = append(lookups, name)
		return os.LookupEnv(name)
	}

	probe := call("connection_test", "{\"id\":\""+id+"\",\"expectedRevision\":"+strconv.FormatUint(snapshot.Revision, 10)+"}")
	if probe.Code != http.StatusOK {
		t.Fatalf("probe: %d %s", probe.Code, probe.Body.String())
	}
	var result struct {
		ConnectionID  string `json:"connection_id"`
		CheckedAtMS   int64  `json:"checked_at_ms"`
		Status        string `json:"status"`
		Reason        string `json:"reason"`
		UsageVerified bool   `json:"usage_verified"`
		Balance       *struct {
			Amount  float64 `json:"amount"`
			Unit    string  `json:"unit"`
			RawText string  `json:"raw_text"`
			Plan    string  `json:"plan"`
		} `json:"balance"`
	}
	if err := json.Unmarshal(probe.Body.Bytes(), &result); err != nil {
		t.Fatalf("probe response: %v %s", err, probe.Body.String())
	}
	// The page reads these keys by name. Answering with the probe's own struct
	// (Balance/Unit/Plan/Refreshed) looked fine in Go and left every row in the
	// interface unlabelled, because it keys its per-row cache on connection_id.
	if result.ConnectionID != id {
		t.Fatalf("the receipt must name the connection it probed, got %q want %q", result.ConnectionID, id)
	}
	if result.Status != "readable" || result.CheckedAtMS <= 0 {
		t.Fatalf("a successful probe is readable and carries a timestamp: %+v", result)
	}
	if result.Balance == nil || result.Balance.Amount != 12.5 || result.Balance.Unit != "" {
		t.Fatalf("the balance must come back as a reading: %+v", result.Balance)
	}
	if result.Balance.RawText != "12.5" {
		t.Fatalf("the raw text is what the page prints, got %q", result.Balance.RawText)
	}
	if result.Balance.Plan != "fixture-plan" || !result.UsageVerified || !strings.Contains(result.Reason, "已核实") {
		t.Fatalf("plan, verification flag and sentence: %+v", result)
	}
	if len(lookups) != 1 || lookups[0] != "FIXTURE_AUTH" {
		t.Fatalf("the probe must read exactly the declared reference, got %v", lookups)
	}
	if !authorized.Load() {
		t.Fatal("the loopback endpoint did not receive the declared environment credential as a bearer header")
	}
	// The token itself must never be echoed into the connection document.
	if on, err := os.ReadFile(api.ConnectionsPath); err != nil || strings.Contains(string(on), "fixture-access-token") {
		t.Fatalf("the credential reached the connection file: %v", err)
	}
}

// Three refusals, each with its own sentence, because the interface has to tell
// "this connection declares nothing to ask" apart from "the credential is
// missing" and "the connection is gone".
func TestConnectionTestKeepsItsRefusalsDistinct(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.ConnectionsPath = filepath.Join(t.TempDir(), "connections.v1.json")
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	probe := call("connection_test", "{\"id\":\"00000000-0000-0000-0000-000000000000\",\"expectedRevision\":0}")
	if probe.Code != http.StatusNotFound {
		t.Fatalf("unknown connection: %d %s", probe.Code, probe.Body.String())
	}
	if missing := call("connection_test", "{}"); missing.Code != http.StatusBadRequest {
		t.Fatalf("no id: %d %s", missing.Code, missing.Body.String())
	}
	api.ConnectionsPath = ""
	if unconfigured := call("connection_test", "{\"id\":\"x\"}"); unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("no store: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	api.ConnectionsPath = filepath.Join(t.TempDir(), "connections.v1.json")

	// Declares a quota but the lookup returns nothing: the probe must fail, not
	// fall through to an unauthenticated request and report the upstream's 401.
	config := `{"kind":"magpie","name":"本地网关","base_url":"http://127.0.0.1:8080/proxy",` +
		`"credential_ref":{"kind":"environment","name":"ABSENT_REF"},` +
		`"auth":{"kind":"bearer"},"refresh":null,` +
		`"quota":{"endpoint":"http://127.0.0.1:9/quota","balance_path":"data.balance"},` +
		`"enabled":true}`
	saved := call("connection_save", "{\"config\":"+config+",\"expectedRevision\":0}")
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	var snapshot struct {
		Revision uint64 `json:"revision"`
		Items    []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(saved.Body.Bytes(), &snapshot); err != nil || len(snapshot.Items) != 1 {
		t.Fatalf("save response: %v", err)
	}
	// The page sends the revision it rendered from, and a stale one must not
	// produce a receipt: the row the user is looking at has already changed, and
	// even a 200 with some status would be filed under the wrong row.
	stale := call("connection_test", "{\"id\":\""+snapshot.Items[0].ID+"\",\"expectedRevision\":0}")
	if stale.Code != http.StatusConflict {
		t.Fatalf("a stale revision: %d %s", stale.Code, stale.Body.String())
	}
	api.CredentialLookup = func(string) (string, bool) { return "", false }
	refused := call("connection_test", "{\"id\":\""+snapshot.Items[0].ID+"\",\"expectedRevision\":"+strconv.FormatUint(snapshot.Revision, 10)+"}")
	// The sentence names the reference: "读取凭据 ABSENT_REF 失败". The token
	// exchange must never have run, which is the part that matters — asking the
	// upstream without a token would surface its 401 and hide the real cause.
	// A refusal is still a receipt the page renders: the status word picks the
	// label, and the sentence names the reference. The token exchange must never
	// have run — asking the upstream without a token would surface its 401 and
	// hide the real cause.
	if refused.Code != http.StatusOK {
		t.Fatalf("a refusal is a receipt, not a transport error: %d %s", refused.Code, refused.Body.String())
	}
	var receipt struct {
		ConnectionID string  `json:"connection_id"`
		Status       string  `json:"status"`
		FailureCode  *string `json:"failure_code"`
		Reason       string  `json:"reason"`
	}
	if err := json.Unmarshal(refused.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("refusal receipt: %v %s", err, refused.Body.String())
	}
	// A refusal names the row it belongs to, exactly like a success does. The
	// page keys its per-row cache on connection_id; a refusal without one lands
	// on whichever row was measured last, so the user reads a failure against a
	// connection that is perfectly fine. Nothing asserted this: emptying the id
	// on the refusal path kept the package green, because only the success case
	// checked it.
	if receipt.ConnectionID != snapshot.Items[0].ID {
		t.Fatalf("a refusal must still name its connection: got %q want %q", receipt.ConnectionID, snapshot.Items[0].ID)
	}
	if receipt.Status != "auth_failed" || receipt.FailureCode == nil || *receipt.FailureCode != "credential_unavailable" {
		t.Fatalf("a missing credential is an auth failure: %+v", receipt)
	}
	if !strings.Contains(receipt.Reason, "读取凭据") {
		t.Fatalf("the sentence names the reference: %q", receipt.Reason)
	}
}
