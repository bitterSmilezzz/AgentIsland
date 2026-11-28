package gateway

import (
	"os"
	"strings"
	"testing"
)

// The compatibility matrix is declared once, in lookup(). The document is only
// its rendering, so every cell it prints must equal what the code returns.
//
// Two failure modes this test exists for: the document drifting away from the
// code, and a cell the code reports as unknown being written as supported.
// The second one is the dangerous one — a caller would then write code against
// a support that was never verified and fail silently.
func TestProtocolMatrixDocumentMatchesCode(t *testing.T) {
	const path = "../../docs/spec/协议兼容矩阵.md"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取矩阵文档失败：%v", err)
	}
	document := string(raw)
	if !strings.Contains(document, "go-core/gateway/protocol.go") {
		t.Fatalf("矩阵文档没有指向唯一声明处 go-core/gateway/protocol.go")
	}

	protocols := map[string]Protocol{
		"Chat": ProtocolChat, "Responses": ProtocolResponses,
		"Messages": ProtocolMessages, "Gemini": ProtocolGemini,
	}
	capabilities := map[string]Capability{
		"流式": CapabilityStreaming, "tools": CapabilityTools, "reasoning": CapabilityReasoning,
		"usage": CapabilityUsage, "cancel": CapabilityCancel,
	}
	words := map[string]Support{
		"支持": SupportSupported, "不支持": SupportUnsupported, "未知": SupportUnknown,
	}

	rows := parseMatrixRows(document)
	columns, ok := rows["协议"]
	if !ok {
		t.Fatalf("矩阵文档没有表头行")
	}
	if len(columns) != len(capabilities)+1 {
		t.Fatalf("矩阵表头有 %d 列，应为 %d 列（协议 + 五能力）", len(columns), len(capabilities)+1)
	}
	order := make([]Capability, 0, len(capabilities))
	for index, name := range columns[1:] {
		capability, ok := capabilities[name]
		if !ok {
			t.Fatalf("矩阵表头第 %d 列是未知能力 %q", index+1, name)
		}
		order = append(order, capability)
	}

	documented := map[string]Support{}
	for name, cells := range rows {
		protocol, ok := protocols[name]
		if !ok {
			continue
		}
		if len(cells) != len(order)+1 {
			t.Fatalf("%s 行有 %d 列，应为 %d 列", name, len(cells), len(order)+1)
		}
		for index, cell := range cells[1:] {
			word := strings.TrimSpace(strings.ReplaceAll(cell, "**", ""))
			support, ok := words[word]
			if !ok {
				t.Fatalf("%s/%s：未知的状态词 %q", name, order[index], word)
			}
			documented[string(protocol)+"/"+string(order[index])] = support
		}
	}

	if len(documented) != len(protocols)*len(capabilities) {
		t.Fatalf("文档矩阵只有 %d 格，应为 %d 格（四协议 × 五能力）", len(documented), len(protocols)*len(capabilities))
	}
	for _, row := range Matrix() {
		key := string(row.Protocol) + "/" + string(row.Capability)
		want, ok := documented[key]
		if !ok {
			t.Fatalf("文档矩阵缺少 %s 这一格", key)
		}
		if want != row.Support {
			t.Fatalf("%s：文档写 %s，代码是 %s", key, want, row.Support)
		}
	}
}

// parseMatrixRows turns the markdown table into a row name → cells map. The
// row name is the first cell with the emphasis and padding removed.
func parseMatrixRows(document string) map[string][]string {
	rows := map[string][]string{}
	for _, line := range strings.Split(document, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for index := range cells {
			cells[index] = strings.TrimSpace(cells[index])
		}
		name := strings.Trim(cells[0], "`* ")
		if name == "" {
			continue
		}
		rows[name] = cells
	}
	return rows
}
