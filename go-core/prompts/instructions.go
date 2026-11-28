package prompts

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Client selects one guidance target without exposing filesystem paths to the UI.
type Client string

const (
	ClientCodex  Client = "codex"
	ClientClaude Client = "claude"
)

const (
	codexScope         = "Codex 用户级 AGENTS.md；项目规则可能覆盖，新会话加载后需核对。不会启动工具或修改当前会话。"
	claudeScope        = "Claude Code 默认用户级 ~/.claude/CLAUDE.md；其他规则会共同加载，自定义配置目录不适用。请开启新会话并用 /context 核对。"
	instructionFileCap = 64 * 1024
)

// Preview is one explicitly approved instruction write plan.
type Preview struct {
	revision string `json:"-"`
	PlanID   string `json:"plan_id"`
	Name     string `json:"name"`
	Before   string `json:"before"`
	After    string `json:"after"`
	Scope    string `json:"scope"`
}

// Applied reports one published instruction write and its verification.
type Applied struct {
	BackupName string `json:"backup_name"`
	Verified   bool   `json:"verified"`
	Notice     string `json:"notice"`
}

// InstructionStore writes one client guidance file with preview/apply. The
// shared prompt library stays read-only here; only AGENTS.md / CLAUDE.md move.
type InstructionStore struct {
	library string
	target  string
	backups string
}

// ForClient resolves the target for one client. Existing Codex backups stay
// put; a custom Claude configuration directory is refused, not guessed.
func ForClient(library string, client Client, home string) (InstructionStore, error) {
	store := InstructionStore{library: library}
	switch client {
	case "", ClientCodex:
		if home == "" {
			return InstructionStore{}, errors.New("用户目录不可用")
		}
		store.target = filepath.Join(home, ".codex", "AGENTS.md")
		backups, err := ClientBackups(filepath.Join(filepath.Dir(library), "instruction-backups"), "codex", home)
		if err != nil {
			return InstructionStore{}, err
		}
		store.backups = backups
	case ClientClaude:
		if strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")) != "" {
			return InstructionStore{}, errors.New("Claude Code 使用自定义配置目录，当前仅支持默认用户目录；未改写指令")
		}
		if home == "" {
			return InstructionStore{}, errors.New("用户目录不可用")
		}
		store.target = filepath.Join(home, ".claude", "CLAUDE.md")
		backups, err := ClientBackups(filepath.Join(filepath.Dir(library), "instruction-backups"), "claude", home)
		if err != nil {
			return InstructionStore{}, err
		}
		store.backups = backups
	default:
		return InstructionStore{}, errors.New("指令目标不受支持")
	}
	return store, nil
}

func (s InstructionStore) scope() string {
	if filepath.Base(s.target) == "CLAUDE.md" {
		return claudeScope
	}
	return codexScope
}

func readInstruction(path string) (*string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > instructionFileCap {
		return nil, errors.New("文件类型或大小不受支持，原件已保留")
	}
	bytes, err := os.ReadFile(path)
	if err != nil || len(bytes) > instructionFileCap {
		return nil, errors.New("文件超过读取上限")
	}
	body := string(bytes)
	return &body, nil
}

// current returns the target body and its content revision, refusing an
// existing AGENTS.override.md instead of writing past it.
func (s InstructionStore) current() (string, string, error) {
	base := filepath.Base(s.target)
	if base != "AGENTS.md" && base != "CLAUDE.md" || filepath.Dir(s.target) == "" {
		return "", "", errors.New("工具指令目录不可用")
	}
	overrideBody, err := readInstruction(filepath.Join(filepath.Dir(s.target), "AGENTS.override.md"))
	if err != nil {
		return "", "", err
	}
	if base != "CLAUDE.md" && overrideBody != nil && strings.TrimSpace(*overrideBody) != "" {
		return "", "", errors.New("存在用户级 AGENTS.override.md，请先在原工具核对；未改写指令")
	}
	body, err := readInstruction(s.target)
	if err != nil {
		return "", "", err
	}
	currentBody := ""
	if body != nil {
		currentBody = *body
	}
	if err := safe(currentBody, instructionFileCap); err != nil {
		return "", "", err
	}
	identity, err := json.Marshal([]interface{}{body, overrideBody})
	if err != nil {
		return "", "", errors.New("指令版本不可核实")
	}
	return currentBody, fmt.Sprintf("%x", sha256.Sum256(identity)), nil
}

