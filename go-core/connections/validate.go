package connections

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"
)

// transportPolicy decides before any socket is opened. Once a request goes
// out the credential is already in the message, so checking afterwards is
// not a check.
func transportPolicy(target *url.URL) error {
	switch target.Scheme {
	case "https":
		return nil
	case "http":
		if loopback(target.Hostname()) {
			return nil
		}
		return errors.New("insecure transport")
	default:
		return errors.New("invalid address")
	}
}

func loopback(host string) bool {
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	parsed := net.ParseIP(host)
	return parsed != nil && parsed.IsLoopback()
}

func containsCredential(text string) bool {
	return strings.Contains(text, "sk-") || strings.Contains(text, "AIza") || strings.Contains(text, "-----BEGIN")
}

// normalizeURL produces the canonical stored address. It rejects credentials,
// login information, query strings and fragments, and keeps reverse-proxy
// prefixes by forcing a trailing slash.
func NormalizeURL(text string) (string, error) {
	if len(text) > 2048 || strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 || r == 0x7f }) || containsCredential(text) {
		return "", errors.New("服务地址过长或包含凭据信息")
	}
	trimmed := strings.TrimSpace(text)
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.Port() == "0" {
		return "", errors.New("请输入有效的 HTTP 或 HTTPS 服务地址")
	}
	if parsed.User != nil || parsed.RawQuery != "" || strings.ContainsAny(trimmed, "?#") {
		return "", errors.New("服务地址不能包含登录信息、查询参数或片段")
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if port == "80" && parsed.Scheme == "http" || port == "443" && parsed.Scheme == "https" {
		port = ""
	}
	hostPort := host
	if strings.Contains(host, ":") {
		hostPort = "[" + host + "]"
	}
	if port != "" {
		hostPort += ":" + port
	}
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}
	return parsed.Scheme + "://" + hostPort + path, nil
}

