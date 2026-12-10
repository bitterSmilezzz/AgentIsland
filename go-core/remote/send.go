package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"agentisland.local/core/render"
)

type outcome struct {
	accepted  bool
	permanent bool
	throttled bool
	text      string
	// bounced marks a message the receiving server refused for its address: a
	// 5xx answered at RCPT. It is a delivery verdict about the recipient, not a
	// failure to reach the server, and the two fix differently — one is a wrong
	// address, the other is a wrong server or a network problem.
	bounced bool
	// A final SMTP response was lost after submitting the body.
	acceptanceUnknown bool
}

const (
	maxResponseBytes = 64 << 10
	deliveryTimeout  = 10 * time.Second
)

var outboundHTTP = &http.Client{
	Timeout:   deliveryTimeout,
	Transport: &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func perform(request render.Request, now time.Time) outcome {
	if request.Method == "SMTP" || request.SMTP != nil {
		return performSMTP(request, now)
	}
	return performHTTP(request)
}

func performHTTP(request render.Request) outcome {
	req, err := http.NewRequest(request.Method, request.URL, strings.NewReader(request.Body))
	if err != nil || req.URL.Hostname() == "" || req.URL.User != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return outcome{permanent: true, text: "地址无法解析"}
	}
	for _, field := range request.Headers {
		req.Header.Set(field.Name, field.Value)
	}
	response, err := outboundHTTP.Do(req)
	if err != nil {
		// A transport error can embed the credential-bearing URL or header.
		return outcome{text: "无法连接通知服务或读取响应"}
	}
	defer response.Body.Close()
	code := response.StatusCode
	switch {
	case code >= 200 && code < 300:
		if request.ResponseCheck == nil {
			return outcome{accepted: true}
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
		if err != nil || len(body) > maxResponseBytes {
			body = nil
		}
		return checkBusiness(*request.ResponseCheck, body)
	case code == 429 || code == 503:
		reason := fmt.Sprintf("服务端返回 %d", code)
		if seconds, err := strconv.ParseInt(response.Header.Get("Retry-After"), 10, 64); err == nil && seconds >= 0 {
			reason += fmt.Sprintf("（约 %d 秒后可重试）", seconds)
		}
		return outcome{throttled: true, text: reason}
	case code >= 300 && code < 400:
		return outcome{permanent: true, text: fmt.Sprintf("服务端返回 %d：目标回了重定向，已停止发送", code)}
	default:
		permanent := code >= 400 && code < 500 && code != 408 && code != 425
		return outcome{permanent: permanent, text: fmt.Sprintf("服务端返回 %d", code)}
	}
}

func checkBusiness(channel render.Channel, body []byte) outcome {
	var data map[string]json.RawMessage
	var raw json.RawMessage
	successCode := int64(0)
	validStatus := true
	if json.Unmarshal(body, &data) == nil {
		switch channel {
		case render.ChannelFeishuBot:
			var exists bool
			raw, exists = data["code"]
			if !exists {
				raw = data["StatusCode"]
			}
		case render.ChannelWechatPush, render.ChannelQqPush:
			raw = data["code"]
			successCode = 200
		case render.ChannelQqOneBot:
			raw = data["retcode"]
			var status string
			validStatus = json.Unmarshal(data["status"], &status) == nil && status == "ok"
		}
	}
	code, err := strconv.ParseInt(string(raw), 10, 64)
	if err == nil && code == successCode && validStatus {
		return outcome{accepted: true}
	}
	codeText := "无有效回执"
	if err == nil {
		codeText = strconv.FormatInt(code, 10)
	}
	return outcome{permanent: true, text: fmt.Sprintf("%s未确认受理（业务码 %s），请检查机器人配置与平台限制", Channel(channel).Label(), codeText)}
}

type smtpTransport struct {
	timeout time.Duration
	dialTCP func(context.Context, string, string) (net.Conn, error)
	roots   *x509.CertPool // nil uses the system trust store
}

func productionSMTPTransport() smtpTransport {
	// Nil roots is the system trust store, not "skip verification": the handshake
	// still checks the chain and the host name against the platform's roots.
	return smtpTransport{timeout: deliveryTimeout, dialTCP: (&net.Dialer{}).DialContext}
}

func performSMTP(request render.Request, now time.Time) outcome {
	return productionSMTPTransport().send(request, now)
}

// tlsConfig is the one place the handshake settings are declared. Verification is
// never disabled and the server name is always the configured host, so a redirect
// or an off-by-one in the dial seam cannot quietly turn into an unverified channel.
func (transport smtpTransport) tlsConfig(host string) *tls.Config {
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: transport.roots}
}

