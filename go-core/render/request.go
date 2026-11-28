package render

import (
	"encoding/json"
	"net/url"
	"strings"
)

const maskedBullet = "••••••"

// FeishuCredentials accepts either a bare webhook URL or a small JSON document
// carrying the webhook and its signing secret. The address must be the real
// Feishu hook over HTTPS with an alphanumeric hook id.
func FeishuCredentials(secret string) (webhook string, signing string, ok bool) {
	webhook = strings.TrimSpace(secret)
	signing = ""
	var document struct {
		Webhook       string `json:"webhook"`
		SigningSecret string `json:"signingSecret"`
	}
	if err := json.Unmarshal([]byte(secret), &document); err == nil && document.Webhook != "" {
		webhook = document.Webhook
		signing = document.SigningSecret
	}
	parsed, err := url.Parse(webhook)
	if err != nil {
		return "", "", false
	}
	hook, found := strings.CutPrefix(parsed.Path, "/open-apis/bot/v2/hook/")
	if !found {
		return "", "", false
	}
	port := parsed.Port()
	if port == "" && parsed.Scheme == "https" {
		port = "443"
	}
	valid := parsed.Scheme == "https" && strings.EqualFold(parsed.Hostname(), "open.feishu.cn") &&
		port == "443" && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" &&
		hook != "" && isAlphanumericDash(hook)
	if !valid {
		return "", "", false
	}
	return webhook, signing, true
}

func isAlphanumericDash(text string) bool {
	for _, c := range []byte(text) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// OneBotURL validates the local OneBot address and strips a trailing slash.
func OneBotURL(address string) (string, bool) {
	trimmed := strings.TrimSpace(address)
	for _, r := range address {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return "", false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	return strings.TrimRight(parsed.String(), "/"), true
}

// RenderRequest builds the concrete request for a channel. maskedPreview keeps
// every credential out of the result: the preview exists so a user can see
// which bytes would leave this machine before any of them do.
func RenderRequest(message Message, channel Channel, config ChannelConfig, secret *string, maskedPreview bool) Request {
	switch channel {
	case ChannelFeishuBot, ChannelWechatPush, ChannelQqPush, ChannelQqOneBot:
		return imRequest(message, channel, config, secret, maskedPreview)
	case ChannelNtfy:
		base := "https://ntfy.sh"
		topic := config.TopicOrURL
		if strings.HasPrefix(config.TopicOrURL, "http") {
			base = config.TopicOrURL
			topic = ""
		}
		target := base
		if topic != "" {
			target = base + "/" + topic
		}
		capped := clamp(message, target)
		priority := "3"
		if message.Urgent {
			priority = "4"
		}
		return Request{
			URL:     capped.url,
			Method:  "POST",
			Headers: []HttpField{{Name: "X-Title", Value: capped.title}, {Name: "X-Priority", Value: priority}},
			Body:    capped.body,
		}
	case ChannelCustomHTTP:
		key := ""
		if secret != nil {
			key = *secret
		}
		keyText := key
		if maskedPreview {
			keyText = Masked(key)
		}
		filled := Fill(config.URLTemplate, keyText, QueryValue(message.Title), QueryValue(message.Body))
		var headers []HttpField
		var body string
		if config.UseJSONBody {
			headers = append(headers, HttpField{Name: "Content-Type", Value: "application/json"})
			if config.BodyTemplate == "" {
				body = "{\"title\":" + JSONString(message.Title) + ",\"body\":" + JSONString(message.Body) + "}"
			} else {
				body = Fill(config.BodyTemplate, keyText, DroppingJSONQuotes(JSONString(message.Title)), DroppingJSONQuotes(JSONString(message.Body)))
			}
		} else {
			headers = append(headers, HttpField{Name: "Content-Type", Value: "application/x-www-form-urlencoded"})
			if config.BodyTemplate == "" {
				body = "title=" + FormValue(message.Title) + "&content=" + FormValue(message.Body)
			} else {
				body = Fill(config.BodyTemplate, keyText, FormValue(message.Title), FormValue(message.Body))
			}
		}
		return Request{URL: filled, Method: "POST", Headers: headers, Body: body}
	default:
		// SMTP without a credential renders only a readable subject: there is no
		// address to connect to, and inventing one would be a lie.
		if secret == nil {
			return Request{
				Method:  "SMTP",
				Headers: []HttpField{{Name: "Subject", Value: message.Title}},
				Body:    message.Body,
			}
		}
		password := *secret
		if maskedPreview {
			password = maskedBullet
		}
		return Request{
			Method:  "SMTP",
			Headers: []HttpField{{Name: "Subject", Value: message.Title}},
			Body:    message.Body,
			SMTP: &SmtpTarget{
				Host: config.SMTPHost, Port: config.SMTPPort, User: config.SMTPUser,
				Password: password, From: config.SMTPUser, To: config.SMTPTo,
			},
		}
	}
}
