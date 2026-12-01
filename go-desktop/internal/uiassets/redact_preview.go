package uiassets

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/redact"
	"agentisland.local/core/settings"
)

func (a *API) redactPreview(w http.ResponseWriter, raw json.RawMessage) {
	w.Header().Set("Cache-Control", "no-store")
	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &args); err != nil || len(args.Text) > 32<<10 || strings.TrimSpace(args.Text) == "" {
		writeError(w, http.StatusBadRequest, "请输入非空样例，最多 32 KiB")
		return
	}
	current, err := settings.NewStore(a.SettingsDir).ReadOnly()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "无法读取网关设置")
		return
	}
	if current.GatewayConfigPath == "" {
		writeError(w, http.StatusBadRequest, "请先保存网关配置文件路径")
		return
	}
	if !filepath.IsAbs(current.GatewayConfigPath) {
		writeError(w, http.StatusBadRequest, "网关配置文件需要绝对路径")
		return
	}
	cfg, err := config.Load(current.GatewayConfigPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无法加载网关配置，请检查文件和格式")
		return
	}
	writeJSON(w, struct {
		Enabled bool           `json:"enabled"`
		Preview redact.Preview `json:"preview"`
	}{cfg.Redaction.Enabled, redact.PreviewSample(args.Text, cfg.Redaction.Policies, cfg.Redaction.Enabled)})
}
