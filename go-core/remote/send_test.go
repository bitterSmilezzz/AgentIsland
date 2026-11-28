package remote

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

func testChannel(server *httptest.Server) settings.ChannelConfig {
	return settings.ChannelConfig{URLTemplate: server.URL + "/send", BodyTemplate: "title={title}&desp={body}"}
}

func TestSendTestReportsAcceptedAndPermanentFailures(t *testing.T) {
	notifier := NewNotifier()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	if got := notifier.SendTest(testPolicy(), CustomHTTP, testChannel(server), time.Now()); got != "平台已受理" {
		t.Fatalf("accepted: %q", got)
	}
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer reject.Close()
	if got := notifier.SendTest(testPolicy(), CustomHTTP, testChannel(reject), time.Now()); got != "失败：服务端返回 404（对端明确拒绝，重试无用）" {
		t.Fatalf("permanent: %q", got)
	}
	var redirected atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Store(true) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusFound)
	}))
	defer redirect.Close()
	if got := notifier.SendTest(testPolicy(), CustomHTTP, testChannel(redirect), time.Now()); redirected.Load() || !strings.Contains(got, "重定向") {
		t.Fatalf("redirect accepted: %q", got)
	}
}

func TestBusinessResponseChecks(t *testing.T) {
	cases := []struct {
		channel render.Channel
		body    string
		want    bool
	}{
		{render.ChannelFeishuBot, "{\"code\":0}", true},
		{render.ChannelFeishuBot, "{\"code\":401}", false},
		{render.ChannelWechatPush, "{\"code\":200}", true},
		{render.ChannelWechatPush, "{\"code\":401}", false},
		{render.ChannelQqOneBot, "{\"retcode\":0,\"status\":\"ok\"}", true},
		{render.ChannelQqOneBot, "{\"retcode\":0,\"status\":\"failed\"}", false},
		{render.ChannelFeishuBot, "{\"code\":\"0\"}", false},
		{render.ChannelFeishuBot, "{\"code\":0.5}", false},
		{render.ChannelFeishuBot, "{\"code\":0} {}", false},
		{render.ChannelQqOneBot, "{\"retcode\":true,\"status\":\"ok\"}", false},
	}
	for _, c := range cases {
		result := checkBusiness(c.channel, []byte(c.body))
		if result.accepted != c.want {
			t.Fatalf("%v %s => %+v", c.channel, c.body, result)
		}
		if !c.want && result.text == "" {
			t.Fatalf("%v failure has no reason", c.channel)
		}
	}
}

func TestTransportErrorsOmitCredentialURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close()
	marker := "synthetic-path-marker"
	result := performHTTP(render.Request{Method: "POST", URL: server.URL + "/" + marker})
	if result.accepted || result.text == "" || strings.Contains(result.text, marker) || strings.Contains(result.text, server.URL) {
		t.Fatalf("transport returned an unsafe diagnostic: %+v", result)
	}
}
