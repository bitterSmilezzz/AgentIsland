package provider

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type modelCase struct {
	Name   string          `json:"name"`
	Models json.RawMessage `json:"models"`
}

func modelPayload(ids ...string) string {
	items := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		items = append(items, map[string]any{"object": "model", "id": id, "owned_by": "ignored"})
	}
	encoded, err := json.Marshal(map[string]any{"object": "list", "data": items})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestModelListMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/models.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var document []modelCase
	if err := json.Unmarshal(want, &document); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	credentialShaped := "sk-" + "abcdefghijklmnop"
	inputs := map[string]struct {
		payload string
		now     int64
		secret  string
	}{
		"sorted_unique":        {modelPayload("z", "a", "a"), 123, ""},
		"with_secret":          {modelPayload("alpha", "beta"), 456, "fixture-secret"},
		"errors_payload":       {`{"object":"list","error":{"message":"no"}}`, 789, ""},
		"credential_shaped_id": {modelPayload(credentialShaped), 789, ""},
		"wrong_object":         {`{"object":"item","data":[]}`, 789, ""},
	}
	got := []modelCase{}
	for _, item := range document {
		input := inputs[item.Name]
		result, err := ParseModelList([]byte(input.payload), input.now, input.secret)
		var payload json.RawMessage
		if err != nil {
			payload, _ = json.Marshal(map[string]string{"Err": err.Error()})
		} else {
			value, _ := json.Marshal(result)
			payload, _ = json.Marshal(map[string]json.RawMessage{"Ok": value})
		}
		got = append(got, modelCase{Name: item.Name, Models: payload})
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(got); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("models differ\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestModelTargetRequiresHTTPSOrLoopback(t *testing.T) {
	base := func(address string) CodexProfile {
		return CodexProfile{
			ID: "p", Name: "P", Model: "m", ProviderID: "p", ProviderName: "P",
			BaseURL: address, EnvKey: "KEY", WireAPI: "responses",
		}
	}
	if _, err := ModelTarget(base("http://example.invalid/v1")); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plaintext remote accepted: %v", err)
	}
	if _, err := ModelTarget(base("http://127.0.0.1:8080/v1")); err != nil {
		t.Fatalf("loopback refused: %v", err)
	}
	target, err := ModelTarget(base("https://example.invalid/proxy/v1"))
	if err != nil || target != "https://example.invalid/proxy/v1/models" {
		t.Fatalf("target: %q %v", target, err)
	}
}

func TestHTTPReadModelsDoesNotInheritAProxy(t *testing.T) {
	// A proxy in the environment would receive the request and its bearer header.
	// The production path must build its own transport instead of inheriting the
	// default one, so the declared address is the only place the credential goes.
	//
	// Division of labour: Go's proxy logic skips loopback hosts, so the end-to-end
	// half below cannot observe the inheritance by itself. What it does buy is that
	// the path still works end to end with those variables set. The transport
	// assertion above is the half that pins the decision: dropping the explicit
	// transport, or only dropping DisableCompression, turns this case red.
	client := defaultModelReadClient()
	carrier, ok := client.Transport.(*http.Transport)
	if !ok || carrier == nil || carrier.Proxy != nil || !carrier.DisableCompression {
		t.Fatal("the read must not inherit an environment proxy or accept compressed responses")
	}
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")
	t.Setenv("NO_PROXY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"model","id":"m","owned_by":"fixture"}]}`))
	}))
	defer server.Close()
	profile := CodexProfile{
		ID: "p", Name: "P", Model: "m", ProviderID: "p", ProviderName: "P",
		BaseURL: server.URL + "/v1", EnvKey: "PROBE_KEY", WireAPI: "responses",
	}
	t.Setenv("PROBE_KEY", "fixture-secret")
	if _, err := HTTPReadModels(profile, 1); err != nil {
		t.Fatalf("a local read must not go through an environment proxy: %v", err)
	}
}

func TestReadModelsClassifiesCredentialAndTransportFailures(t *testing.T) {
	profile := CodexProfile{
		ID: "p", Name: "P", Model: "m", ProviderID: "p", ProviderName: "P",
		BaseURL: "https://example.invalid/v1", EnvKey: "MISSING_KEY", WireAPI: "responses",
	}
	if _, err := ReadModels(profile, 1, func(string) (string, bool) { return "", false }, nil); err == nil ||
		!strings.Contains(err.Error(), "凭据环境变量") {
		t.Fatalf("missing credential: %v", err)
	}
	if _, err := ReadModels(profile, 1,
		func(string) (string, bool) { return "secret", true },
		func(string, string) ([]byte, error) { return nil, readError("timeout", "服务读取超时") }); err == nil ||
		!strings.Contains(err.Error(), "超时") {
		t.Fatalf("timeout: %v", err)
	}
}
