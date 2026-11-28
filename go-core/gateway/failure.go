package gateway

// FailureKind is the transport failure taxonomy. It mirrors the Rust
// connection_http::Failure enum; the codes are a stable machine readable
// contract for probe receipts and gate assertions.
type FailureKind string

// The failure kinds.
const (
	FailureInvalidAddress        FailureKind = "invalid_address"
	FailureInsecureTransport     FailureKind = "insecure_transport"
	FailureInvalidCredential     FailureKind = "invalid_credential"
	FailureCredentialUnavailable FailureKind = "credential_unavailable"
	FailureUnavailable           FailureKind = "unavailable"
	FailureTimeout               FailureKind = "timeout"
	FailureTls                   FailureKind = "tls"
	FailureRedirect              FailureKind = "redirect"
	FailureAuthFailed            FailureKind = "auth_failed"
	FailureRefreshFailed         FailureKind = "refresh_failed"
	FailureForbidden             FailureKind = "forbidden"
	FailureRateLimited           FailureKind = "rate_limited"
	FailureHttpStatus            FailureKind = "http_status"
	FailureTooLarge              FailureKind = "too_large"
	FailureInvalidJson           FailureKind = "invalid_json"
	FailureUnsupportedEncoding   FailureKind = "unsupported_encoding"
)

// Failure is one transport failure. HTTP status failures carry the status
// code; every other kind leaves Status at zero.
type Failure struct {
	Kind   FailureKind `json:"kind"`
	Status uint16      `json:"status"`
}

// Code returns the stable machine readable classification.
func (f Failure) Code() string {
	return string(f.Kind)
}

// Reason returns the user facing explanation.
func (f Failure) Reason() string {
	switch f.Kind {
	case FailureInvalidAddress:
		return "服务地址无效"
	case FailureInsecureTransport:
		return "非本机地址必须使用 HTTPS，明文 HTTP 会明文发送凭据"
	case FailureInvalidCredential:
		return "凭据格式无效，请检查凭据来源"
	case FailureCredentialUnavailable:
		return "凭据环境变量不可用，请检查应用启动环境"
	case FailureUnavailable:
		return "服务不可达或读取中断"
	case FailureTimeout:
		return "服务读取超时"
	case FailureTls:
		return "TLS 连接失败，请检查服务证书"
	case FailureRedirect:
		return "服务返回重定向，请填写最终地址"
	case FailureAuthFailed:
		return "服务拒绝凭据"
	case FailureRefreshFailed:
		return "令牌刷新失败：端点拒绝了刷新令牌或未返回 access token"
	case FailureForbidden:
		return "凭据没有此项读取权限"
	case FailureRateLimited:
		return "服务限流，请稍后手动重试"
	case FailureHttpStatus:
		return "服务返回错误状态"
	case FailureTooLarge:
		return "服务响应过大，已停止读取"
	case FailureInvalidJson:
		return "服务响应不是受支持的 JSON"
	case FailureUnsupportedEncoding:
		return "服务返回了不支持的压缩响应"
	}
	return ""
}
