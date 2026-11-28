package render

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

const feishuPreviewHook = "https://open.feishu.cn/open-apis/bot/v2/hook/••••••"

// Signature is the Feishu bot HMAC over "<timestamp>\n<secret>".
func Signature(timestamp int64, secret string) string {
	mac := hmac.New(sha256.New, []byte(strconv.FormatInt(timestamp, 10)+"\n"+secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// IMRequest builds the preset IM payloads. Credentials never reach settings or
// diagnostic output: in preview mode every secret becomes bullets.
func imRequest(message Message, channel Channel, config ChannelConfig, secret *string, preview bool) Request {
	request := Request{
		Method:  "POST",
		Headers: []HttpField{{Name: "Content-Type", Value: "application/json"}},
	}
	check := channel
	request.ResponseCheck = &check
	text := "AgentIsland\n" + message.Title + "\n" + message.Body
	key := ""
	if secret != nil {
		key = strings.TrimSpace(*secret)
	}

	var payload map[string]any
	switch channel {
	case ChannelFeishuBot:
		webhook, signing, ok := FeishuCredentials(key)
		if !ok && !preview {
			return Request{}
		}
		if preview {
			request.URL = feishuPreviewHook
		} else {
			request.URL = webhook
		}
		payload = map[string]any{"msg_type": "text", "content": map[string]any{"text": text}}
		if signing != "" {
			timestamp := time.Now().UnixMilli() / 1000
			payload["timestamp"] = strconv.FormatInt(timestamp, 10)
			if preview {
				payload["sign"] = "••••••"
			} else {
				payload["sign"] = Signature(timestamp, signing)
			}
		}
	case ChannelWechatPush, ChannelQqPush:
		request.URL = "https://www.pushplus.plus/send"
		channelName := "wechat"
		if channel == ChannelQqPush {
			channelName = "qq"
		}
		token := key
		if preview {
			token = "••••••"
		}
		payload = map[string]any{
			"token": token, "title": message.Title, "content": text,
			"template": "txt", "channel": channelName, "option": config.TopicOrURL,
		}
	case ChannelQqOneBot:
		base, ok := OneBotURL(config.URLTemplate)
		if !ok {
			return Request{}
		}
		group, err := strconv.ParseUint(config.TopicOrURL, 10, 64)
		if err != nil {
			return Request{}
		}
		request.URL = base + "/send_group_msg"
		for _, r := range key {
			if r < 0x20 || r == 0x7f || r == ' ' {
				return Request{}
			}
		}
		if key != "" {
			value := "Bearer " + key
			if preview {
				value = "Bearer ••••••"
			}
			request.Headers = append(request.Headers, HttpField{Name: "Authorization", Value: value})
		}
		payload = map[string]any{
			"group_id": group,
			"message":  []any{map[string]any{"type": "text", "data": map[string]any{"text": text}}},
		}
	default:
		return Request{}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Request{}
	}
	request.Body = string(encoded)
	return request
}
