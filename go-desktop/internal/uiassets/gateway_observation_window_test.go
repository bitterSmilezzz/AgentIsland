package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// The command reads one key spelling and the page sends the other, so the
// window the user asked for never reached the reader: the view always fell
// back to the single aggregate. Both spellings are asserted here because the
// failure was silent — the command answered, just with the wrong shape.
func TestGatewayObservationAcceptsBothWindowSpellings(t *testing.T) {
	dir := t.TempDir()
	journal, err := ledger.New(dir + "/ledger")
	if err != nil {
		t.Fatal(err)
	}
	// Four requests spread a minute apart: one aggregate cannot show that they
	// fall into different buckets, so a windowed read must produce four.
	for i := 0; i < 4; i++ {
		id := "r" + string(rune('a'+i))
		at := int64(1000 + i*60_000)
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: at, Model: "m", Upstream: "up", Token: "local"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: int64(10 + i)}); err != nil {
			t.Fatal(err)
		}
	}

	// The command reads the state directory from settings, so the fixture writes
	// the same file the settings store reads rather than injecting the path.
	api := fixtureAPI(t, 0)
	api.SettingsDir = t.TempDir()
	settingsJSON := `{"gateway_state_dir":` + strconv.Quote(dir) + `}`
	if err := os.WriteFile(filepath.Join(api.SettingsDir, "settings.json"), []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	call := func(args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"get_gateway_observation\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	type view struct {
		Windows []struct {
			Requests int `json:"Requests"`
		} `json:"Windows"`
	}
	decode := func(response *httptest.ResponseRecorder) view {
		var got view
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatalf("observation response: %v %s", err, response.Body.String())
		}
		return got
	}

	for _, spelling := range []string{"window_ms", "windowMs"} {
		t.Run(spelling, func(t *testing.T) {
			got := decode(call("{\"" + spelling + "\":60000}"))
			if len(got.Windows) == 0 {
				t.Fatalf("%s was discarded: the windowed read produced no buckets (%+v)", spelling, got)
			}
		})
	}
	// The control: no window means the single aggregate, exactly as before.
	if got := decode(call("{}")); len(got.Windows) != 0 {
		t.Fatalf("a plain read must stay a single aggregate, got %+v", got.Windows)
	}
}
