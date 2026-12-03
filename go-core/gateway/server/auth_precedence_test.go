package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestAuthHeaderPrecedence pins what happens when both auth headers are present
// and the Authorization one is malformed.
//
// auth() reads "Authorization: Bearer ..." first and falls back to
// x-goog-api-key only when that header is absent *or not a Bearer form*. The
// fallback is deliberate for Gemini clients, which send only x-goog-api-key —
// but it also means a caller that sends "Authorization: Basic ..." alongside a
// valid key is authenticated by the key. That is either a documented
// convenience or a way to smuggle a credential past a proxy that rewrites
// Authorization; a test has to say which, so a change in behaviour is visible.
func TestAuthHeaderPrecedence(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	s := newTestServer(t, protocolTestConfig(up.URL, gateway.ProtocolChat))

	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"only bearer", map[string]string{"Authorization": "Bearer " + testToken}, http.StatusOK},
		{"bearer wrong", map[string]string{"Authorization": "Bearer nope"}, http.StatusUnauthorized},
		{"only goog key", map[string]string{"x-goog-api-key": testToken}, http.StatusOK},
		{"basic plus valid key", map[string]string{"Authorization": "Basic Zm9v", "x-goog-api-key": testToken}, http.StatusOK},
		{"bearer wrong plus valid key", map[string]string{"Authorization": "Bearer nope", "x-goog-api-key": testToken}, http.StatusUnauthorized},
		{"lowercase bearer", map[string]string{"Authorization": "bearer " + testToken}, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/v1beta/models/m:generateContent", strings.NewReader(geminiBody))
			r.Header.Set("Content-Type", "application/json")
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			w := serveNoRedact(s, r)
			if w.Code != tc.want {
				t.Fatalf("%s: got %d want %d (%q)", tc.name, w.Code, tc.want, w.Body.String())
			}
		})
	}
}
