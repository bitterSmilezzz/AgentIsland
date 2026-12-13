# not06.updatesemantics 的判据与取舍

2026-12-06 的登记缺口：`CanSkipVersion` / `IsSkippedVersion` / `UpdaterReason` 的签名拒绝映射早就有真用例（`go-core/update/state_test.go`），但 NOT-06 的检查项原本只有两个前端脚本（`not06.update-state` 跑 `scripts/test-update-state.mjs`、`not06.update-panel` 跑真浏览器）。Go 侧这部分只被 `go.core` 的跨子系统全量回归间接跑到 —— 按「事实只声明一次」的口径，那是 AUTO-01 的回归项，不归属 NOT-06，于是本需求的跳过语义与签名拒绝没有自己的追踪项。

## 需求四条

覆盖需求原文的四条：

1. 版本比较按数字而非字典序（`TestSemverComparisonIsNumericNotLexical`）；
2. 降级与跳过（`TestPromptAndSkipDecisions`、`TestSkipPersistsOnlyTheVersionACheckOffered` —— 只能跳过比当前更新的版本）；
3. 签名校验失败拒绝（`TestUpdaterReasonCollapsesToActionableCategories` 把 signature/verify/minisign 折成「更新包签名校验失败，已拒绝安装」）；
4. 不在用户不知情时重启（`TestInstallAndRestartStayBehindTheirPredecessors`：安装必须在成功检查之后、重启必须在成功安装之后）。

## 未覆盖（如实写明）

网络更新器本身仍未移植（`NoUpdaterReason` 报「更新服务未接入本构建」），所以「清单资产名与端点一致」仍无主体可验，那条仍是待决项（`docs/spec/待决项对照.md` 第五节）。本项只证明状态机与拒绝分类正确，不证明能从网络拿到清单。

## command_env 只作变体标记

`go-core/update/state_test.go` 已由 `go.core` 的全量回归声明，注册表要求一个测试文件只归一个检查项，带 `command_env` 的变体是唯一合法的共用口子（与 `not05.notifier`、`not02.latencyconsistency` 同一形态）。变体让 NOT-06 有归属自己的追踪项，同时不把该文件从全量回归里摘掉。

## 变异验证

隔离副本，只算能编译并命中具体断言的：

- 把 `CanSkipVersion` 的 less-than 取反 → `TestPromptAndSkipDecisions` 报「an older version cannot be skipped」、`TestSkipPersistsOnlyTheVersionACheckOffered` 报「只能跳过高于当前版本的更新」；
- 把 `UpdaterReason` 的 signature 分支改名 → `TestUpdaterReasonCollapsesToActionableCategories` 报出 signature mismatch 仍被归到「更新失败，请稍后重试」而不是「更新包签名校验失败，已拒绝安装」。

另两次试作的变异只换来编译失败（`currentVersion` 未使用、`fmt` 未导入），不计入证据。

## 陈旧跳过（2026-12-13 补）

skip 存的是一个版本号而不是开关，所以「跳过了 0.0.380、升到 0.0.381 之后又被提供 0.0.380」要判两种都错：

- 不该提示 —— 它不再更新；
- 也不该算「被跳过」 —— skip 只意味着「在我越过它之前别提示」。

既有 `TestPromptAndSkipDecisions` 覆盖了常规情形，但没有这一格。去掉 `IsSkippedVersion` 里的 `CanSkipVersion` 前提后，只有新用例变红。

同时补一条「skip 是版本不是阈值」：目标比被跳过的版本更新时必须照常提示。这条有用例才测得出来 —— 把 `skippedVersion.equal(targetVersion)` 改成 `!targetVersion.less(skippedVersion)`（把版本号读成阈值）后，新用例与既有 `TestPromptAndSkipDecisions` 一起变红。

**注意方向**：先写成了 `!skippedVersion.less(targetVersion)`，那是「目标不新于跳过版本」，与 `equal` 在 0.0.382 与 0.0.380 上给同一答案，属等价变异 —— 改对方向才成为证据。