// validEnvName is the single judgement for both credential and refresh
// references, so one concept cannot have two shapes.
func validEnvName(name string) bool {
	if name == "" || len(name) > 80 {
		return false
	}
	first := name[0]
	if !(first >= 'A' && first <= 'Z') && first != '_' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func validKind(kind Kind) bool {
	switch kind {
	case KindNewApi, KindMagpie, KindCCSwitch, KindCustomEndpoint:
		return true
	default:
		return false
	}
}

func validate(data Snapshot) error {
	if data.SchemaVersion != 1 {
		return errors.New("连接配置版本不受支持，原文件已保留")
	}
	if len(data.Items) > maxItems {
		return errors.New("最多保存 40 个服务连接")
	}
	if data.Revision > maxSafeInt {
		return errors.New("连接配置版本超出范围，原文件已保留")
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, item := range data.Items {
		if !validUUID(item.ID) || ids[item.ID] {
			return errors.New("连接身份无效，原文件已保留")
		}
		ids[item.ID] = true
		runes := utf8.RuneCountInString(item.Name)
		if item.Name == "" || strings.TrimSpace(item.Name) != item.Name || runes > 80 ||
			strings.ContainsFunc(item.Name, func(r rune) bool { return r < 0x20 || r == 0x7f }) ||
			containsCredential(item.Name) || names[item.Name] {
			return errors.New("连接名称应为 1–80 个字符且不能重复或含凭据")
		}
		names[item.Name] = true
		normalized, err := normalizeURL(item.BaseURL)
		if err != nil || normalized != item.BaseURL {
			return errors.New("连接地址格式无效，原文件已保留")
		}
		if !validKind(item.Kind) {
			return errors.New("连接类型不受支持，原文件已保留")
		}
		if item.UpdatedMS < item.CreatedMS || item.UpdatedMS > maxSafeInt {
			return errors.New("连接时间记录无效，原文件已保留")
		}
		if item.CredentialRef != nil {
			if item.CredentialRef.Kind != "environment" || !validEnvName(item.CredentialRef.Name) || containsCredential(item.CredentialRef.Name) {
				return errors.New("凭据引用须为大写环境变量名，不能填写密钥值")
			}
		}
		switch item.Auth.Kind {
		case "none":
		case "bearer":
		case "header":
			if !item.Auth.ValidHeaderName(item.Auth.Name) || containsCredential(item.Auth.Name) {
				return errors.New("自定义认证头名必须是合法的 HTTP 头名，不能填写凭据值")
			}
		default:
			return errors.New("认证方案不受支持，原文件已保留")
		}
		if item.Refresh != nil {
			if item.Auth.IsNone() {
				return errors.New("声明了令牌刷新却没有认证方案")
			}
			endpoint, err := normalizeURL(item.Refresh.TokenURL)
			if err != nil {
				return errors.New("令牌端点地址格式无效")
			}
			parsed, err := url.Parse(endpoint)
			if err != nil || transportPolicy(parsed) != nil {
				return errors.New("令牌端点必须使用 HTTPS（本机回环地址除外）")
			}
			if item.Refresh.ClientID == "" || len(item.Refresh.ClientID) > 200 ||
				strings.ContainsFunc(item.Refresh.ClientID, func(r rune) bool { return r < 0x20 || r == 0x7f }) ||
				containsCredential(item.Refresh.ClientID) {
				return errors.New("客户端标识无效，不能含控制字符或凭据值")
			}
			if !validEnvName(item.Refresh.RefreshTokenEnv) || containsCredential(item.Refresh.RefreshTokenEnv) {
				return errors.New("刷新令牌引用须为大写环境变量名，不能填写令牌值")
			}
		}
		if item.Quota != nil {
			if err := validateQuota(*item.Quota); err != nil {
				return err
			}
		}
		if !item.Auth.IsNone() && item.CredentialRef == nil {
			return errors.New("该认证方案需要先指定凭据来源（环境变量名）")
		}
	}
	return nil
}

func validateQuota(quota QuotaConfig) error {
	if quota.Endpoint == "" || len(quota.Endpoint) > 2048 ||
		strings.ContainsFunc(quota.Endpoint, func(r rune) bool { return r < 0x20 || r == 0x7f }) || containsCredential(quota.Endpoint) {
		return errors.New("余额查询端点无效，不能含控制字符或凭据值")
	}
	if !strings.HasPrefix(quota.Endpoint, "http://") && !strings.HasPrefix(quota.Endpoint, "https://") {
		if strings.HasPrefix(quota.Endpoint, "/") || strings.HasPrefix(quota.Endpoint, "\\") ||
			containsTraversal(quota.Endpoint) || !allowedRelative(quota.Endpoint) {
			return errors.New("余额相对路径格式无效，不得包含 .. 或非常规字符")
		}
	}
	if quota.BalancePath == "" || len(quota.BalancePath) > 100 || containsCredential(quota.BalancePath) || !dottedPath(quota.BalancePath) {
		return errors.New("余额提取路径须为点分隔的属性名（如 data.quota），不能包含凭据值")
	}
	if quota.Unit != nil && (utf8.RuneCountInString(*quota.Unit) > 16 ||
		strings.ContainsFunc(*quota.Unit, func(r rune) bool { return r < 0x20 || r == 0x7f }) || containsCredential(*quota.Unit)) {
		return errors.New("余额单位不能超过 16 个字符，不能含控制字符或凭据值")
	}
	if quota.PlanPath != nil && (*quota.PlanPath == "" || len(*quota.PlanPath) > 100 || containsCredential(*quota.PlanPath) || !dottedPath(*quota.PlanPath)) {
		return errors.New("套餐提取路径须为点分隔的属性名（如 data.plan），不能包含凭据值")
	}
	return nil
}

func containsTraversal(text string) bool {
	for _, part := range strings.Split(text, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func allowedRelative(text string) bool {
	for _, r := range text {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("_-/.?=&", r)) {
			return false
		}
	}
	return true
}

func dottedPath(path string) bool {
	for _, segment := range strings.Split(path, ".") {
		if segment == "" {
			return false
		}
		for _, r := range segment {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
				return false
			}
		}
	}
	return true
}

// PlaintextCredentialAllowed runs only on save. Already stored plaintext
// stays readable so the user can still see and fix their own configuration;
// the read path refuses it before a connection is attempted.
func PlaintextCredentialAllowed(item Connection) bool {
	if !item.Auth.IsNone() {
		parsed, err := url.Parse(item.BaseURL)
		if err != nil || transportPolicy(parsed) != nil {
			return false
		}
	}
	if item.Refresh != nil {
		if parsed, err := url.Parse(item.Refresh.TokenURL); err == nil && transportPolicy(parsed) != nil {
			return false
		}
	}
	if item.Quota != nil && (strings.HasPrefix(item.Quota.Endpoint, "http://") || strings.HasPrefix(item.Quota.Endpoint, "https://")) {
		if parsed, err := url.Parse(item.Quota.Endpoint); err == nil && transportPolicy(parsed) != nil {
			return false
		}
	}
	return true
}

func validUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, c := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func normalizeURL(text string) (string, error) { return NormalizeURL(text) }
