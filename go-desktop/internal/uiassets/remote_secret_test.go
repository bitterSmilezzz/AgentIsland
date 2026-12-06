package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/remote"
)

func TestRemoteSecretSetRequiresANonBlankValue(t *testing.T) {
	api := fixtureAPI(t, 0)
	// The isolated settings default to ntfy, which rejects writes before the
	// credential backend. Even a regression can only reach that refusal.
	if api.remoteChannel() != remote.Ntfy {
		t.Fatal("credential-free fixture must use ntfy")
	}
	handler := Handler(api)
	for _, tc := range []struct {
		name, args, reason string
	}{
		{"omitted args", "", "参数无效"},
		{"null args", `null`, "参数无效"},
		{"omitted value", `{}`, "参数无效"},
		{"null value", `{"value":null}`, "参数无效"},
		{"non-string value", `{"value":true}`, "参数无效"},
		{"empty value", `{"value":""}`, "凭据不能为空，请使用单独的删除操作。"},
		{"blank value", `{"value":" \t\n"}`, "凭据不能为空，请使用单独的删除操作。"},
		{"non-empty input reaches channel policy", `{"value":"fixture"}`, "ntfy 不需要单独保存密钥"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := `{"cmd":"remote_secret_set"`
			if tc.args != "" {
				input += `,"args":` + tc.args
			}
			request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(input+"}"))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			var result remote.SecretResult
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
				result.Kind != "refused" || result.Reason != tc.reason {
				t.Fatalf("expected refusal %q, got %d %s", tc.reason, response.Code, response.Body.String())
			}
		})
	}
}
