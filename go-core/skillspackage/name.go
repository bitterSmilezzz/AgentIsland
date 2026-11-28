package skillspackage

import (
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const maxMetadata = 64 * 1024

// packageName reads the frontmatter name the way the Rust build does: one
// YAML document with a string name, a non-empty description, and a safe
// directory name.
func packageName(tree *Tree) (string, error) {
	node, ok := tree.Nodes["SKILL.md"]
	if !ok || !node.present {
		return "", errors.New("技能目录根部需要 SKILL.md")
	}
	text := string(node.bytes)
	if !utf8.ValidString(text) {
		return "", errors.New("SKILL.md 不是 UTF-8")
	}
	text = strings.TrimPrefix(text, "\ufeff")
	lines := splitLines(text)
	if len(lines) == 0 {
		return "", errors.New("SKILL.md 缺少 frontmatter")
	}
	if trimSpaceEnd(lines[0]) != "---" {
		return "", errors.New("SKILL.md 缺少 frontmatter")
	}
	start := len(lines[0])
	end := start
	closed := false
	for _, line := range lines[1:] {
		if trimmed := trimSpaceEnd(line); trimmed == "---" || trimmed == "..." {
			closed = true
			break
		}
		end += len(line)
		if end-start > maxMetadata {
			return "", errors.New("技能元数据超过 64 KiB，请精简说明；正文不受此限制")
		}
	}
	if !closed {
		return "", errors.New("SKILL.md 元数据缺少结束标记")
	}
	return parseMetadata(text[start:end])
}

func parseMetadata(text string) (string, error) {
	decoder := yaml.NewDecoder(strings.NewReader(text))
	var fields map[string]interface{}
	if err := decoder.Decode(&fields); err != nil {
		return "", metadataError()
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return "", metadataError()
	}
	if fields == nil {
		return "", errors.New("技能元数据需要键值映射")
	}
	name, ok := fields["name"].(string)
	if !ok {
		return "", errors.New("技能名称需要字符串")
	}
	description, ok := fields["description"].(string)
	if !ok {
		return "", errors.New("技能说明需要字符串")
	}
	if strings.TrimSpace(description) == "" {
		return "", errors.New("技能说明不能为空")
	}
	if !safeName(name) {
		return "", errors.New("技能名称需为 1–64 位小写字母、数字及单连字符")
	}
	return name, nil
}

func metadataError() error {
	return errors.New("技能元数据 YAML 不合法、字段重复或超出解析限额，请检查 SKILL.md")
}

func splitLines(text string) []string {
	var lines []string
	for len(text) > 0 {
		index := strings.IndexByte(text, '\n')
		if index < 0 {
			lines = append(lines, text)
			break
		}
		lines = append(lines, text[:index+1])
		text = text[index+1:]
	}
	return lines
}

func trimSpaceEnd(line string) string {
	return strings.TrimRightFunc(line, unicode.IsSpace)
}

// splitBody returns the frontmatter (including its closing line) and the
// editable body that follows it.
func splitBody(content string) (string, string, error) {
	offset := 0
	if strings.HasPrefix(content, "\ufeff") {
		offset = 3
	}
	lines := splitLines(content[offset:])
	if len(lines) == 0 || trimSpaceEnd(lines[0]) != "---" {
		return "", "", errors.New("技能元数据缺失")
	}
	end := offset + len(lines[0])
	for _, line := range lines[1:] {
		end += len(line)
		if trimmed := trimSpaceEnd(line); trimmed == "---" || trimmed == "..." {
			return content[:end], content[end:], nil
		}
	}
	return "", "", errors.New("SKILL.md 元数据缺少结束标记")
}
