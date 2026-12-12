package provider

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"agentisland.local/core/connections"
	"agentisland.local/core/prompts"
)

const maxModelBodyBytes = 512 * 1024

// The list has two separate budgets and they mean different things: maxListEntries
// is what will be parsed at all, maxDisplayedModels is what the page shows. They
// used to be inline literals (4096 and 200) with no test behind either, so both
// could be deleted without turning any gate red.
const (
	maxListEntries     = 4096
	maxDisplayedModels = 200
)

// ReadError keeps the machine-readable code next to the message: the UI shows
// the message, the gates assert on the code.
type ReadError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e ReadError) Error() string { return e.Message }

func readError(code, message string) error { return ReadError{Code: code, Message: message} }

// ModelList is a bounded, de-duplicated view of what the endpoint offers.
type ModelList struct {
	CheckedAtMS uint64   `json:"checked_at_ms"`
	Models      []string `json:"models"`
	Total       int      `json:"total"`
	Truncated   bool     `json:"truncated"`
}

// ProfileForApply re-reads the stored tier and requires it to still equal the
// one the UI is holding, so a concurrent edit invalidates the read instead of
// silently reading a different target.
func ProfileForApply(dir, id string, expected CodexProfile) (CodexProfile, error) {
	list, err := ListChecked(filepathJoin(dir, "profiles.json"))
	if err != nil {
		return CodexProfile{}, err
	}
	for _, profile := range list {
		if profile.ID != id {
			continue
		}
		if !sameProfile(profile, expected) {
			return CodexProfile{}, errors.New("档位已被其他窗口修改，请刷新后重新预览")
		}
		return profile, nil
	}
	return CodexProfile{}, errors.New("没有这个档位，请刷新后重试")
}

func sameProfile(a, b CodexProfile) bool {
	left, errA := a.Normalized()
	right, errB := b.Normalized()
	if errA != nil || errB != nil {
		return false
	}
	leftJSON, marshalA := json.Marshal(left)
	rightJSON, marshalB := json.Marshal(right)
	return marshalA == nil && marshalB == nil && string(leftJSON) == string(rightJSON)
}

