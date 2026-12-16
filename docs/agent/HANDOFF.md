# 交接说明（Hand-off）· 2026-12-06

> **给下一个 Agent**：这份文件回答「我该从哪里开始、现在处于什么状态、哪些坑别踩、哪些事等用户拍板」。
> 与它配套的还有：[`AGENTS.md`](../../AGENTS.md)（工作约定，Agent 无关）、
> [`CONTEXT.md`](../../CONTEXT.md)（领域口径）、[`docs/README.md`](../README.md)（文档地图）、
> [`docs/需求.md`](../需求.md)（要做什么）、[`docs/需求状态.md`](../需求状态.md)（做到哪了）。
>
> 上一版交接（2508 行，含 Rust 时代发版脚本、updater、隔离 VM 流程）已归档到
> [`HANDOFF-archive-through-2026-12-02.md`](HANDOFF-archive-through-2026-12-02.md)，**没有删除**。
> 那些流程属于 Rust 版工具链，Go 主线不再使用；只在需要查历史决策或旧踩坑时才翻它。

## 0. 三分钟结论

| 项 | 现状 |
| :--- | :--- |
| 主线 | **Go**（[ADR 0046](../adr/0046-go-rewrite-migration.md)）；Rust/Tauri 已归档到分支 `archive/rust-final-2026-11-29` |
| 最近的改动 | **已全部推送**：远端 HEAD 是 `3b87ddab`，`origin/main..HEAD` 为 0。2026-12-13 这一轮集中在「门禁看似守住、实际没守住」这一类，连挖五层：① `gw02.readbounds` 声明了五条用例但 `-run` 一条都不在其中（BUG-108，已将规则改为「必须选中每一条」，并修二十五项）；② 命令根本没跑到声明的测试包（BUG-110，gw13.bill 与 gw15.cache 共十四条用例从未执行）；③ 九条 go 门禁没带 `-count=1`，输出 `(cached)` 也被当成这一轮跑过（BUG-111）；④ 二十二处「golden 缺失即 Skip」让删掉已入库的 golden 就能让二十个检查项变绿（BUG-113）；⑤ 日志账本的撕裂末行会让整本读不出来——一个被杀的进程能藏掉它之前的每一条记录（BUG-114）。另外统一了两处台账矛盾（GW-15 旧描述、SEC-01 密钥三处边界）与两条误归节的决策项（TASK-01、SUP-02，已补侯选方案）。每处改动都带可编译变异。 |
| 版本 | `VERSION` = `0.1.0`，已于 2026-11-29 发布。 |
| 远端与本机回执 | 远端最新 [run 49059812643](https://github.com/bitterSmilezzz/AgentIsland/actions/runs/49059812643) （`3b87ddab`）**三平台全部 success**（macOS / Windows / Linux 核心库）。本机同一提交 `ci` 310/310、`failed_or_blocked` 为空、源码指线前后一致。**两项未修的远端偶发已如实记录**：BUG-106（`pkg01.dist`）6 次 1 次；BUG-109（`automation.runner`）同一提交重跑即过。两者均为 open，根因未定位，不当偶发放过。 |
<!-- generated:handoff-counters:begin -->
| 需求 | 45 条，已完成 7、部分完成 38、未开始 0。 |
| 检查项 | 347 条。`fast` 321、`ci` 341。 |
| 未修 bug | 共 138 条登记，未修 6 条：BUG-020（需与宿主 build 匹配的 macOS 来宾）；BUG-038（Windows 阶段延期）；BUG-040（Windows 阶段延期）；BUG-106（pkg01.dist 远端偶发（6 次 1 次，根因未定位））；BUG-109（automation.runner 远端偶发（重跑即过，根因未定位））；BUG-119（registry 已到 900 KB 线上（20…）。 |
<!-- generated:handoff-counters:end -->

> 以下四段是**早期轮次的失败与更正记录**（2026-12 上旬及更早），保留是因为它们各自修正过一次误判；当前状态以表格为准，不要把下面的「曾」「此前」读成现在还成立。

`d30c2e9b` 只更新了交接文档。GitHub 将它的 macOS 作业标为取消，日志及证据包不可用，无法确认取消原因。后续 `b42b94da` 的 macOS 作业通过并保留了证据包。[已取消作业](https://github.com/bitterSmilezzz/AgentIsland/actions/runs/48531102464/job/149098421163)

**本轮新收口的一件事**：`automation.driver` 在 `3baf9e71` 上红过一次，曾被当成 runner 抖动——实际是 `_run` 的 `finally` 用清理步骤覆盖了已算好的测量结论（BUG-070）。回归用抛 `OSError` 的替身把顺序钉住，变异能让本机报出与 CI 逐字相同的断言。这是本轮唯一一次「CI 先红、本机后复现」的缺陷，记录在此以免下次再把它当抖动放过。

`42d85b20` 的 macOS 门禁曾因 `go-core/report/exports_test.go` 缺少登记而失败。`a521fc94` 补齐 `gw08.exportcount` 后通过。后续回归用标准 CSV 读取器发现提示行只有一列，BUG-078 修为六列并保留原有用量行。URL 凭据回归增加了空 userinfo，原先误判为等价的「密码判断恒为真」变异由该用例拒绝。

当前 35 项需求部分完成。受管理任务与定时任务的执行方式是共同阻塞点，见下一节。

## 1. 五分钟上手

```sh
git clone https://github.com/bitterSmilezzz/AgentIsland.git && cd AgentIsland
npm i playwright          # 浏览器 UI 回归需要；缺了门禁会明确失败而不是跳过
bash scripts/verify-framework.sh   # 确认基线是绿的（必须前台跑，见 §7）
```

读的顺序：`AGENTS.md` → `CONTEXT.md` → `docs/需求.md` → `docs/需求状态.md` → `docs/spec/未做项论证.md` →
→ `docs/spec/待决项对照.md`（要拍板的事都在这）→ 动手前跑一次门禁。

## 2. 等用户拍板的三类决策（**最高优先级**）

完整取舍表在 [`docs/spec/待决项对照.md`](../spec/待决项对照.md)，共十一节：
**七节仍「未定」**（第四、五、六、七、八、十、十一节），**两节已定案**（第二节 GW-06 选 B 已实现、第九节 clean 选 A 只清孤儿），**两节属「将来要建时才能定」**（第一节 TASK-12 移动端、第三节 TASK-07 接线时机）。

下面只列最大的两条；其余五条各自卡住一到两项需求，名目与候选方案都已写在对账文档，拍板时直接按节选。这两条一旦定案，能同时解开十来个 partial 需求，所以**不要自己替用户选**。

| 决策 | 卡住的需求 | 选项 | 我的建议（仅供参考，不是拍板） |
| :--- | :--- | :--- | :--- |
| **第四节：受管理运行执行什么** | TASK-02、03、05、08（编排、运行阶段机、runner 监督、密文历史段、真实执行体） | A 维持不执行 / B 通用进程执行体 / C 按 agent 档案启动 CLI / D 接外部 runner | **B**——与 C 共用同一套阶段机、监督、租约与回收，不依赖任何 agent CLI 的参数取证 |
| **第五节：Go 版更新器要不要做、按什么形态** | NOT-06（网络更新器与清单核对） | A 不做 / B 只做清单核对 / C 完整更新器 / D 兼容 Tauri latest.json | **B**——把「清单名、资产名、端点一致」变成离线可验收的判据，不需要签名密钥或网络 |

第一节与第三节属「将来要建时才能定」，上面引言已说明，不再重复。
**第六节是新增的第三条待拍板决策：非账单用途的会话身份**（黏性、意图连续、SEC-02 跨轮还原）——
请注意它的**账单维度早已定案**（ADR 0061：不做，解封条件是桌面壳签发的会话令牌），别把两者混成一条。

### 本轮新发现、尚未立项的一条（建议下一轮处理）

**会话身份**：五个需求（GW-05、GW-08、GW-12、GW-13、SEC-02）都写着「需要可信会话身份」这个前置，
但它从未被写成一条决策，也没有收拢的地方。实际上是**两件事**：

- **账单维度已经定案**：[ADR 0061](../adr/0061-billing-group-key-trust.md) 写明「会话维度：不做，
  在网关没有可信会话身份之前，不用客户端自报的值当账单键」，解封条件也写了——桌面壳签发的会话令牌。
  GW-13 的「会话维度计费不做」和 GW-08 的「会话维度分组」因此**是已定案，不是开放缺口**，
  说明里应当引 ADR 0061，而不是继续写成「前置未定」。
- **非账单用途没有口径**：路由黏性与轮内一致（GW-05/GW-12）、意图连续、SEC-02 跨轮引用，
  这三处用会话身份做什么、信任级别怎么定，ADR 0061 没覆盖（它只管账单键）。
  可用素材：协议层自带会话句柄（Responses 的 `previous_response_id` 与 `conversation`；Messages 没有对应字段），
  账本 `Intent` 结构目前没有会话字段（新增字段须同时进 `Entry` 与 `Reconcile`，见 ledger.go 注释）。

建议：把它立成待决项对照的第六节，选项至少要有「客户端声明但只用于路由不用于计价」与
「桌面壳签发会话令牌」两条。

## 3. 最近两轮（2026-12-05 / 12-06）做了什么

**先看这一节**：上一版交接写于 2026-12-02，之后又有两轮改造，其结论已并入本文各节；下面只列**新增了什么**，
不再重复 12-02 那一轮（它的提交记录保留在 `HANDOFF-archive-through-2026-12-02.md`）。

| 提交 | 内容 |
| :--- | :--- |
| `3e1d93b7` | **Windows ACL 族三平台失败面清零**。真因是提权令牌下默认所有者取自 `TOKEN_OWNER`（`BUILTIN\Administrators`）而非 `TOKEN_USER`。修法：`go-core/plan/config_create_windows.go` / `config_create_posix.go` 让写入端自建安全描述符（所有者=当前用户、受保护 DACL），`atomicWrite`、备份目录与 `runtime.go` 偏好写入统一走该助手，创建后用同一个 `privateACLHandle` 自检。导出 `plan.WriteOwnedFile` / `plan.MkdirOwned` 供夹具使用 |
| `7823be97` / `b4b0f071` | 夹具把写入点改成走 owned 助手；`zz_diag_windows_test.go` 只输出所有者/ACE 类别，**不打印账户标识**（公开仓库 CI 日志） |
| `37372992` | 变异验证与过期口径更正 |
| `d59b4960` | **NOT-01 通知受理 p95**：`go-desktop/internal/uiassets/notify_latency.go`，`notifyExternal` 在解析前起钟、`TaskEvents.Push` 成功后落样本；最近 1000 条窗口、nearest-rank p95，样本少于 20 报未知；负时长丢弃、零时长保留。生产启动 `cmd/agentisland/main.go` 已接线 |
| `bcc6ee53` | **NOT-01 崩溃恢复**：`go-core/events/crash_recovery_test.go`，`TestMain` 让同一测试二进制在环境变量下充当 writer 子进程，入队 5 条并 `FlushPersistence` 后父进程直接 `Kill`，新进程重开账本；断言恢复到 5 条、head 为 `crash-00`、pending 为 4、二次重开仍 5 且 `conflicts` 为 0 |
| `7f46f3d3` | BUG-042 的账本目录从 `t.TempDir()` 改为 `os.MkdirTemp` + `t.Cleanup(os.RemoveAll)`。**结构性改动，不声称已验证修复**：本机任何轮数都不复现该偶发 |
| `4ca2f037` / `8fca519e` | 登记两批原生回执：Linux 核心库两步解封 GW-11 的过期待做；`47601737685`（`7f46f3d3`）三平台 job 全 success、`ci` 186/186 passed、`package` 3/3 passed、`failed_or_blocked` 为空 |

### 上一轮（2026-12-02）的提交，作为背景

| 提交 | 内容 |
| :--- | :--- |
| `73c94f8` | 把「受管理运行执行什么」立成决策（第四节）；同时给过期的 GW-06 条目标注「已定案并实现」 |
| `a62c095` | 14 条占位覆盖说明换成逐项核对过的现状（Rust 归档 registry 的 checks 元数据 ↔ Go 侧 source）；新增第五节更新器决策 |
| `5d9471b` | 纠正意图路由口径：判据在库层、生产路径未接线（此前写成「已实现且非缺口」） |
| `b82758a` | 抽出 `selectDesktopCommand`，补 11 条 argv 分派用例，变异 2/2 变红；登记 `sup01.clidispatch` |
| 本轮末 | **修掉一个真缺陷（BUG-034）**：通知账本在并发入队时可能丢一条事件而 flush 仍报成功。根因是 `saveLedger` 的快照与发布分属两个临界区，两次并发保存可按与快照相反的顺序发布，旧快照最后落地。修复给快照编号、按序发布；新增确定性回归用例与 `not01.ledgerorder` 门禁 |
| `c077e17` | 修正 `task07.gitworktree` 的 `host_os`（纯 Go 包不该只限 darwin） |
| `753c31b` / `ed08c2f` / `106025f` | 检查项范围审计从 20 项降到 0，收窄过宽正则边界 |

## 4. Go 主线最近的回归覆盖

- GW-12 重试禁区现有三条回归：已发部分正文、已发工具 delta、已上报用量。第三条让上游发完整 usage 帧后断流，核对中断记录保留输入 8 与输出 3、备用上游零次、下一请求因预算用尽返回 429。Go overlay 两个反例分别命中「断流后切换成员」与「预算漏计中断用量」。取消路径由 `gw11.serve` 的取消传播用例覆盖。已上报用量只证明网关本地账本口径，不主张上游实际出账。
- TASK-04 新增临时正文定时失效与方案采集界面的渲染测试。界面测试使用 Node 夹具，真实 WebView 与 Claude 客户端另按各自的门禁验收。
- GW-14 新增前端观测面板读数渲染测试。空样本隐藏比率，已测得的零显示 `0.0%`，非有限值显示 `—`。
- TASK-10 新增 MCP 预览及确认写入的桌面桥接测试。六类拒绝与预览阶段均保留目标配置原字节，确认后核对写入回执与备份。`571c4e56` 本机竞态测试连跑十次通过，其远端结果以 §0 所链 run 为准。

## 4.5 README「当前限制」的核实结论（2026-12-09）

> **2026-12-11 复核更正**：下面这张表是 2026-12-09 的读数。同日之后 `3b87cdd8` 把末尾两条合并成一条——
> 那两条各把「受管理运行执行体 / 可信会话身份 / 网络更新器未定案」写了一遍，第二条还带逐版叙事
> （「在本轮产出」），README 纪律要求只写功能与今天仍成立的限制。合并后**条目数由六条变五条**，
> 事实一条没删（三处未定案、定时任务记「未配置执行器」、清单核对已落地而更新器本体未接入）。
> 表里逐条依据仍然成立，只有「六条」这个计数过期。

`README.md` 第 91 行起的「当前限制」逐条对着代码核过，**六条全部准确，没有需要删改的**：

| 条目 | 核实依据 |
| :--- | :--- |
| macOS 唯一交付平台；Windows/Linux 与移动端未交付 | `go-desktop/cmd/agentisland/cli.go` 的命令表只有 `top`/`selftest`/`version` 与内部 hook，没有 `status --json` |
| Web 不做 | `go-core/gateway/` 里没有 `POST /session`、`/notify`、`/event` 的处理器 |
| 用量只能取本机会话记录 | 与 `go-core/annotations` 无关；云端用量本就不可由本地净消耗推导 |
| 档位只改本机 Codex 配置、不验证可用性 | `go-core/provider/apply.go` 写 `model`/`model_provider`/`model_reasoning_effort`；界面声明在 `app/ui/js/models-page.js:51`（「认证仅显示变量名」「手动读取会访问所列地址，不发起生成请求」） |
| 无后台云端同步；邮箱只支持 465 隐式 TLS | `go-core/remote/send.go:152` 明确拒绝端口不是 465 的目标（ADR 0005） |
| 受管理运行执行体已定案（2026-12-16 选 B）；更新器/会话身份仍未定案 | `go-core/taskexec` 通用进程执行体首片已落地；daemon 仅在 `--task-commands` 时启用，不传仍 `schedule.NoExecutor{}` |

> **教训**：我第一次用「不验证账号或模型可用性」这一整句去 grep，零命中，差点判定 README 措辞过期。真正存在的是同一段落的另外两句（「认证仅显示变量名」「不发起生成请求」）。**零命中不等于条目过期**——先找同段落里已知存在的锚点验证搜索范围，再判断。

## 5. 还没查清的外部/取证项

见 [`docs/spec/未做项论证.md`](../spec/未做项论证.md) 的「外部」与「取证」两节，逐条给了依据与解封条件。要点：

- **GW-07 会话重定位**：本机 `~/.claude/sessions` 为空、无 `projects` 目录，装了 Claude Code 但从未产生会话。
- **GW-07 / GW-16 订阅登录共享**：需用户在自己机器登录该订阅，且要先有授权界面与影响预览的设计决策。
- **GW-11 真实上游端到端**需要真实上游凭据。Windows DPAPI 属于延期事项。
- **NOT-02 异步 DSN 退信**：本构建明确收不到（`go-core/remote/notifier.go` 注释自陈），需常驻 DSN 接收端。
- **GW-14 真实通知通道端到端**：本机无任何通道凭据；SMTP 只支持 465 隐式 TLS（ADR 0005，有意收窄）。

## 6. 环境前置与已复验缺陷

| 项 | 现状 | 缺了会怎样 |
| :--- | :--- | :--- |
| macOS CI runner | 免费额度下 `macos-latest` 排队上限约 15 分钟 | 排队超过上限的 macOS job 会以 `runner: ""`、0 个步骤被取消，整份回执记为 `failure`——**这不是代码失败**（同批 Windows/Linux 通常 success）。`concurrency` 已按 SHA 分组、`cancel-in-progress: true`，不同提交互不取消；仓库侧没有 `timeout-minutes` 可调，改不了这个上限。要拿某提交的回执，`gh workflow run build.yml --ref main` 触发一次，并取消同 SHA 的 push 运行避免争用 |
| `playwright` | `npm i playwright` + `npx playwright install chromium`（两条都要，前者只装 JS 包） | **2026-12-10 核准确的数字**：registry 里 16 个 `browser-check.mjs` 检查项在本机逐条实跑，`ok=16 blocked=0 other_failing=0`。此前「22 项一律 `blocked (exit 3)`」的记录作废——那是 JS 包在、浏览器二进制不在的状态。**`go-desktop` 侧那 8 个浏览器回归不是「默认 Skip、要手工传变量」**：检查项 `task08.go_desktop` 自己通过 `scripts/test-go-desktop.py` 设 `AGENTISLAND_GO_BROWSER_CHECK`，所以门禁里本来就会跑。直接跑 `go -C go-desktop test ./...` 会看到 9 个 Skip，那是**没有经过门禁**的调用方式，不是门禁缺口。经门禁（`task08.go_desktop`）实测只剩 **1 个 Skip**：`TestEnumerateReadsDisplaysAndToolWindows`，原因是桌面会话锁定（`macOS session is locked; CoreGraphics reports no active displays`）。一次解锁会话的单项回执为 `displays=1 windows=1 warnings=0`。最近一次复跑时会话已锁定，该用例跳过。多屏、无刘海、不同缩放和原生焦点仍需逐项验收。 |
| 隔离 VM | 来宾 macOS 27.0.1，宿主 27.2.1 | **BUG-020**：原生 VM 验收阻塞；不得放宽 `require_matching_builds`。解封要用户在来宾装系统更新（需管理员密码），用户操作 |
| Rust 夹具再生 | 可通过 `gh workflow run build.yml --ref archive/rust-final-2026-11-29` 触发。 | **BUG-029 已关闭**。归档 `9522ebe` 的 `gateway.goparity` 重新生成十份夹具并逐字节比对通过。主线 `4654725e` 的十份夹具与归档相同。归档整轮因其他检查失败。[运行 47624483489](https://github.com/bitterSmilezzz/AgentIsland/actions/runs/47624483489) |
| Windows 原生运行 | 当前范围外 | BUG-038、BUG-040 保留未修。Windows 恢复纳入范围后，再做原生运行与所有者信任边界验收。 |
| Claude 订阅 | 未配置 | `client` profile 始终 blocked（`task04.claudeplanclient`）——这是「未验证」，不是「通过」 |

**BUG-042 已关闭**。取消用例由上游传输入场触发取消，同步等 handler 完成并核对账本后清理。本机竞态模式连续 100 轮通过，断开上下文传播的反例命中断言。同一份用例在 `eb6ee069` 和 `4654725e` 上两次原生三平台通过。历史失败保留在需求状态中。[初验](https://github.com/bitterSmilezzz/AgentIsland/actions/runs/47623001866) · [复验](https://github.com/bitterSmilezzz/AgentIsland/actions/runs/47624948008)

三条 planned 需求（NOT-03 运营商短信、NOT-04 手机推送、TASK-09 多机云执行）都需要外部环境。

## 7. 硬边界（别碰）

- **门禁必须前台跑**：`bash scripts/verify-framework.sh`。用 `nohup … &` 放后台会让非交互 shell 把 SIGINT 设为
  SIG_IGN 并继承给子进程，`automation.runner` / `automation.driver` 会假红。
- **运行门禁期间不要改受跟踪文件**。
- **脱敏扫描先于 commit**：`scripts/scan-secrets.sh`；`cred_prefix` / `private_key` 两类绝对零命中，不许进 baseline、不许 `nosec`。
- **登记规则**（`scripts/automation/registry.json`）：一个测试文件只能归一个检查项；带 `command_env` 的检查项是唯一合法的共用口子；
  覆盖说明里引用源码要写**仓库相对路径**；「待做：」后只列短名；每个检查项都要被某个 profile 触达。
- **改 `requirements[].checks` 后必须同时跑** `render-matrix.py --write` 与 `render-status.py --write`，漏一个门禁报漂移。
- **三道登记门禁的分工已实测（2026-12-10，都用隔离副本做变异验证）**：  `test-undone-coverage.py` 拦「覆盖说明里的待做名目在论证表里找不到」——塞一个假名目进去立刻报红并点名；  `test-coverage-claims.py` 拦「覆盖说明引用了不存在的检查项」——写一个 `sup99.doesnotexist` 立刻报红；  **但它不拦「note 写 done 却没有检查项」**，那一条由 `render-status.py` 的状态机与 `test-test-registry.py` 分别拦下（前者报三条自相矛盾，后者整轮 ERROR）。  所以改登记后看到 `test-coverage-claims.py` 绿不等于登记自洽，必须把 `render-status.py` 与 `test-test-registry.py` 也跑过。
- **另外两道校验器也实测过能拒错（2026-12-10，同样用隔离副本）**：`test-check-selection.py` 在把某检查项的 `-run` 换成选不中任何用例的名字后报红，并点名该检查项与那个正则；`test-docs-index.py` 在往 `docs/spec/` 塞一个未进索引的文档后报红，并点名 not indexed 的文件。这两道与上面三道合起来，登记、选择、文档三类校验都有「能红」的证据，不是只跑绿。
- **用户真实状态只读**：不要把探测/合成事件投进用户正在运行的应用；验证走隔离实例或临时 fixture。
- **「零引用」不等于「未接线」——三次实测都栽在这里**（2026-12-11）：
  ① 我用 grep 查 `catalog_id` 落在哪个包，查错了包就断言「会被静默丢弃」，实际 `CodexProfile` 早有该字段；
  ② 我按测试函数名 grep multipart 用例，零命中就断言「三族零覆盖」，实际 `multipart_test.go` 有六条，
     其中 `TestEndpointMultipartAliasKeepsBoundaryConsistent` 断言的正是我以为没人验的那件事——
     用例是经 `multipartReq(t, path, …)` 构造的，**路径是参数不是字面量**，按字面量搜必然漏；
  ③ 我按「导出的函数在其它生产文件里出现几次」算出一份 117 项的孤儿清单，抽查 6 项却全部有真实生产引用
     （`UpdaterReason` 8 处、`EstimateTokens` 3 处…）——我的边界正则漏了带接收者的方法与同文件内引用。
  可靠的做法不是统计文本，而是：查**调用链的入口**（谁在 `main`/handler/命令表里注册它），
  或直接跑一条端到端用例看行为是否变化。文本零命中只说明那个词没出现。
- **不要替用户拍板**：问卷超时选中的自动项只是建议，不是批准；`update_goal` 的 blocked 也要三轮同一阻塞才算数。
- **发版**：`bash scripts/package-app.sh` 出 `.app`，`scripts/package-dist.sh` 出 zip/DMG；版本号四处一致
  （`VERSION`、`go-desktop/internal/version/version.go`、CHANGELOG 首条、README 版本行）由 `scripts/check-version.py` 校验。

## 8. 本会话踩过的坑（**别重复**）

1. **「grep 不到调用方」只能证明那个函数没被调用**，不能推出它所属能力整体未生效。我据此差点写成
   「条件规则未接线」，实际是 `s.router.Resolve` 在消费 `Conditions`——差点写出一个错误结论。
2. **库层有判据 ≠ 生产路径已接线**：意图路由与 Sticky 的判据齐全、用例齐全，但 `gateway.Route(` 非测试零命中。
   看到「已有实现」的说法，要去查生产调用方，而不是查定义。
3. **决策文档不会随实现自动回写**：GW-06 在 12:34 被写成「必须先定」，15:17 实现已落地，文档还是「待定」——
   3 小时后就会误导接手者。实现落地时必须回写决策文档。
4. **「缺口写着『没跑过真实二进制』时，先看更基础的纯逻辑层有没有被断言过**——本次那层才是真正零覆盖的部分。
5. **变异必须可编译且报出具体断言**：`build failed` 不算变红；预算类测试挂死不算失败，要带超时。
6. **Python heredoc 里的 `\n` 会被外层 JS 模板吃成真实换行**；改用 `tools.write` 落脚本文件。
7. **`tools.write` 拒绝覆盖本会话未读过的已存在文件**：提交信息写到全新文件名，否则会用旧信息提交并推送。
8. **表格中间插段落会把 Markdown 表格截断成两个**——说明文字要放在表后。
9. **插入锚点要唯一**：`| TASK-07 |` 在两张表里都出现，按它插入会插错表；改用小节标题定位表尾。
15. **「已实现」不等于「已接线」**：`Queue.ClosePersistence` 一直存在、一直有测试，但生产入口从没调用过它——全仓唯一调用者全是测试文件，于是正常退出根本没有有界保存（BUG-088）。判据不是读函数存不存在，而是查**调用点**：`grep` 生产代码里谁调它。接线缺陷的形态是「什么都没注册」，所以回归必须断言构造出来的 `application.Options.OnShutdown` 非空并执行它，只测 helper 会在 main 没接线时照样全绿。

16. **退出钩子里不能无界等待**：Wails 的 `OnShutdown` 在主线程上运行（darwin 经 AppKit `applicationShouldTerminate:` → `cleanup()` → `InvokeSync`），关闭流程会等它返回。无界 flush 会让应用拒绝退出，比丢掉最后一个快照更糟，所以必须带上限（本条实现用 2 秒）。同时 `os.Exit` 不执行 `defer`——`app.Run()` 返回错误那条分支要显式调用关闭，写成 defer 等于没接。

12. **区分重复校验与恢复后的状态约束**：`readLedger` 早已校验身份列表和待处理列表各自的长度。两者合并后仍可超限，旧恢复路径会接受这份账本，确认后保存一份下次读不了的文件（BUG-087）。读取时校验并集，恢复阶段再核对内存边界。
11. **覆盖率 0.0% 先当作测量误差**：单包测量看不到别的包对它的调用。`config.PriceTable`／`PriceHistoryTable` 单独跑是 0.0%，把 `cmd/agentisland-core` 与之一同测量即 100%。判「真缺口」的条件是生产调用点存在，且**调用它的那个包的测试**与它同测后仍为 0.0%；同时分清死代码——`layoutstore.emptyHash` 与 `gateway/server.responseStarted` 全仓无调用点，给它们补测试只会造出假覆盖。
10. **不要用关键词扫描代替逐条核实**：Rust 与 Go 的检查项 id 差集会严重高估缺口（TASK-08 的 15 个「Rust 独有」id
    实际全部已实现，只是门禁粒度不同）。
11. **门禁偶发红先查根因，不要重跑当通过**：本轮完整门禁首轮红在 `TestNotifyLedgerHandlesConcurrentEnqueues`，
    单独重跑 5 次全绿——那不是噪声，是并发丢事件的真缺陷（BUG-034）。重跑通过只说明这次没撞上。
12. **测试里自己别造死锁**：用 `sync.Once` 做「只阻塞第一次」会把第二个调用者也卡住（`Once.Do` 等前一个完成），
    要用原子计数。

13. **用例通过不等于断言被执行**：同一份代码里可以有两条链（`Resolver.Resolve` 走 `resolve.go`、`RouteWithMode` 走 `conditions.go`），
    把用例写在没被实现路径调用的那条上，变异被测实现时用例照样绿。本轮「首规则」与「已上报用量」各踩一次。
    判据是**跑变异**：改被测代码那一行必须让用例红；只跑用例本身说明不了它守着什么。
14. **断言权限位前先判平台**：Windows 的 `FileMode` 只承载只读属性、没有 group/other 位，`Perm()&0o077` 在那边恒假。
    本轮我为产出导出写的用例就因此在 Windows 原生套件里失败（BUG-051）。凡是断言 0o077/0o700 的用例，
    都要像 `redactstore` 与 `artifact_export` 那样先加 `runtime.GOOS != "windows"` 守卫。

15. **overlay 变异的键必须是真实路径，写错了会静默不生效**：`-overlay` 的 JSON 里 `Replace` 的键要能与编译器看到的文件路径对上。
    用占位符/未展开的路径当键时，overlay **不报错也不生效**，测试照旧跑原文件——于是变异「SURVIVED」，看起来像「断言没守住」，实际是「变异没打上」。
    2026-12-13 踩过一次：三条排序变异连续 SURVIVED，换成 `Path.resolve()` 后才全部被拒。
    判据：变异后**先确认目标文件真的变了**（或确认改动命中），再看红不红；连「编译失败」都要排除，那同样不是证据。

完整踩坑史见 [`pitfalls-history.md`](pitfalls-history.md)；本会话新增的部分已并入上一节。

## 9. 关键文件地图

| 文件 | 作用 |
| :--- | :--- |
| `scripts/automation/registry.json` | 需求、检查项、profile、bug 的**唯一登记处**（`docs/需求状态.md` 是生成物） |
| `docs/需求状态.md` | 生成物：做到哪了 + 未修 bug 表 |
| `docs/spec/未做项论证.md` | 每个待做的**卡什么、依据、解封条件**（四类阻塞） |
| `docs/spec/待决项对照.md` | 待拍板的取舍表，共十一节：七节未定（四/五/六/七/八/十/十一）、两节已定案（GW-06、clean）、两节将来建时再定（TASK-12、TASK-07） |
| `docs/spec/检查项范围审计.md` | 检查项与测试文件是否对齐 |
| `docs/adr/README.md` | ADR 索引（含 0046 迁移、0061 账单分组键信任） |
| `docs/workbench/implementation/` | 46 篇实施方案（Rust 时代设计，部分尚未移植） |

## 10. 接手顺序

1. 先对齐工作树提交与 CI 回执，再根据 `scripts/automation/registry.json` 与 [需求状态](../需求状态.md) 选择当前切片。
2. 受管理运行需要先定执行体和授权边界，其后推进 TASK-02、TASK-03、TASK-05、TASK-08。更新器形态与非账单会话身份各有独立的待决条件。[待决项对照](../spec/待决项对照.md)
3. BUG-020 的原生 VM 验收需要与宿主 build 一致的来宾。BUG-038 需要 Windows 桌面原生验收，BUG-040 的外部所有者信任范围需先定。
4. 无需额外前置的工作仍可从生产入口推进。已有覆盖说明与实际执行范围不一致时，使用隔离夹具验证正常路径和拒绝分支，再更新登记。
