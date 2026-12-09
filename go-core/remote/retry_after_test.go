package remote

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/render"
)

// NOT-05 矩阵里挂着「Retry-After」一格，此前零断言：send.go 在 429/503 时会把
// 响应头里的秒数拼进理由文案，但既有的通知用例全都用 outcome 替身绕过真实 HTTP 分类。
// 这一格的语义要钉三件事：
//
//   - 合法的秒数要出现在理由里，用户才知道多久之后能重试；
//   - 非法值（非数字、负数、空串）不加任何数字——编一个数字比不说更糟；
//   - 429/503 一律是 throttled，不能因为带了 Retry-After 就被当成永久失败。
func TestRetryAfterReachesTheReasonOnlyWhenItIsUsable(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		header string
		want   string
		wantNo string
	}{
		{"seconds", http.StatusTooManyRequests, "30", "约 30 秒后可重试", ""},
		{"zero seconds", http.StatusServiceUnavailable, "0", "约 0 秒后可重试", ""},
		{"absent", http.StatusTooManyRequests, "", "", "秒后可重试"},
		{"not a number", http.StatusTooManyRequests, "soon", "", "秒后可重试"},
		{"negative", http.StatusServiceUnavailable, "-5", "", "秒后可重试"},
		{"float", http.StatusTooManyRequests, "1.5", "", "秒后可重试"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.header != "" {
					w.Header().Set("Retry-After", test.header)
				}
				w.WriteHeader(test.status)
			}))
			defer server.Close()
			result := performHTTP(render.Request{
				Method: http.MethodPost, URL: server.URL, Body: "{}",
			})
			if !result.throttled {
				t.Fatalf("a %d must stay throttled, got %+v", test.status, result)
			}
			if test.want != "" && !strings.Contains(result.text, test.want) {
				t.Fatalf("the reason must carry the wait: %q", result.text)
			}
			if test.wantNo != "" && strings.Contains(result.text, test.wantNo) {
				t.Fatalf("an unusable Retry-After must not invent a number: %q", result.text)
			}
		})
	}
}

// 其他状态码不进这一格：400 是永久的、408/425 是可重试的，带上 Retry-After 也不改变分类。
func TestRetryAfterDoesNotChangeOtherStatusClasses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	result := performHTTP(render.Request{Method: http.MethodPost, URL: server.URL, Body: "{}"})
	if result.throttled || !result.permanent {
		t.Fatalf("a 400 must stay a permanent failure even with Retry-After: %+v", result)
	}
	if strings.Contains(result.text, "秒后可重试") {
		t.Fatalf("a 400 has no retry wait to report: %q", result.text)
	}
}
