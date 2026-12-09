package otlp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// GW-08 矩阵里挂着「OTLP 失败」一格，此前 Export 的失败面零断言：既有三条用例
// 全是成功路径或地址校验。失败面之所以要钉，是因为一条导出失败很容易被读成
// 「这次没有用量可报」——那会把「没发送」说成「没有数据」，与项目里
// 「未知不等于零」同一条口径。本判据钉两件事：失败时不返回回执、失败原因可区分。

// emptyReceipt 说「这张回执什么都没记」：失败时它必须整个是空的，而不是带了部分字段。
func emptyReceipt(receipt Receipt) bool {
	return receipt.EntriesCounted == 0 && receipt.Status == 0 && receipt.ContentType == "" &&
		receipt.BytesSent == 0 && len(receipt.Metrics) == 0 && !receipt.SentAuthorization
}

func exportFixture(t *testing.T) Snapshot {
	t.Helper()
	return Snapshot{EntriesCounted: 3}
}

func TestExportFailureCarriesNoReceiptAndNamesItsCause(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	t.Run("server answers a non-success status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "nope", http.StatusTooManyRequests)
		}))
		defer server.Close()
		receipt, err := Export(server.URL, exportFixture(t), now)
		if err == nil {
			t.Fatal("a 429 must not be reported as an export")
		}
		if !errors.Is(err, ErrHttpStatus) {
			t.Fatalf("the cause must be the status, got %v", err)
		}
		if !emptyReceipt(receipt) {
			t.Fatalf("a failed export must carry no receipt: %+v", receipt)
		}
	})

	t.Run("server is unreachable", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := server.URL
		server.Close()
		receipt, err := Export(url, exportFixture(t), now)
		if err == nil {
			t.Fatal("a closed endpoint must not be reported as an export")
		}
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("the cause must be unavailability, got %v", err)
		}
		if !emptyReceipt(receipt) {
			t.Fatalf("a failed export must carry no receipt: %+v", receipt)
		}
	})

	t.Run("server redirects instead of answering", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusTemporaryRedirect)
		}))
		defer server.Close()
		receipt, err := Export(server.URL, exportFixture(t), now)
		if err == nil {
			t.Fatal("a redirect must not be followed and must not count as an export")
		}
		// 重定向不跟随（CheckRedirect 直接返回 ErrUseLastResponse），所以 307 落到
		// 「非 2xx」那一类，而不是去请求 redirect 的目标。
		if !errors.Is(err, ErrHttpStatus) {
			t.Fatalf("a redirect must be reported as a status, got %v", err)
		}
		if !emptyReceipt(receipt) {
			t.Fatalf("a failed export must carry no receipt: %+v", receipt)
		}
	})

	t.Run("the address itself is refused before any request", func(t *testing.T) {
		receipt, err := Export("http://example.com:80/otlp", exportFixture(t), now)
		if err == nil {
			t.Fatal("an insecure remote address must be refused")
		}
		if !errors.Is(err, ErrInsecureTransport) {
			t.Fatalf("the cause must be the transport policy, got %v", err)
		}
		if !emptyReceipt(receipt) {
			t.Fatalf("a refused export must carry no receipt: %+v", receipt)
		}
	})
}

// 成功时才记录条目数与状态码：两者是「这次确实发出去了」的证据。
func TestExportSuccessRecordsWhatItSent(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	snapshot := exportFixture(t)
	receipt, err := Export(server.URL, snapshot, now)
	if err != nil {
		t.Fatalf("a 202 is an export: %v", err)
	}
	if receipt.EntriesCounted != snapshot.EntriesCounted {
		t.Fatalf("the receipt must say how many entries it carried: %+v", receipt)
	}
	if receipt.Status != http.StatusAccepted {
		t.Fatalf("the receipt must record the status it got: %+v", receipt)
	}
	if receipt.BytesSent <= 0 {
		t.Fatalf("a successful export sent bytes: %+v", receipt)
	}
	if receipt.SentAuthorization {
		t.Fatalf("this export sends no credentials: %+v", receipt)
	}
}