func filepathJoin(dir, name string) string {
	if strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

// ModelTarget resolves the endpoint this tier reads from. Plaintext HTTP is
// allowed only for loopback: anything else would put the credential on the
// wire in clear text, which is decided before the socket exists.
func ModelTarget(profile CodexProfile) (string, error) {
	normalized, err := profile.Normalized()
	if err != nil {
		return "", err
	}
	if err := normalized.EnsureWritableProtocol(); err != nil {
		return "", err
	}
	base, err := connections.NormalizeURL(normalized.BaseURL)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Hostname() == "" {
		return "", errors.New("接口地址无效")
	}
	if parsed.Scheme != "https" && !isLoopback(parsed.Hostname()) {
		return "", errors.New("读取模型需要 HTTPS，或本机回环 HTTP 地址")
	}
	joined, err := url.Parse(base + "models")
	if err != nil {
		return "", errors.New("接口地址无效")
	}
	return joined.String(), nil
}

func isLoopback(host string) bool {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ParseModelList validates the OpenAI-shaped list response: bounded size,
// conservative identifiers, no credential shapes, and no id echoing the
// bearer token that was just used.
func ParseModelList(payload []byte, nowMS int64, secret string) (ModelList, error) {
	invalid := func() (ModelList, error) {
		return ModelList{}, errors.New("服务模型格式不受支持，未取得有效清单")
	}
	var document struct {
		Object *string           `json:"object"`
		Error  json.RawMessage   `json:"error"`
		Data   []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &document); err != nil {
		return invalid()
	}
	if document.Object == nil || *document.Object != "list" || document.Error != nil {
		return invalid()
	}
	if document.Data == nil {
		return invalid()
	}
	if len(document.Data) > maxListEntries {
		return ModelList{}, errors.New("服务模型数量超过读取上限")
	}
	unique := map[string]bool{}
	for _, item := range document.Data {
		var entry struct {
			Object *string `json:"object"`
			ID     *string `json:"id"`
		}
		if err := json.Unmarshal(item, &entry); err != nil || entry.Object == nil || entry.ID == nil {
			return invalid()
		}
		id := *entry.ID
		if *entry.Object != "model" || id == "" || len([]rune(id)) > 160 || !conservativeLabel(id) ||
			strings.Contains(id, "sk-") || strings.Contains(id, "AIza") || prompts.KnownPrivate(id) ||
			(secret != "" && strings.Contains(id, secret)) {
			return invalid()
		}
		unique[id] = true
	}
	ids := make([]string, 0, len(unique))
	for id := range unique {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	total := len(ids)
	if total > maxDisplayedModels {
		ids = ids[:maxDisplayedModels]
	}
	return ModelList{
		CheckedAtMS: uint64(nowMS), Models: ids, Total: total, Truncated: total > maxDisplayedModels,
	}, nil
}

func conservativeLabel(id string) bool {
	for _, c := range id {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("-_./:[]@", c) {
			continue
		}
		return false
	}
	return true
}

// ReadModels performs the read with injected credential and transport, so the
// validation path is testable without a socket and without a real secret.
func ReadModels(profile CodexProfile, nowMS int64, credential func(string) (string, bool), fetch func(target, secret string) ([]byte, error)) (ModelList, error) {
	target, err := ModelTarget(profile)
	if err != nil {
		return ModelList{}, err
	}
	secret, ok := credential(profile.EnvKey)
	if !ok || secret == "" {
		return ModelList{}, readError("credential_unavailable", "凭据环境变量不可用，请检查应用启动环境")
	}
	payload, err := fetch(target, secret)
	if err != nil {
		return ModelList{}, err
	}
	return ParseModelList(payload, nowMS, secret)
}

// HTTPReadModels is the real transport: Bearer auth, no redirects, a bounded
// body, and failures classified the way the Rust probe reports them.
func HTTPReadModels(profile CodexProfile, nowMS int64) (ModelList, error) {
	return ReadModels(profile, nowMS,
		func(name string) (string, bool) {
			value, ok := os.LookupEnv(name)
			return value, ok && value != ""
		},
		func(target, secret string) ([]byte, error) {
			return getJSON(target, secret)
		})
}

func getJSON(target, secret string) ([]byte, error) {
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return nil, readError("invalid_address", "服务地址无效")
	}
	request.Header.Set("Authorization", "Bearer "+secret)
	client := defaultModelReadClient()
	response, err := client.Do(request)
	if err != nil {
		if isTimeout(err) {
			return nil, readError("timeout", "服务读取超时")
		}
		return nil, readError("unavailable", "服务不可达或读取中断")
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		return nil, readError("redirect", "服务返回重定向，请填写最终地址")
	}
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return nil, readError("auth_failed", "服务拒绝凭据")
	case http.StatusForbidden:
		return nil, readError("forbidden", "凭据没有此项读取权限")
	case http.StatusTooManyRequests:
		return nil, readError("rate_limited", "服务限流，请稍后手动重试")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readError("http_status", "服务返回错误状态")
	}
	limited := io.LimitReader(response.Body, maxModelBodyBytes+1)
	payload, err := io.ReadAll(limited)
	if err != nil {
		return nil, readError("unavailable", "服务不可达或读取中断")
	}
	if len(payload) > maxModelBodyBytes {
		return nil, readError("too_large", "服务响应过大，已停止读取")
	}
	return payload, nil
}

// defaultModelReadClient is the read's own client. It must not inherit the
// environment proxy, and the response must not be transparently decompressed:
// the read is a single manual GET against the address the user declared, and a
// proxy would receive the bearer header.
func defaultModelReadClient() *http.Client {
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{Proxy: nil, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