func (transport smtpTransport) send(request render.Request, now time.Time) outcome {
	target := request.SMTP
	if target == nil || target.Port != 465 {
		return outcome{permanent: true, text: "SMTP 缺少目标或端口不是 465"}
	}
	for _, value := range []string{target.Host, target.From, target.To} {
		if value == "" || strings.ContainsAny(value, string([]byte{0, 13, 10})) {
			return outcome{permanent: true, text: "SMTP 地址无效"}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), transport.timeout)
	defer cancel()
	socket, err := transport.dialTCP(ctx, "tcp", net.JoinHostPort(target.Host, "465"))
	if err != nil {
		return smtpFailure(smtpStageConnect, err)
	}
	defer socket.Close()
	connection := tls.Client(socket, transport.tlsConfig(target.Host))
	if err := connection.HandshakeContext(ctx); err != nil {
		return smtpFailure(smtpStageConnect, err)
	}
	deadline, _ := ctx.Deadline()
	if err := connection.SetDeadline(deadline); err != nil {
		return smtpFailure(smtpStageConnect, err)
	}
	client, err := smtp.NewClient(connection, target.Host)
	if err != nil {
		return smtpFailure(smtpStageSession, err)
	}
	defer client.Close()
	if err := client.Auth(smtp.PlainAuth("", target.User, target.Password, target.Host)); err != nil {
		return smtpFailure(smtpStageAuth, err)
	}
	if err := client.Mail(target.From); err != nil {
		return smtpFailure(smtpStageSender, err)
	}
	if err := client.Rcpt(target.To); err != nil {
		return smtpFailure(smtpStageRecipient, err)
	}
	writer, err := client.Data()
	if err != nil {
		return smtpFailure(smtpStageContent, err)
	}
	var subject string
	for _, field := range request.Headers {
		if strings.EqualFold(field.Name, "Subject") {
			subject = strings.NewReplacer(string(rune(13)), " ", string(rune(10)), " ").Replace(field.Value)
			break
		}
	}
	crlf := string([]byte{13, 10})
	message := strings.Join([]string{
		"From: " + target.From, "To: " + target.To, "Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"MIME-Version: 1.0", "Content-Type: text/plain; charset=utf-8", "Date: " + now.Format(time.RFC1123Z), "", request.Body,
	}, crlf)
	if _, err := io.WriteString(writer, message); err != nil {
		return smtpFailure(smtpStageContent, err)
	}
	if err := writer.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && reply.Code >= 400 && reply.Code < 600 {
			return smtpFailure(smtpStageContent, err)
		}
		// The message terminator may have reached the server even if its
		// acknowledgement did not come back. Replaying could send it twice.
		return outcome{acceptanceUnknown: true, text: "SMTP 未返回正文受理确认"}
	}
	// DATA was accepted. A failed QUIT must not cause a duplicate send.
	_ = client.Quit()
	return outcome{accepted: true}
}

type smtpStage string

const (
	smtpStageConnect   smtpStage = "连接"
	smtpStageSession   smtpStage = "会话建立"
	smtpStageAuth      smtpStage = "认证"
	smtpStageSender    smtpStage = "发信人"
	smtpStageRecipient smtpStage = "收件人"
	smtpStageContent   smtpStage = "正文提交"
)

func smtpFailure(stage smtpStage, err error) outcome {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		permanent := reply.Code >= 500 && reply.Code < 600
		// A permanent refusal of the recipient is a bounce. A permanent refusal
		// of the content (DATA) is not: the address was fine and the message was
		// rejected, which the operator fixes by changing what is sent.
		bounced := permanent && stage == smtpStageRecipient
		return outcome{permanent: permanent, bounced: bounced, text: fmt.Sprintf("SMTP %s返回 %d", stage, reply.Code)}
	}
	return outcome{text: "SMTP " + string(stage) + "失败"}
}
