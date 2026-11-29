# 跨平台工作台改造 — 总览

> 本目录记录 AgentIsland 从「macOS 灵动岛监控器」扩展为「跨平台轻量工作台」的
> **现状、目标、方案与计划**。它是这一轮改造的入口文档，不是逐版变更日志——
> 逐版记录一律进 [CHANGELOG.md](../../CHANGELOG.md)。

## 当前文档与历史资料入口

**统一总方案 v2（2026-11-29，当前主入口）：** [AgentIsland 统一总方案](unified-master-plan.md)——三份独立审查后重写：§1 一张总表闭合「需求→域→组→页→包→批次」；三个能力域 + 三个横切；9 个名词（避开 CONTEXT 已占用的 Agent Profile / tasks::Run）；6 组、12→15 个 page key；按导入路径四层；资源/延迟/并发预算（含脱敏热路径与账本持久性修正）；B0.5 需求登记 + B1 可开工范围 + 7 个批次与门禁。它取代 [26 号](26-product-master-plan.md) 的定位与架构章节（品质与动效仍有效）。

**技术栈迁移（2026-11-19 起）：** Rust 弊端复盘见 [rust-stack-retrospective](../agent/rust-stack-retrospective.md)，决定见 [ADR 0046](../adr/0046-go-rewrite-migration.md)，框架与能力缺口调研见 [Go 框架调研](go-migration-research.md)、[Wails 原型实测](go-migration-spike.md)、[Go 排期快照](go-schedule-snapshot-parity.md)、[Go 排期写入](go-schedule-write.md)与[Go 常驻循环](go-schedule-resident.md)与[Go 桌面外壳](go-desktop-shell.md)。

**中转整合主计划（2026-11-29）：** [中转「大一统」模块：全功能解构、去重与整体大计划](gateway-integrated-master-plan.md)——Magpie（40+ 客户端适配）、New API（四协议/多租户/计费）与 Todos（Chief 编排/双门禁/机器与调度）逐项目全量解构、跨项目去重（167+49−62=154 项）、Gateway Hub 模块设计、**统一信息架构**（11 个核心名词单一归属、6 组导航且 page key 零破坏、模型四视图同源）、可行性评估与 8 阶段主计划（M1-M8）。

**出站脱敏（2026-11-29）：** [可逆假名化子系统](redaction-subsystem.md)——参考 Magpie 的占位符 + 本地密钥形态，补上中文实体校验（身份证/统一社会信用代码/银行卡 Luhn）、流式分块安全与加密映射；`go-core/redact` 已实现并有 12 条测试。

**中转功能计划（2026-11-29）：** [模型中转功能全景与实施计划](gateway-feature-plan.md)——12 域 167 项功能的市场调研（Magpie / one-api / New API / LiteLLM / OpenRouter / Portkey / Cloudflare AI Gateway / Bifrost / gpt-load / uni-api / claude-code-router / Helicone）、与 GW-01～GW-10 的差距映射、五期路线与门禁策略。是计划不是已实现清单。

**当前需求入口：[Agent监工台完整需求](../需求.md)、[Magpie/Todos能力对齐](../功能对齐清单.md)、[可扩充测试框架](../测试框架.md)、[需求测试矩阵](../需求测试矩阵.md)。** 用户最新完整能力目标已由 [ADR 0040](../adr/0040-supervisor-full-integration-requirements.md)取代ADR0039的范围收窄，包含网关/智能路由与任务执行目标；上述文档不是实现通过证明。

测试自动化当前执行入口与协作验收见 [统一交付记录](../测试自动化交付.md)；历史 [测试映射盘点](../测试映射盘点.md)含已撤回结论，不作为最新执行证明。

[项目文档与历史梳理报告](../agent/project-document-audit-2026-10-14.md)保留此前复核时点；平台优先级读根目录 [CONTEXT](../../CONTEXT.md)。27号仍为未实现编排建议，新测试范围以当前测试框架/矩阵为准。24/29号四态冲突尚未自动消除，本轮功能基线不新增形态。

