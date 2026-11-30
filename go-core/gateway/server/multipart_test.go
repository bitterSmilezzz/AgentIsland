package server

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// multipartReq builds a real multipart form. The mail address is assembled
// from parts so the source itself holds no address-shaped literal; the .invalid
// TLD (RFC 2606) guarantees the value is not a real address either way.
func multipartReq(t *testing.T, path string, fields map[string]string, fileField, fileName string, file []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := w.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if fileField != "" {
		part, err := w.CreateFormFile(fileField, fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(file); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body.Bytes()))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

func multipartFieldValues(t *testing.T, body []byte, contentType string) map[string]string {
	t.Helper()
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		t.Fatalf("upstream content type %q", contentType)
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	out := map[string]string{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(part)
		part.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[part.FormName()+"/"+part.FileName()] = string(raw)
	}
	return out
}

// TestEndpointMultipartForwardsFileAndRedactsText pins the whole multipart
// promise in one call: the file and its filename reach the upstream byte for
// byte, while the address in the prompt does not. Forwarding the raw body and
// merely redacting JSON would fail the second half; rewriting the file part
// would fail the first.
func TestEndpointMultipartForwardsFileAndRedactsText(t *testing.T) {
	const mail = "redact-probe" + "@" + "probe" + ".invalid"
	file := []byte{0x49, 0x44, 0x33, 0x04, 0x00, 0xff, 0xfb, 0x90}
	var seen map[string]string
	var seenPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		seen = multipartFieldValues(t, raw, r.Header.Get("Content-Type"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"text":"[[EMAIL_1]]"}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, multipartReq(t, "/v1/audio/transcriptions", map[string]string{
		"model": "m", "prompt": "send to " + mail,
	}, "file", "clip.mp3", file))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if seenPath != "/audio/transcriptions" {
		t.Fatalf("upstream path: %q", seenPath)
	}
	if got := seen["file/clip.mp3"]; got != string(file) {
		t.Fatalf("file bytes changed: %q", got)
	}
	if strings.Contains(fmt.Sprint(seen), mail) {
		t.Fatal("the upstream saw the address in the clear")
	}
	if !strings.Contains(w.Body.String(), mail) {
		t.Fatalf("reply was not restored: %q", w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Status != ledger.StatusOK {
		t.Fatalf("ledger: %+v", entry)
	}
}

// TestEndpointImagesEditsServesMultipart pins that the whole family, not just
// one transcription path, is wired to the same ingress.
func TestEndpointImagesEditsServesMultipart(t *testing.T) {
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/images/edits" {
			t.Errorf("upstream path: %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"url":"https://cdn.invalid/a.png"}]}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, multipartReq(t, "/v1/images/edits", map[string]string{
		"model": "m", "prompt": "a cat",
	}, "image", "cat.png", []byte{0x89, 0x50, 0x4e, 0x47}))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if calls != 1 {
		t.Fatalf("upstream calls: %d", calls)
	}
}

// TestEndpointTranscriptionPlainTextReply pins the shape the earlier gateway
// mistook for malformed JSON: response_format=text answers the words, not an
// envelope. Sending that body through the JSON writer would produce a 502.
func TestEndpointTranscriptionPlainTextReply(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "hello from the transcript")
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, multipartReq(t, "/v1/audio/transcriptions", map[string]string{
		"model": "m", "response_format": "text",
	}, "file", "clip.mp3", []byte{0x49, 0x44, 0x33}))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if w.Body.String() != "hello from the transcript" {
		t.Fatalf("body: %q", w.Body.String())
	}
	entry := lastEntry(t, s)
	if len(entry.Usage) != 0 {
		t.Fatalf("token usage claimed for a plain-text reply: %+v", entry.Usage)
	}
}

// TestEndpointRejectsUnknownResponseFormat pins the refusal that must happen
// before the call: a value the gateway cannot classify would leave a billed
// upstream answer to be mangled or refused afterwards.
func TestEndpointRejectsUnknownResponseFormat(t *testing.T) {
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, multipartReq(t, "/v1/audio/translations", map[string]string{
		"model": "m", "response_format": "yaml",
	}, "file", "clip.mp3", []byte{0x49, 0x44, 0x33}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if calls != 0 {
		t.Fatalf("unknown format reached upstream %d times", calls)
	}
}

// TestEndpointTranslationsServesMultipart pins the third family on the same
// ingress, so a future refactor cannot leave it answering 501 by accident.
func TestEndpointTranslationsServesMultipart(t *testing.T) {
	var calls int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"text":"hello"}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, multipartReq(t, "/v1/audio/translations", map[string]string{"model": "m"},
		"file", "clip.mp3", []byte{0x49, 0x44, 0x33}))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if calls != 1 {
		t.Fatalf("upstream calls: %d", calls)
	}
}

// keep the imported http package honest in the helper signature.
var _ = http.MethodPost

// TestEndpointMultipartAliasKeepsBoundaryConsistent pins the failure mode that
// a rebuild introduces: substituting the resolved model rebuilds the body, and
// the rebuilt body carries its own boundary. Forwarding the rebuild under the
// old Content-Type makes the upstream unable to parse a single part — every
// field silently disappears while the request still looks successful.
func TestEndpointMultipartAliasKeepsBoundaryConsistent(t *testing.T) {
	var seenContentType string
	var seenParts map[string]string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		seenParts = multipartFieldValues(t, raw, seenContentType)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{\"text\":\"ok\"}")
	}))
	defer up.Close()
	cfg := testConfig(up.URL)
	// The client asks for a name the route resolves elsewhere.
	cfg.Tokens[0].AllowModels = []string{"alias", "m"}
	cfg.Routing.Aliases = []gateway.Alias{{Name: "alias", Model: "m"}}
	cfg.Routes = []config.Route{{Model: "m", Strategy: gateway.StrategyOrder, Members: []string{"up"}}}
	s := newTestServer(t, cfg)
	w := endpointServe(t, s, multipartReq(t, "/v1/audio/transcriptions", map[string]string{
		"model": "alias", "prompt": "hello",
	}, "file", "clip.mp3", []byte{0x49, 0x44, 0x33}))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	if seenParts["file/clip.mp3"] == "" {
		t.Fatalf("the upstream could not read any part under %q: %v", seenContentType, seenParts)
	}
	if seenParts["model/"] != "m" {
		t.Fatalf("resolved model did not reach the upstream: %v", seenParts)
	}
	if _, params, err := mime.ParseMediaType(seenContentType); err != nil || params["boundary"] == "" {
		t.Fatalf("content type lost its boundary: %q", seenContentType)
	}
}
