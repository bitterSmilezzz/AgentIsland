package skillspackage

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"

	"agentisland.local/core/prompts"
)

const editTTL = int64(30 * 60 * 1000)
const maxOpenEdits = 16

type editTicket struct {
	tool      Tool
	name      string
	directory os.FileInfo
	revision  string
	header    string
	expiresMS int64
}

type EditDocument struct {
	Ticket    string `json:"ticket"`
	Tool      Tool   `json:"tool"`
	Name      string `json:"name"`
	Body      string `json:"body"`
	ExpiresMS int64  `json:"expires_ms"`
}

type EditPreview struct {
	Preview Preview `json:"preview"`
	Before  string  `json:"before"`
	After   string  `json:"after"`
}

// EditRead opens the SKILL.md body for editing and pins the directory, tree
// revision and frontmatter the later save must still match.
func (s *Store) EditRead(id, generation string, now int64) (EditDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if runtime.GOOS != "darwin" {
		return EditDocument{}, errors.New("本平台技能编辑尚未验证")
	}
	for ticket, edit := range s.edits {
		if edit.expiresMS < now {
			delete(s.edits, ticket)
		}
	}
	if len(s.edits) >= maxOpenEdits {
		return EditDocument{}, errors.New("打开的技能正文过多，请关闭旧编辑后重试")
	}
	if generation != s.generation {
		return EditDocument{}, errors.New("技能清单已更新，请刷新后选择")
	}
	source, ok := s.sources[id]
	if !ok {
		return EditDocument{}, errors.New("来源技能不可核实，请刷新清单")
	}
	home, err := openDirectory(s.home)
	if err != nil {
		return EditDocument{}, errors.New("目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	root, err := skillsRoot(home, source.tool)
	if errors.Is(err, os.ErrNotExist) {
		return EditDocument{}, errors.New("来源目录已变化")
	}
	if err != nil {
		return EditDocument{}, err
	}
	defer root.Close()
	directory, err := openChild(root, source.name, true)
	if err != nil {
		return EditDocument{}, errors.New("技能元数据已变化，请刷新清单")
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || source.directory == nil || !os.SameFile(info, source.directory) {
		return EditDocument{}, errors.New("技能元数据已变化，请刷新清单")
	}
	skill, err := openChild(directory, "SKILL.md", false)
	if err != nil {
		return EditDocument{}, errors.New("技能元数据已变化，请刷新清单")
	}
	defer skill.Close()
	skillInfo, err := skill.Stat()
	if err != nil || source.skill == nil || !sameStamp(source.skill, skillInfo) {
		return EditDocument{}, errors.New("技能元数据已变化，请刷新清单")
	}
	tree, err := scanDirectory(directory)
	if err != nil {
		return EditDocument{}, err
	}
	name, err := packageName(&tree)
	if err != nil || name != source.name {
		return EditDocument{}, errors.New("技能名称与目录不一致，不编辑此目录")
	}
	content, err := skillBody(&tree)
	if err != nil {
		return EditDocument{}, err
	}
	header, body, err := splitBody(content)
	if err != nil {
		return EditDocument{}, err
	}
	ticket, err := newUUID()
	if err != nil {
		return EditDocument{}, err
	}
	if now > int64(^uint64(0)>>1)-editTTL {
		return EditDocument{}, errors.New("时间不在支持范围")
	}
	expires := now + editTTL
	s.edits[ticket] = &editTicket{tool: source.tool, name: source.name, directory: source.directory, revision: tree.Revision, header: header, expiresMS: expires}
	return EditDocument{Ticket: ticket, Tool: source.tool, Name: source.name, Body: body, ExpiresMS: expires}, nil
}

func skillBody(tree *Tree) (string, error) {
	item, ok := tree.Nodes["SKILL.md"]
	if !ok || !item.present {
		return "", errors.New("正文类型不支持")
	}
	if !utf8.ValidString(string(item.bytes)) {
		return "", errors.New("正文不是UTF-8")
	}
	return string(item.bytes), nil
}

// EditPreview checks the draft against the pinned tree and plans a save that
// keeps the frontmatter and resources.
func (s *Store) EditPreview(ticket, body string, now int64) (EditPreview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if runtime.GOOS != "darwin" {
		return EditPreview{}, errors.New("本平台技能编辑尚未验证")
	}
	edit := s.edits[ticket]
	if edit == nil {
		return EditPreview{}, errors.New("编辑已关闭，请重新打开正文")
	}
	if now > edit.expiresMS || now < edit.expiresMS-editTTL {
		return EditPreview{}, errors.New("编辑读取已到期或时钟变化；请保留草稿后重新读取")
	}
	if len(body) > MaxFile || prompts.KnownPrivate(body) {
		return EditPreview{}, errors.New("正文超过4 MiB或包含已识别凭据，未修改文件")
	}
	home, err := openDirectory(s.home)
	if err != nil {
		return EditPreview{}, errors.New("目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	root, err := skillsRoot(home, edit.tool)
	if errors.Is(err, os.ErrNotExist) {
		return EditPreview{}, errors.New("目标技能目录已变化")
	}
	if err != nil {
		return EditPreview{}, err
	}
	defer root.Close()
	directory, err := openChild(root, edit.name, true)
	if err != nil {
		return EditPreview{}, errors.New("技能文件不可读、已变化或为链接")
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || edit.directory == nil || !os.SameFile(info, edit.directory) {
		return EditPreview{}, errors.New("目标目录身份已变化，请保留草稿后重新读取")
	}
	tree, err := scanDirectory(directory)
	if err != nil {
		return EditPreview{}, err
	}
	if tree.Revision != edit.revision {
		return EditPreview{}, errors.New("技能包在编辑期间已变化，请保留草稿后重新读取")
	}
	old, err := skillBody(&tree)
	if err != nil {
		return EditPreview{}, err
	}
	_, before, err := splitBody(old)
	if err != nil {
		return EditPreview{}, err
	}
	content := edit.header
	if !strings.HasSuffix(edit.header, "\n") && body != "" {
		content += "\n"
	}
	content += body
	source := sourceLocation{kind: sourceFromEdited, tool: edit.tool, name: edit.name, directory: edit.directory, before: tree.Revision, content: []byte(content)}
	preview, err := s.prepare(home, source, edit.tool, now)
	if err != nil {
		return EditPreview{}, err
	}
	preview.Action = "edit"
	preview.Notice = fmt.Sprintf("编辑 %s 用户级 SKILL.md 正文，元数据与资源保留；确认后保留旧包，可从记录恢复。客户端加载需核对。", edit.tool.label())
	return EditPreview{Preview: preview, Before: before, After: body}, nil
}

// EditClose forgets one open draft without touching files.
func (s *Store) EditClose(ticket string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.edits, ticket)
}