下文旧阶段表、“写代码前必读”和“当前工程状态”等措辞属于既往迁移记录；不能拿旧完成标记抵扣当前完整 macOS 验收，也不能将旧缺口重新安排开发。

## 整体方案入口

[26 · 整体产品与技术方案](26-product-master-plan.md)：已核对的现有功能、融合后的产品版图、三种桌面形态、技术栈、UI 风格、动效、交互、平台路线及验收。它是当前整体规划入口；[25 · 功能融合](25-feature-integration-plan.md)承接外部项目的借鉴细节，[24 · 品质标准](24-interface-quality.md)承接体验验收。早期四件套保留设计演进证据，当前目标以 26 / 25 为准。

[具体实现文档](implementation/README.md)：契约、UI/动效、任务、macOS窗口布局、模型与连接、平台适配、批次与验收。

TASK-03/TASK-05 的受管理运行与自有历史实施边界见 [17 · 受管理运行事件与密文存储](implementation/17-managed-run-event-storage.md)；它是领域边界与测量条件，不表示真实执行或历史写入已开放。
项目授权判据、独立本地策略存储与项目根身份核验见 [18 · 受管理运行授权与执行者身份](implementation/18-managed-run-authorization.md)；用户确认界面、可信 runner 与生产执行路径仍未开放。

## 当前工程入口

先读 [ADR 0016 · Rust/Tauri 唯一主线](../adr/0016-rust-only-main.md) 和 [04 · 实施计划](04-plan.md)。Swift 冻结与两端对照表是迁移取证，查旧端实现时使用归档分支。
M1 的五态回放、三方言 fixture 与 `provider.rs` 原子写/掩码守护现已完成；
M2 本机构建及真工作区实现已完成，M5 对照表已建立。
M3 的 12 个模块已全部迁入（v0.0.161–186）。
安装判定与自报归因已于 v0.0.197 对齐；
`SessionProbeHealth` 原因链（`SessionProbeFailure`）与 `activeSessions` 真口径
（`FileActivityResult::active_sessions`，按 `active_session_window` 数会话文件个数）
**也已迁入**——原先这里写着「尚未迁」，是 v0.0.221 之后没清掉的旧文字
（2026-09-29 逐条核实：`session.rs` 里 `SessionProbeFailure` 有 39 处引用，
`filemon.rs` 有 `count_active_sessions` 的真实计算）。

Phase 0/0'/1/2/3/4 已收尾（逐条状态见 [04 · 实施计划](04-plan.md)）。
Rust 端是 **island + sidebar + workbench 三个窗口**（v0.0.222 起第三个形态落地），
默认 island。

Swift 是原生灵动岛实现；Rust 端当前**三种形态都已实现**
（`app/ui/` 仅供 Rust 使用），`shell_mode` 或 `--shell=sidebar` 切侧边栏，
`--shell=workbench` 或深链 / 托盘叫出**工作台**（第三个形态：分组导航 + 概览 + 独立功能页；
概览聚焦实时监控、待办和常用入口，Mac 窗口使用系统材质与原生窗口控制）。

⚠️ 本文其余段落里仍写「双形态」的地方是**当时的计划记录**（Phase 表、技术方案），
按时间点证据保留原样；**当前实际形态以本节与根 README 为准**。

## 后台内存专项

[05-memory-optimization.md](05-memory-optimization.md)：实测基线、按需窗口、读取投影与索引缓存预算策略；部分已实施，长时稳态和整体资源预算仍须验收。

## 产品目标与调查背景

[**21-product-positioning.md · 产品定位与功能口径**](21-product-positioning.md) —— 这个产品是什么、
三个名词（一站式配置 / 同质 / 多 agent 管理）分别是什么意思、**CC Switch 式能力与「同质」的冲突怎么裁**、
产品目标、功能调查与边界表。文中的侧边栏、配置档位与 ToDos 是目标；当前可用功能以根 README 与代码为准。

然后读