func (s InstructionStore) plan(name, after, identity string) (Preview, error) {
	if err := safe(after, instructionFileCap); err != nil {
		return Preview{}, err
	}
	before, revision, err := s.current()
	if err != nil {
		return Preview{}, err
	}
	if before == after {
		return Preview{}, errors.New("指令内容相同，无需写入")
	}
	seed, err := json.Marshal([]interface{}{s.target, revision, identity, after})
	if err != nil {
		return Preview{}, errors.New("预览无法生成")
	}
	return Preview{
		revision: revision,
		PlanID:   fmt.Sprintf("%x", sha256.Sum256(seed)),
		Name:     name, Before: before, After: after, Scope: s.scope(),
	}, nil
}

// Preview reads the prompt and computes the write plan for one client.
func (s InstructionStore) Preview(id string, revision uint64) (Preview, error) {
	list, err := (Store{library: s.library}).List()
	if err != nil {
		return Preview{}, err
	}
	if list.Revision != revision {
		return Preview{}, errors.New("提示词库已变化，请刷新后预览")
	}
	index := -1
	for i, prompt := range list.Items {
		if prompt.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return Preview{}, errors.New("提示词已不存在")
	}
	return s.plan(list.Items[index].Draft.Name, list.Items[index].Draft.Body, fmt.Sprintf("prompt:%s:%d", id, revision))
}

// PreviewRestore computes the plan that rewinds to one named backup.
func (s InstructionStore) PreviewRestore(name string) (Preview, error) {
	if !BackupName(name) {
		return Preview{}, errors.New("备份名称不在支持范围")
	}
	body, err := readInstruction(filepath.Join(s.backups, name))
	if err != nil {
		return Preview{}, err
	}
	if body == nil {
		return Preview{}, errors.New("备份已不存在")
	}
	return s.plan(name, *body, "backup:"+name)
}

// publish writes the backup first, rechecks the identity, then swaps the target.
func (s InstructionStore) publish(plan Preview) (Applied, error) {
	_, revision, err := s.current()
	if err != nil {
		return Applied{}, err
	}
	if revision != plan.revision {
		return Applied{}, errors.New("指令已变化，请重新预览")
	}
	if err := os.MkdirAll(s.backups, 0o700); err != nil {
		return Applied{}, errors.New("备份目录无法创建，未写入指令")
	}
	idBytes := make([]byte, 16)
	if _, err := cryptoRead(idBytes); err != nil {
		return Applied{}, errors.New("备份名称无法生成")
	}
	idBytes[6] = idBytes[6]&0x0f | 0x40
	idBytes[8] = idBytes[8]&0x3f | 0x80
	backupName := fmt.Sprintf("instructions-%x-%x-%x-%x-%x.md", idBytes[:4], idBytes[4:6], idBytes[6:8], idBytes[8:10], idBytes[10:])
	backupPath := filepath.Join(s.backups, backupName)
	if err := createExclusive(backupPath, []byte(plan.Before)); err != nil {
		return Applied{}, errors.New("备份失败，指令未改动")
	}
	check, err := readInstruction(backupPath)
	if err != nil || check == nil || safe(*check, instructionFileCap) != nil {
		return Applied{}, errors.New("备份校验失败，指令未改动")
	}
	if _, updated, err := s.current(); err != nil || updated != revision {
		return Applied{}, errors.New("指令或覆盖文件已变化，备份保留，请重新预览")
	}
	if err := os.MkdirAll(filepath.Dir(s.target), 0o700); err != nil {
		return Applied{}, errors.New("指令目录无法创建，备份保留")
	}
	if err := replaceValidated(s.target, []byte(plan.After)); err != nil {
		return Applied{}, errors.New("指令写入失败，备份已保留")
	}
	verified := false
	if body, err := readInstruction(s.target); err == nil && body != nil && *body == plan.After {
		verified = true
	}
	notice := s.scope()
	if !verified {
		notice = "指令已写入，读回或覆盖状态未确认；请在原工具核对，勿重复应用。"
	}
	return Applied{BackupName: backupName, Verified: verified, Notice: notice}, nil
}

// Apply runs the previewed plan; a stale plan id is refused.
func (s InstructionStore) Apply(id string, revision uint64, planID string) (Applied, error) {
	plan, err := s.Preview(id, revision)
	if err != nil {
		return Applied{}, err
	}
	if plan.PlanID != planID {
		return Applied{}, errors.New("指令或提示词已变化，请重新预览")
	}
	return s.publish(plan)
}

// Restore rewinds the target to one named backup after plan verification.
func (s InstructionStore) Restore(name, planID string) (Applied, error) {
	plan, err := s.PreviewRestore(name)
	if err != nil {
		return Applied{}, err
	}
	if plan.PlanID != planID {
		return Applied{}, errors.New("指令或备份已变化，请重新预览")
	}
	return s.publish(plan)
}
