# task06.reviewquality：审查内容质量度量（TASK-06 第二片）

> 实现：`go-core/reviewquality/reviewquality.go`；用例：`go-core/reviewquality/reviewquality_test.go`（6 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/review_quality.rs

闭环机制已由 `task06.reviewloop` 门禁。本项补的是「什么样的审查结论才算数」——此前的答案是：一个漏审关键文件、或列了阻断项却给 pass 的报告，与认真审过的报告长得一模一样。

## 判据（`Assess(report, keyFiles, changedSinceReview)`）

1. **独立性**：`Reviewer == Author` 或 `ReviewerModel == Author` → `not_independent`（同模型也算同一作者）。
2. **覆盖度**：`keyFiles` 里每一个都必须出现在 `CoveredFiles`；漏一个 → `coverage_incomplete`（报告不完整 ≠ 没问题）。
3. **重审覆盖**：`changedSinceReview` 里每一个都必须被这次审阅覆盖；缺 → `stale_coverage`（旧结论覆盖旧内容，不能顺延）。
4. **结论与发现自洽**：有 `blocking` finding 而 `verdict == pass` → `verdict_contradicts_findings`。

检查顺序：独立性 → 关键文件覆盖 → 重审覆盖 → 结论自洽。

## `VerdictCeiling(findings)`

无发现或只有 hint → `pass`；有 suggestion 或 blocking → `revise`（取最严重的一条）。

## 变异（隔离副本 10/10 被拒）

同模型不查、独立性不查、关键覆盖不查、重审覆盖不查、自洽不查、suggestion 顶 pass、blocking 顶 pass、covered 恒真、hasBlocking 恒假、hint 也顶 revise。

## 边界（诚实清单）

**没有做**：真实审查 driver 与授权验证器（当前为 deterministic-mock，受 `trusted_authorization_policy_unconfigured` 拦住，属 ADR 0040 的授权边界）、真实 AI 审查的执行。本项只移植归档的纯判据；TASK-06 仍为 partial。