[**20-convergence-what-to-do.md · 收敛判断**](20-convergence-what-to-do.md) —— 21 篇调研之后的收敛：
五条三路独立印证的判断、四条护城河、下一件最该做的事、六条不做、三个待拍板问题。
**它保留当时的调查与待决问题；构建、测试、许可证和门禁的当前状态以上方工程入口为准。**

然后读

[**22-remote-control-and-one-tap-setup.md · 远程操控与一键全配**](22-remote-control-and-one-tap-setup.md) ——
用户在手机上提的新方向：远程操控（含下发任务，用户已授权但**鉴权是硬前置**）、一键全配、
红糖、QQ/微信 bot。含一个关键发现——**鉴权不必从零造，`LocalEventServer` 早有 `selfReportTokens`**
（`LocalEventServer.swift:43-51`），「一次配对、此后自动连」就建在它上面。
> ⚠️ **这是后续可选项，不是当前主战场。** 用户已明确：**先把跨平台桌面端做完**。
> 本文先定架构与坑，防止桌面端做完再回头改；不要因为它推迟桌面端。

然后读

[**10-replan-2026-09-26.md · 重划方案**](10-replan-2026-09-26.md) —— 四路调研（代码资产 / 14 篇 UI 案例 /
风险验收 / 竞品边界）之后的阶段调查。它记录当时发现的 9 条地基误判，其中三条最关键：
**当时 `app/` 从未构建成功**（无 target/gen、capabilities 引用不存在的 `main` 窗口、`placement.rs`
macOS 分支硬编码 1440×900）、**「Rust 核心零改动复用」不成立**（它是与 Swift 并列的第二份
独立实现：registry 12 vs 26、会话方言 4 vs 5）、**Phase 0 的测试脚本被 `.gitignore` 挡在库外**。
当时的前置阻塞、目标/方案/Phase 与待决问题都保留在那里；已解决项不作为当前待办重复执行。

然后读 [**07-synthesis.md · 综合方案**](07-synthesis.md) 拿产品定位（这部分仍然有效）：
把用户先后给的多类输入（形态预期、CC Switch、Magpie、OpenSquilla、陈大黄的边缘架构推文、
Emil Kowalski 的「让 AI 搞坏它」）收敛成一个产品方案：
**AgentIsland 是一款跨 Agent 的本机管理工作台——不做 Agent、不架网关、不用 ML 路由。**

> ⚠️ 07 及之前文档里的技术误判见 10 号；**当前工程状态**以 ADR 0010、23 号与 04 号为准，**产品定位**以 21 号为准（07 的定位已被用户 2026-09-26
> 补充为「一站式配置与同质、多 agent 管理、ToDos」，并新增 CC Switch 能力）。冲突清单见 10 号 §1。

其余文档按需查阅：

