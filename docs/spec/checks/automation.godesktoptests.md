# automation.godesktoptests

## 判据与证据（自 registry source 迁入）

桌面壳的 Go 测试此前没有任何一条全量门禁：registry 里 13 个 go-desktop 检查项都是 -run 收窄到个别用例，layoutnative 与 internal/selftest 两个含测试文件的包从未被任何检查项点名。结果是几十个已提交的测试文件写了但从未在门禁里执行过——这与我此前几轮「补了用例就以为被守住」的假设直接冲突。 本项跑 go -C go-desktop test -count=1 ./...，即桌面壳全部包的全部用例。它不声明 test_files（它覆盖整棵树而不是单个文件），与 go.core 覆盖核心库同一形态。 已核实的本机基线：go -C go-desktop test -count=1 ./... 全部包 ok（cmd/agentisland、internal/engine、internal/layoutnative、internal/selftest、internal/uiassets；internal/version 无测试文件）。 代价：这条会跑整棵树，比其他窄项慢（本机约 4 秒余，含一次链接）。它抓的是「测试文件存在但没人跑」这类缺口，与逐项窄门禁互补而不是替代。 未做：Rust 时代的桌面壳测试已随 ADR 0046 归档；浏览器层回归仍走 browser profile，不在本项。 2026-12-08 缺浏览器运行时时，Go 侧的浏览器回归曾被记为失败而不是无法验证：browser-check.mjs 以退出码 3 表达「装不上运行时」，而调用点把非零一律 t.Fatalf。同一台机器于是出现 16 项 blocked、6 项 failed。新增 browserBlocked 助手把退出码 3 转成显式跳过并保留其余退出码为失败；五个直接 import playwright 的脚本改为前置校验并 exit 3。本机复跑后那五项从 failed 变为 blocked。
- 本项是全量套件而不是单点判据，没有可摘的单一守卫；它的证据是 -C go-desktop test ./... 覆盖 57 个测试文件且全绿，逐项变异由各自的检查项负责。此处不重复登记变异。

## 摘要

桌面壳全量 Go 测试门禁：go -C go-desktop test -count=1 ./... 跑全部包全部用例（含 layoutnative、internal/selftest 等窄项未点名的包），不声明 test_files；不替代逐个窄门禁，浏览器回归另走 browser profile。缺浏览器运行时时 browser-check 退出 3 由 browserBlocked 转显式 blocked，其余非零仍为失败。
