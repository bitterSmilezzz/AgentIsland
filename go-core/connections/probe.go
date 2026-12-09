package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	probeTimeout    = 5 * time.Second
	probeMaxBody    = 512 * 1024
	probeMaxBalance = 1 << 40
)

// ProbeResult is what a successful probe could actually read. Balance and
// Plan are separate because they answer different questions: a service that
// reports a balance but no plan is still useful, while one that reports
// neither has said nothing. Nil is not zero: a balance of 0 is a reading,
// an absent field is not.
type ProbeResult struct {
	Balance     *float64
	Unit        string
	Plan        string
	PlanMissing bool
	Refreshed   bool
}

// ProbeFailure is the category a refusal belongs to. The interface shows a
// different word for each — 鉴权失败、无读取权限、不可达 — and inferring the
// category from the sentence would break the moment a sentence is reworded.
type ProbeFailure string

const (
	ProbeFailedAuth        ProbeFailure = "auth_failed"
	ProbeFailedPermission  ProbeFailure = "permission_denied"
	ProbeFailedOffline     ProbeFailure = "offline"
	ProbeFailedCredential  ProbeFailure = "credential_unavailable"
	ProbeFailedUnsupported ProbeFailure = "unsupported"
	ProbeFailedOther       ProbeFailure = "error"
)

// FailureError carries a category with the sentence the user reads.
func (f ProbeFailure) FailureError(message string) error {
	return probeError{Category: f, Message: message}
}

type probeError struct {
	Category ProbeFailure
	Message  string
}

func (e probeError) Error() string { return e.Message }

func (e probeError) Is(target error) bool {
	other, ok := target.(probeError)
	return ok && other.Category == e.Category
}

// FailureOf reports the category of a refusal. Unclassified errors are
// ProbeFailedOther rather than a guess.
func FailureOf(err error) ProbeFailure {
	if err == nil {
		return ""
	}
	var failure probeError
	if errors.As(err, &failure) {
		return failure.Category
	}
	return ProbeFailedOther
}

// RefreshTokenFunc reads a secret by the reference the connection declares.
// It is a parameter so this package never reads the environment or a keychain
// itself: the caller decides what a reference resolves to.
type RefreshTokenFunc func(ref string) (string, error)

// Getter issues the outbound balance request.
type Getter func(*http.Request) (*http.Response, error)

// TokenExchanger performs the RFC 6749 refresh-token exchange.
type TokenExchanger func(ctx context.Context, target *url.URL, clientID, refreshToken string) (string, error)

// Probe asks the configured service what it currently reports.
//
// Every address is judged by transportPolicy before a byte is written: the
// credential travels in the first request, so deciding afterwards is not a
// decision. Using the same predicate as the save path means a connection
// cannot be probed under a policy saving would have refused.
func Probe(ctx context.Context, item Connection, read RefreshTokenFunc, get Getter, exchange TokenExchanger) (ProbeResult, error) {
	var result ProbeResult
	if item.Quota == nil && item.Refresh == nil {
		// Nothing was asked, so nothing failed: a connection that declares no
		// source is "nothing to probe", not "the probe failed".
		return result, ProbeFailedUnsupported.FailureError("该连接没有声明余额或令牌刷新，无可探测内容")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	access := ""
	if item.CredentialRef != nil {
		// A declared reference with no reader is a build problem, not a licence to
		// ask anonymously: the request would go out with no credential at all and
		// an upstream that answers it would be reported as a real reading. The
		// refresh branch below already refuses the same shape for the same reason.
		if read == nil {
			return result, ErrNoCredentialStore
		}
		value, err := read(item.CredentialRef.Name)
		if err != nil {
			return result, ProbeFailedCredential.FailureError(fmt.Sprintf("读取凭据 %s 失败", item.CredentialRef.Name))
		}
		access = strings.TrimSpace(value)
	}
	if item.Refresh != nil {
		tokenURL, err := url.Parse(item.Refresh.TokenURL)
		if err != nil || transportPolicy(tokenURL) != nil {
			return result, errors.New("令牌端点必须使用 HTTPS（本机回环地址除外）")
		}
		if read == nil || exchange == nil {
			return result, errors.New("没有可用的刷新令牌读取器或交换器")
		}
		refresh, err := read(item.Refresh.RefreshTokenEnv)
		if err != nil || strings.TrimSpace(refresh) == "" {
			return result, fmt.Errorf("读取刷新令牌 %s 失败", item.Refresh.RefreshTokenEnv)
		}
		token, err := exchange(probeCtx, tokenURL, item.Refresh.ClientID, strings.TrimSpace(refresh))
		if err != nil {
			return result, err
		}
		// An empty result is not a token. Continuing would send the balance
		// request with whatever stale credential was read, and the reading would
		// look authorised when the exchange had actually failed.
		if strings.TrimSpace(token) == "" {
			return result, errors.New("令牌响应缺少 access_token")
		}
		access = token
		result.Refreshed = true
	}
	if item.Quota == nil {
		return result, nil
	}

	endpoint, err := quotaAddress(item)
	if err != nil {
		return result, err
	}
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return result, errors.New("余额查询请求无法构造")
	}
	if access != "" {
		applyProbeAuth(request, item.Auth, access)
	}
	if get == nil {
		get = HTTPGetter(nil)
	}
	response, err := get(request)
	if err != nil {
		return result, ProbeFailedOffline.FailureError("余额查询请求失败")
	}
	defer response.Body.Close()
	body, err := readBoundedBody(response.Body)
	if err != nil {
		return result, errors.New("余额查询响应不可读")
	}
	if response.StatusCode != http.StatusOK {
		category := ProbeFailedOther
		switch response.StatusCode {
		case http.StatusUnauthorized:
			category = ProbeFailedAuth
		case http.StatusForbidden:
			category = ProbeFailedPermission
		}
		return result, category.FailureError(fmt.Sprintf("余额查询返回 %d", response.StatusCode))
	}
	return result, readQuota(body, item.Quota, &result)
}

