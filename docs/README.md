# AgentIsland 文档索引

> **接手入口**：[`AGENTS.md`](../AGENTS.md)（工作约定，Agent 无关）→ 本文件（文档地图）→
> [`spec/需求.md`](spec/需求.md)（要做什么）→ [`需求状态.md`](需求状态.md)（做到哪了）。

本目录按**用途**分三类，子目录各管一件事。根目录只留本索引与 `需求状态.md`（状态总览），
其余文档一律归入子目录。

---

## 目录结构

```
docs/
├── README.md            ← 本文件：文档地图（先读这个）
├── 需求状态.md           ← 状态总览：已完成 / 在做 / 未做 + 未修 bug（自动生成）
├── spec/                要做什么、做到什么算完
├── testing/             怎么验
├── ops/                 怎么发
├── adr/                 长期决策（编号 ADR，只增不改）
├── agent/               写给 Agent 的约定与历史证据
├── code-review/         每轮改动的独立 review（时间点证据，不改写）
├── workbench/           进行中大改造的作战文档（现状/目标/方案/计划）
├── validation/          历史轮次的 validation 报告（Swift 主线）
├── research/            外部调研
└── agents/              issue tracker / triage / domain 的单上下文说明
```

### `workbench/` — 进行中大改造

| 文档 | 用途 |
| :--- | :--- |
| [README.md](workbench/README.md) | 跨平台工作台改造总览与历史资料入口 |
| [unified-master-plan.md](workbench/unified-master-plan.md) | **统一总方案 v2（当前主入口）**：需求→域→组→页→包→批次总表、三域三横切、9 个名词、6 组 15 key、按导入路径分层、性能与并发预算、7 个交付批次与门禁（2026-11-29 三审后重写） |
| [gateway-feature-plan.md](workbench/gateway-feature-plan.md) | **模型中转功能全景与实施计划**：12 域 167 项功能、市场调研、差距映射、五期路线（2026-11-29） |
| [gateway-integrated-master-plan.md](workbench/gateway-integrated-master-plan.md) | **中转整合主计划**：Magpie/New API/Todos 全量解构、跨项目去重（154 项唯一功能）、Gateway Hub 与统一信息架构设计、8 阶段路线与可行性（2026-11-29） |
| [go-desktop-shell.md](workbench/go-desktop-shell.md) | Go 桌面外壳的迁移现状与逐轮记录 |
| [redaction-subsystem.md](workbench/redaction-subsystem.md) | **出站脱敏子系统**：可逆假名化、中文实体校验、流式安全、加密映射与网关集成点（2026-11-29） |

### `agent/` 里给接手者的那一份

| 文档 | 用途 |
| :--- | :--- |
| [2026-12-02-覆盖说明校准轮交接.md](agent/2026-12-02-覆盖说明校准轮交接.md) | **本轮交接**：这一轮做了什么、纠正了 7 处误判、还剩什么、下一步需要先定什么；附「判断某能力缺不缺」的四步法 |

### `spec/` 里回答「为什么还没做」的那一份

| 文档 | 用途 |
| :--- | :--- |
| [未做项论证.md](spec/未做项论证.md) | **未做项论证**：把状态总览里那些 partial 的「待做」按四类阻塞（外部/取证/决策/不做）逐条给出依据与解封条件；结论是本仓已无无阻塞的实体项，最短路径是先解一条决策 |
| [检查项范围审计.md](spec/检查项范围审计.md) | **检查项范围审计**：20 个检查项的 `-run` 过宽会把无关测试算到头上、8 组文件被重复声明；只记发现与建议顺序，不含修复 |
| [待决项对照.md](spec/待决项对照.md) | **待决项对照**：把三条「决策」类阻塞（TASK-12 同步语义、GW-06 重试契约、TASK-07 工件树时机）的可选方案与代价摆成取舍表，选定后实现路径唯一 |
| [入口能力矩阵.md](spec/入口能力矩阵.md) | **入口能力矩阵**：同一能力在 GUI/CLI/TUI/Web 里能不能做到；CLI 与 TUI 列有核对者，Web 列明确不做（附依据） |
| [协议兼容矩阵.md](spec/协议兼容矩阵.md) | **协议兼容矩阵**：四协议互转的逐格登记与不可逆组合的显式拒绝 |
| [扩展适配矩阵.md](spec/扩展适配矩阵.md) | **扩展适配矩阵**：各客户端适配的逐格状态 |
| [复盘触发契约.md](spec/复盘触发契约.md) | **复盘触发契约**：复盘附着在 run 收尾的入口与禁止事项（带形状门禁） |
| [审查闭环口径.md](spec/审查闭环口径.md) | **审查闭环口径**：独立只读审查、作者≠审查者、结果不越权批准 |

