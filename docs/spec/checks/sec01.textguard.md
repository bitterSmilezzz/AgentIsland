# sec01.textguard：不可信自由文本的唯一清洗口（SEC-01，移植 archive text_guard.rs）

> 实现：`go-core/textguard/textguard.go`；用例：`go-core/textguard/textguard_test.go`（5 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/text_guard.rs

来源是 webhook 的 `/notify`·`/event` 通知文本与 `/session` 自报的动作文本——本机任何进程都能投进来；去处是 UI（另有 escapeHtml）、macOS 通知正文、审计/报表导出、终端。**清洗在入口一次做**，下游继承同一份结果；**只剥不转义**（HTML 转义是显示层的事）。

## 判据（`SanitizeText(raw, maxChars)`）

1. **双向覆写拒绝**：任一字符合 U+202A–U+202E 或 U+2066–U+2069 范围内的双向覆写控制符 → 整段返回 `ErrBidirectionalOverride`（`bidirectional_override`，不携带原文）——不是清洗后放行。
2. **控制字符剥除**：C0（保留 `\n` `\t`；含 ESC、`\r`、`\0`、DEL U+007F）、C1（U+0080–U+009F，含单字符 CSI 0x9B）、方向/零宽标记（U+200E/U+200F、bidi、U+FEFF BOM）都剥。**ZWSP U+200B 不剥**（有排版用途、不伪装方向）。
3. **按字符截断**：`maxChars` 数的是 Unicode 字符（中文按字），不是字节；0 预算 → 空串。
4. **字段上限**：`AgentLimit=120`、`MessageLimit=2000`、`DetailLimit=4000`。

## 变异（隔离副本 10/10 被拒）

双向覆写检查删、bidi 范围缩到 202A–E only、C0 不剥、newline 也被剥、C1 不剥、BOM 不剥、ZWSP 被误剥、截断删、预算差一、DEL 不剥。

## 边界（诚实清单）

**没有做**：webhook 入口本身（GW-09 Web 列已定案不做）、`/session` 自报入口、各调用点的接线。本项只移植归档的纯判据；别把「清洗口在了」当成「已接在入口前」。SEC-01 仍 partial。
