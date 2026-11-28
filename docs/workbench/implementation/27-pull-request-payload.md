# 合并请求载荷

对应 TASK-07 的「PR / 其他 Git 服务」。前面几片已能回答：分支建好没有、改动是什么、推到远端没有、
远端属于哪类托管。这一片把它们拼成**一份可交给托管服务的载荷**（标题 / 正文 / base / head），
但**不发网络请求**——发请求要凭据，凭据不进这个模块。

## 四种情况拒绝而不生成

| 情况 | 为什么必须拒绝 |
| --- | --- |
| head 没推到远端 | PR 的 head 是远端分支；本地有远端没有，托管服务只回 404，调用方会把 404 读成「仓库配错了」 |
| 远端是本地路径 | 裸仓库没有 PR 概念，硬造载荷会让人以为推送成功了 |
| 没有改动 | 空 PR 是噪音 |
| 正文超限 | 托管服务会截断，截断后的正文看着像完整描述 |

标题是唯一允许截断的字段：标题栏就那点宽度，且截断不会让人误判改动范围。
这条与 [25 分支改动摘要](25-branch-change-summary.md) 是同一条纪律的两个落点。

## 写时发现的一个真 bug

夹具用 `url.<base>.insteadOf` 造了一个「地址写 https、实际落本地裸仓库」的远端，
结果载荷生成报 `RemoteNotHosted`——因为 `git remote get-url` **会应用 insteadOf 重写**，
把配置里的托管地址换成了 `file://` 本地路径。

要判的是**配置里写的那个地址**，所以改用 `git config --get remote.<name>.url`。
这个 bug 只有在「配置地址与实际地址不一致」时才显形，而真实世界里 insteadOf / 镜像 / 代理重写都很常见。

## 变异

| 变异 | 结果 |
| --- | --- |
| 不查 head 已推送 | 未推送用例失败 |
| 本地远端也照造 | 本地远端用例失败 |
| base == head 也放行 | 参数校验用例失败 |
| 正文超限只截断 | `an_overlong_body_is_refused_rather_than_truncated` 失败 |

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml worktree_pull_request` → **9 passed / 0 failed**；
全量 1733 passed / 0 failed / 17 ignored。