// quotaAddress resolves the declared endpoint. An absolute address is judged
// by transportPolicy; a relative one is appended to the connection base URL so
// one rule governs both forms and a relative path cannot escape it.
func quotaAddress(item Connection) (string, error) {
	raw := strings.TrimSpace(item.Quota.Endpoint)
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		parsed, err := url.Parse(raw)
		if err != nil || transportPolicy(parsed) != nil {
			return "", errors.New("余额查询端点必须使用 HTTPS（本机回环地址除外）")
		}
		return raw, nil
	}
	base, err := url.Parse(item.BaseURL)
	if err != nil || transportPolicy(base) != nil {
		return "", errors.New("连接地址必须使用 HTTPS（本机回环地址除外）")
	}
	relative, err := url.Parse(strings.TrimPrefix(raw, "/"))
	if err != nil {
		return "", errors.New("余额相对路径格式无效")
	}
	return base.ResolveReference(relative).String(), nil
}

// readBoundedBody reads at most one byte past the budget, so "the body is
// larger than the limit" and "the body ended" stay different answers. Reading
// exactly the limit would truncate an oversized body into a legal prefix — a
// short but valid JSON answer, reported as a real reading.
func readBoundedBody(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, probeMaxBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > probeMaxBody {
		return nil, errors.New("body exceeds the read-only budget")
	}
	return raw, nil
}

func applyProbeAuth(request *http.Request, scheme AuthScheme, token string) {
	switch scheme.Kind {
	case "bearer":
		request.Header.Set("Authorization", "Bearer "+token)
	case "header":
		request.Header.Set(scheme.Name, token)
	}
}

// readQuota extracts the declared dotted paths. A path that is absent leaves
// the field nil; a path present but not a number is an error, because "the
// service said something we could not read" differs from "it said nothing".
func readQuota(body []byte, quota *QuotaConfig, result *ProbeResult) error {
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return errors.New("余额查询响应不是有效 JSON")
	}
	if value, ok := lookupPath(decoded, quota.BalancePath); ok {
		number, err := numeric(value)
		if err != nil {
			return fmt.Errorf("余额读数 %s 不是数字", quota.BalancePath)
		}
		result.Balance = &number
	}
	if quota.Unit != nil {
		result.Unit = *quota.Unit
	}
	if quota.PlanPath == nil {
		return nil
	}
	value, ok := lookupPath(decoded, *quota.PlanPath)
	if !ok {
		result.PlanMissing = true
		return nil
	}
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return fmt.Errorf("套餐读数 %s 不是非空字符串", *quota.PlanPath)
	}
	result.Plan = text
	return nil
}

func lookupPath(decoded any, path string) (any, bool) {
	current := decoded
	for _, segment := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[segment]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// numeric accepts a JSON number or a decimal string: several services report
// balances as quoted strings, and refusing those would call a legible reading
// unreadable.
func numeric(value any) (float64, error) {
	switch typed := value.(type) {
	case float64:
		if typed != typed || typed < 0 || typed > probeMaxBalance {
			return 0, errors.New("not a balance")
		}
		return typed, nil
	case string:
		number, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil || number != number || number < 0 || number > probeMaxBalance {
			return 0, errors.New("not a balance")
		}
		return number, nil
	default:
		return 0, errors.New("not a balance")
	}
}

// ExchangeRefreshToken performs the RFC 6749 refresh_token grant. The client
// id and refresh token travel in the form body, never the URL, so they cannot
// land in a proxy log.
func ExchangeRefreshToken(ctx context.Context, target *url.URL, clientID, refreshToken string) (string, error) {
	if target == nil || transportPolicy(target) != nil {
		return "", errors.New("令牌端点必须使用 HTTPS（本机回环地址除外）")
	}
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {refreshToken}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("令牌请求无法构造")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response, err := defaultProbeClient.Do(request)
	if err != nil {
		return "", errors.New("令牌交换请求失败")
	}
	defer response.Body.Close()
	body, err := readBoundedBody(response.Body)
	if err != nil {
		return "", errors.New("令牌响应不可读")
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("令牌交换返回 %d", response.StatusCode)
	}
	var envelope struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || strings.TrimSpace(envelope.AccessToken) == "" {
		return "", errors.New("令牌响应缺少 access_token")
	}
	if envelope.TokenType != "" && !strings.EqualFold(envelope.TokenType, "bearer") {
		return "", fmt.Errorf("不支持的令牌类型 %s", envelope.TokenType)
	}
	return envelope.AccessToken, nil
}