| 文档 | 内容 | 何时读 |
| :--- | :--- | :--- |
| [01-current-state.md](01-current-state.md) | 起始调查：代码资产、功能面、口径与技术债 | 查改造背景；当前事实须结合 ADR 0010、23 号和代码复核 |
| [02-goals.md](02-goals.md) | 目标与非目标：形态、界面、性能要求，以及明确不做的事 | 判断某个需求该不该做 |
| [03-approach.md](03-approach.md) | 技术方案：双形态并存、分层、CC Switch 档位模型、ToDos、性能预算、安全红线 | 写代码前读这份 |
| [04-plan.md](04-plan.md) | 分 Phase 的实施计划、验收标准、风险与开放项 | 排期与验收 |
| [05-magpie-research.md](05-magpie-research.md) | Magpie（LLM 网关）一手调研：它是什么、与我们已有能力的重叠与冲突、三条可选路径的代价 | 决定「模型切换」这块做多深之前必读 |
| [06-opensquilla-research.md](06-opensquilla-research.md) | OpenSquilla 一手调研：harness-native 路由思想 + 四条可搬的经验（诊断回放/权限降权/一代模式名/分享前脱敏） | 补强 `LocalEventServer` 安全、实现 `shell_mode`、或评审降频/缓存类改动前读 |
| [08-chendahuang-cloudflare-research.md](08-chendahuang-cloudflare-research.md) | 陈大黄（@realchendahuang）「独立产品后端全部交给 Cloudflare 边缘」推文：原文 + 它对「脉冲式容量」的处理，以及为什么**我们只借思想、不上云** | 讨论容量/成本/是否自建守护进程类取舍前读 |
| [09-emilkowalski-let-ai-break-it.md](09-emilkowalski-let-ai-break-it.md) | Emil Kowalski「让 AI 尝试搞坏你做的东西」推文：原文 + 视频逐帧核对（1284 条 / 超长姓名 / 异常邮箱 / 布局被撑坏但零报错），以及我们手里比他的 demo 更真实的极端输入 | **写测试或定验收标准前读**——尤其决定要不要给侧边栏/灵动岛做最坏情况压测时 |
| [10-replan-2026-09-26.md](10-replan-2026-09-26.md) | **重划方案**：四路调研推翻的 9 条地基断言、三个前置阻塞、修正后的目标/方案/Phase、6 个待拍板问题 | 查重划依据；执行以 ADR 0010 当前门禁与 04 号计划为准 |
| [11-deepchat-another-route.md](11-deepchat-another-route.md) | DeepChat（6343 star / Apache-2.0）一手调研：**另一条路线**（当 agent 的前端），两条路线的边界表 | 防方案写偏；尤其当想给自己加「可回放诊断日志」时先读它 |
| [13-opencode-monitorability-audit.md](13-opencode-monitorability-audit.md) | **被监控对象** opencode（210k star）一手调研：会话/token 落盘位置与字段口径、Desktop App 是不是 CLI 外壳、`plan` 只读 agent 的缺口；**并从源码核出一个已存在的字段名 bug（已修）** | 改任何 opencode 相关解析前必读；装 opencode 做真机验收前必读 |
| [14-semantica-knowledge-graph.md](14-semantica-knowledge-graph.md) | Semantica（13469 star / Python）一手调研：**与我们几乎不重叠**（企业知识图谱 + Rete/Datalog/SPARQL），只记两条纪律 | 只在想加「解释 agent 为什么这么做」类功能前读——它会告诉你那需要什么、我们给不了什么 |
| [15-omarchy-agents-panel-and-toggles.md](15-omarchy-agents-panel-and-toggles.md) | Omarchy（43140 star / Shell / DHH）一手调研：**Linux 侧的对应物**——agents panel（限额百分比 + 按天按模型 token）、静默通知进历史、indicators 的 inactive 隐藏、toggles 是模式不是设置 | 做侧边栏首层与 `shell_mode` 前读；尤其想加"静默/勿扰"前必读（本仓这块整块缺失，已核实） |
| [19-graphify-confidence-and-strict-hook.md](19-graphify-confidence-and-strict-hook.md) | graphify（121455 star / Python / **Apache-2.0**，源码可抄）一手调研：**用机制而非文档保证 agent 行为**的 PreToolUse guard + strict deny、三档置信度（AMBIGUOUS 只由 LLM 产生）、skillgen 片段化生成 13 平台 skill、git hook 嵌入解释器路径 | **想给本仓纪律加机制保障时必读**；判断「要不要给 provenance 加第三档」时必读 |
| [18-vorssaint-pluggable-architecture-audit.md](18-vorssaint-pluggable-architecture-audit.md) | Vorssaint（21355 star / Swift / **GPL-3.0**）一手调研：可插拔三层架构（availability ⊃ enable ⊃ 资源，卸载不删键）、教科书级权限 UX、**一整套 AgentUsage 子系统却只做 claude+codex 两家** | **Phase 1 做侧边栏模块化前必读；Phase 2 做配置授权前必读**；其中无 LICENSE 的记载属于当时调查，当前已采用 MIT |
| [17-codenotch-direct-competitor-audit.md](17-codenotch-direct-competitor-audit.md) | **最直接的形态竞品** codenotch（2493 star / Swift / macOS）一手调研：26×210pt 黑 pill、17 家 provider、三级回退做到「与 /usage never disagree」、一维栈空间布局；含正面逐条对比与三条该跟进 | **做侧边栏壳（Phase 1）前必读**；遇到「凭据边界画在哪」前必读 |
| [16-mattpocock-skills-meta-specs.md](16-mattpocock-skills-meta-specs.md) | mattpocock/skills（269,700 star）一手调研：**本机 24 个 skill 的上游**。三份元规范中两条对我们有约束力（user-invoked 不可被调用；skill 依赖要指名工具而非相对链接） | 新增或改动任何 agent skill 前必读；判定这条指令该写给谁时必读 |
| [12-monocode-competitor-audit.md](12-monocode-competitor-audit.md) | MonoCode（1303 star / MIT）一手调研：**最近的同形态竞品**（同样 Tauri v2 + Rust）、harness 三层抽象、327 前端测试 + 333 Rust 测试、凭据零落盘 | **Phase 0 建测试基建前必读**；Phase 2 写 `provider.rs` 前必读（两个凭据坑） |
| [23-swift-rust-parity-matrix.md](23-swift-rust-parity-matrix.md) | **ADR 0010 / M5 交付物**：两端口径对照表——25 vs 14 家档案逐字段比对、能力模块、五态与可观测性证据差异、CLI 12 子命令、settings 逐字段对照 | 排 M3 迁移优先级前必读；改任何两端共有的逻辑（档案 / 引擎 / settings）前必读 |
| [25-feature-integration-plan.md](25-feature-integration-plan.md) | **当前功能融合主方案**：外部产品借鉴点拆解、功能落位、工作台信息架构、配置与网关接入边界、实施顺序 | 判断「这个能力该做成内建还是外部连接」前必读 |
| [26-product-master-plan.md](26-product-master-plan.md) | **当前整体产品与技术方案**：定位、保留边界、整体版图、三种形态、技术栈、动效、分平台落地、实施顺序 | 排期与平台决策前必读 |
| [27-test-framework-design.md](27-test-framework-design.md) | **测试框架修订建议，未实现**：真实发布顺序、跨平台编排清单、profile、失败传播与同包原生依赖 | 建框架或接 CI 前读；不能把示例命令视为已有工具 |
| [28-feature-replan.md](28-feature-replan.md) | **功能方案重规划**（已定案为 [ADR 0039](../adr/0039-feature-plan-and-monitoring-kernel.md)）：监控内核 M0 优先的理由与事故清单、Magpie 三档取舍与「不做网关」的四条代价、Todo S 缺口对照、灵动岛提示边界与美观判据 | 决定「网关做不做」「任务流补什么」「灵动岛提示怎么弹」前必读；本文保留为规划过程证据，实施以 ADR 0039 为准 |
| [29-agent-aggregation-competitive-sweep.md](29-agent-aggregation-competitive-sweep.md) | **外部开源扫描与功能聚合方案**（待确认）：竞品全景（含同名项目与 star 数据可靠性警告）、新增 M4 提示词管理 / M5 灵动岛状态机契约 / M6 双通道采集 / M7 本地服务安全边界、28 号两个悬案的可验收答案 | 决定「提示词管理做不做」「灵动岛窄条放什么」「是否接受本地事件服务」前必读 |