### `spec/` — 要做什么、做到什么算完

| 文档 | 用途 |
| :--- | :--- |
| [需求.md](spec/需求.md) | **需求基线**：产品目标、需求目录与最低验收意图。新增功能前先读 |
| [需求测试矩阵.md](spec/需求测试矩阵.md) | 需求 → 验收场景 → 测试层。由 `scripts/automation/render-matrix.py` 从 registry 生成 |
| [功能对齐清单.md](spec/功能对齐清单.md) | 上游能力快照（Magpie / Todos），验收对象 |
| [通知入站账本设计.md](spec/通知入站账本设计.md) | 入站账本的口径与边界（设计） |
| [入队延迟交付验收.md](spec/入队延迟交付验收.md) | 入队延迟：交付与验收记录 |
| [通知账本交付验收.md](spec/通知账本交付验收.md) | 入站账本：交付与验收记录 |
| [外发交付与故障升级交付验收.md](spec/外发交付与故障升级交付验收.md) | NOT-05 外发交付状态与故障升级：交付与验收记录 |

### `testing/` — 怎么验

| 文档 | 用途 |
| :--- | :--- |
| [测试框架.md](testing/测试框架.md) | 测试层定义（L0–L8）、门禁与 profile 的组织方式 |
| [测试映射盘点.md](testing/测试映射盘点.md) | 历轮「测试资产 → 需求 ID」盘点（**历轮记录**，见文首更正说明） |
| [测试自动化交付.md](testing/测试自动化交付.md) | 自动化测试框架与发布流水线的交付记录（权威现状入口） |

### `ops/` — 怎么发

| 文档 | 用途 |
| :--- | :--- |
| [自动开发流水线.md](ops/自动开发流水线.md) | 需求→开发→测试→发布的流水线说明 |
| [version-mapping.md](ops/version-mapping.md) | 历史版本号 ↔ 时间映射 |

### `agent/` — 写给 Agent 的约定与历史证据

| 文档 | 用途 |
| :--- | :--- |
| [HANDOFF.md](agent/HANDOFF.md) | **交接说明**：当前状态、环境前置、本轮踩过的坑、硬边界。换 Agent 时先读 |
| [pitfalls-history.md](agent/pitfalls-history.md) | **改造踩坑史**：现象 / 根因 / 由此定下的规则 |
| [session-2026-10-16-problems.md](agent/session-2026-10-16-problems.md) | 该日会话问题与分诊 |
| [session-2026-10-17-problems.md](agent/session-2026-10-17-problems.md) | 该日会话问题与分诊 |
| [desensitization.md](agent/desensitization.md) | 脱敏细节 |
| [history-file-map.md](agent/history-file-map.md) | 历史路径映射（归档 Swift/WPF、迁出取证文件） |
| [project-document-audit-2026-10-14.md](agent/project-document-audit-2026-10-14.md) | 文档梳理与冲突登记 |

---

## 根目录的软链（兼容层）

`docs/` 根下**每个散落文档都保留了一个同名软链**指向子目录里的真实文件
（例如 `docs/需求.md` → `spec/需求.md`）。原因：

- 门禁脚本与 `scripts/automation/registry.json` **硬编码**了部分路径（`docs/需求.md`、
  `docs/需求测试矩阵.md`、`docs/测试映射盘点.md`）；
- 全仓有大量文档按旧路径互相引用。

软链让「分类」与「旧引用」同时成立。**写操作会穿透软链落到真实文件**（已实测），
所以生成器（如 `render-matrix.py`）无需改动。

> 新增文档**直接放进对应子目录**，不要再往根下放。
> 新增 `docs/*.md` 时，如非必要不要加软链——软链只为兼容既有硬编码路径而留。

---

## 三类文档别混（避免长成第二份 README）

| 想写什么 | 写到哪 |
| :--- | :--- |
| 这个工具是什么、怎么装怎么用、哪些限制今天还成立 | [`../README.md`](../README.md) |
| 每个版本改了什么、为什么 | [`../CHANGELOG.md`](../CHANGELOG.md) |
| 口径、术语、长期决策 | [`../CONTEXT.md`](../CONTEXT.md) / [`adr/`](adr/) |
| 某个需求做到哪了、有哪些未修 bug | [`需求状态.md`](需求状态.md) |
| 每轮改动的独立 review | [`code-review/`](code-review/) |
