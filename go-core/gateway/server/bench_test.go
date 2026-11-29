package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/redact"
)

// These are the B1 initial budgets (see unified-master-plan §6). Run with
// go test -bench=. -benchmem ./gateway/server; results become the locked
// budgets after B1. They are not part of the ci profile.

func BenchmarkGatewayOverhead(b *testing.B) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[]}`)
	}))
	defer up.Close()
	s := newBenchServer(b, up.URL)
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+testToken)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
	}
}

// Budget basis: 1 MiB of text containing exactly 100 entities (§6).
func BenchmarkRedact1MiB_100Entities(b *testing.B) {
	r := redact.New(redact.Config{})
	phone := "138" + "0013" + "8000"
	unit := "普通正文占位内容，用于填充体积。" + phone
	count := (1 << 20) / len(unit)
	var sb strings.Builder
	for i := 0; i < count; i++ {
		if i%100 == 0 && i/100 < 100 {
			sb.WriteString(unit)
		} else {
			sb.WriteString("普通正文占位内容，用于填充体积。")
		}
	}
	text := sb.String()
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(r.Redact(text).Text) == 0 {
			b.Fatal("empty")
		}
	}
}

// Stress basis: ~30k entities in 1 MiB. Not a budget, only a regression guard.
func BenchmarkRedact1MiB_Stress(b *testing.B) {
	r := redact.New(redact.Config{})
	phone := "138" + "0013" + "8000"
	unit := "联系" + phone + "，请处理 "
	text := strings.Repeat(unit, (1<<20)/len(unit)+1)
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(r.Redact(text).Text) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkRestore5000(b *testing.B) {
	r := redact.New(redact.Config{})
	var reply strings.Builder
	for i := 0; i < 5000; i++ {
		res := r.Redact(fmt.Sprintf("联系1380013%04d", i))
		reply.WriteString(res.Text)
	}
	text := reply.String()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if r.Restore(text) == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkJSONRedactBody(b *testing.B) {
	r := redact.New(redact.Config{})
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := RedactJSON(raw, r); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFirstByteSSE(b *testing.B) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	s := newBenchServer(b, up.URL)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"m","stream":true,"messages":[]}`))
		r.Header.Set("Authorization", "Bearer "+testToken)
		s.Handler().ServeHTTP(httptest.NewRecorder(), r)
	}
}

func newBenchServer(b *testing.B, upstream string) *Server {
	b.Helper()
	cfg := testConfig(upstream)
	l, err := ledger.New(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	s, err := New(cfg, l, func(string) (string, error) { return "secret", nil })
	if err != nil {
		b.Fatal(err)
	}
	return s
}