## 一句话

把 AgentIsland 扩成一款**跨平台轻量工作台**：保留灵动岛作为可选形态之一，
新增侧边栏主形态，融合 CC Switch（API Provider 切换）与 ToDos（待办）两块功能；
配置档位第一阶段仅做 Codex。

（原写的「Rust 核心 2670 行几乎零改动复用」已被 [10 号](10-replan-2026-09-26.md) §1 推翻：
那 2670 行是**与 Swift 并列的第二份独立实现**，不是共享层。行数对，判断错。）

## 平台路线

**macOS / Windows / 移动端（Android 先行）为主要平台，Web 次高，Linux 最低**（用户 2026-10-14 拍板，取代此前的「macOS → Windows → Linux → Web 与移动端」）。当前执行计划：先在 Mac 端确定方案，用跨平台技术完善 Mac 端，随后迁移至 Windows。各平台提供同一套产品能力，逐个平台完成与验收；共享数据与规则，平台行为通过适配层实现；具体范围与验收见 [融合方案 §1.1](25-feature-integration-plan.md#12-平台路线与交付顺序)。

## 四个已拍板的决策

1. **原地改造**，不新建仓库。
2. **保留 `AgentIsland` 这个名字**，不改成 Bench 类命名。依据见 [02-goals.md](02-goals.md)。
3. **灵动岛与侧边栏并存、可切换**，灵动岛不是退役而是降级为可选形态。
4. **技术栈沿用 Tauri v2 + Rust 核心**，Windows WPF 端不承担新形态。
   本机 Rust 工具链与 macOS 打包已验证；窗口声明已对齐，工作区由真实显示器 API 提供。
   构建成功只满足部分前置要求，其余仍按 ADR 0010 验收。

**早期六项拍板记录**（详见 [10 号](10-replan-2026-09-26.md) §7）：① 装 Rust 工具链让 `app/` 构建成功
② Phase 0 不发版、与 Phase 1 一起发 ③ 档位元数据明文 + 凭据进钥匙串 ④ Codex 用原生 profile-v2
⑤ reduce-motion 与彩色存量维持 Phase 4 ⑥「Codex 需重启」只读检测 + 提示，不 kill 进程。
其中 Phase 0 合并发布是当时的批次安排；当前每轮交付按仓库 `AGENTS.md` 的发布约定执行。
另**范围收窄：Phase 2 只做 Codex 一家，不做 Claude Code**（用户不用；且本机其 `settings.json` 无 `env` 块）。

## 配置层边界

当前范围为配置目录与只读协议探测，不内建网关或智能路由，见 [ADR 0039](../adr/0039-feature-plan-and-monitoring-kernel.md)。

协议兼容性与服务厂商分别判断：第三方服务原生支持客户端协议或使用用户已有网关时，可以配置对应目标；AgentIsland 不提供翻译，不验证生成授权，也不把配置目标当作运行模型。旧“只能同厂商切账号”的结论撤回。[05 号](05-magpie-research.md)仅用于查当时取舍。

## 进展

| Phase | 内容 | 状态 |
| :--- | :--- | :--- |
| 0 | 修脱敏闸门假绿 + 守护入库 | ✅ 扫描器已修；`scripts/test-scan-secrets.sh` 纳入仓库与发布前置（v0.0.187） |
| 0' | Rust 测试与构建地基 + 发布守护 | ✅ M1/M2 完成（v0.0.160 起）：五态、三方言、Provider 写盘与脱敏守护可用；本机打包与工作区实现已验证 |
| 1 | `shell_mode` 设置项 + 侧边栏壳 + 双形态并存 | ✅ 已完成（v0.0.187–193） |
| 2 | **Codex 配置档位**（v0.0.142 收窄：只做 Codex 一家） | ✅ 已完成（v0.0.189–190） |
| 3 | ToDos 模块 | ✅ 已完成（v0.0.191） |
| 4 | 双形态最终验收与文档收尾 | ✅ 已完成（v0.0.192–196） |
| — | M3 后续：§4.1 证据补齐 | 进行中：安装判定 + 自报归因 ✅（v0.0.197）；`SessionProbeHealth` 原因链、`activeSessions` 真口径未做 |
| — | 设置页与缺失设置键 | 进行中：设置页 + 28 个控件 + 8 处硬编码转真设置 ✅（v0.0.200）；远程通知页、Agent 启停列表未做 |

[24 · 界面品质基准与验收](24-interface-quality.md)：灵动岛动效与设置的品质标准、可复现检查和逐轮自检流程。

当前融合提案见 [25-feature-integration-plan.md](25-feature-integration-plan.md)：灵动岛即时动作 / 工作台配置与管理、New API 与现有档位的关系、GUI 窗口布局阶段及 Todos 官网核对后的任务工作流与接入边界。方案目标不代表模块已经实现。
