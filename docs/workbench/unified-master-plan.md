# AgentIsland 统一总方案（v3）：能力域、概念模型、架构与交付批次

> **v2 修订（2026-11-29）**：经三份独立审查（清晰度/资源/架构）+ 第四轮定向（协议/运维）+ 第五/六轮收敛判定后重写与补完；（清晰度/复杂度、资源/性能/响应、架构自洽）后重写。
> 主要修正：① 用 §1 一张总表闭合「需求→域→组→页→包→批次」五套分类；② 术语避开 `CONTEXT.md` 已占用的
> `Agent Profile`（档案）与 `tasks::Run`（来源观测）；③ 补资源/延迟/并发预算（§6-§7）；④ 按导入路径重定分层（§5）；
> ⑤ B1 范围具体化并补单实例锁与停机（§10）；⑥ 门禁 ID 按新需求号重编（§12）。
>
> **定位**：本文是当前产品与架构主入口，取代 [26 号](26-product-master-plan.md) 的定位与架构章节
>（技术栈已被 [ADR 0046](../adr/0046-go-rewrite-migration.md) 归档；26 号的 UI 风格、动效、交互闭环、平台顺序仍有效）。
> **明细输入**：[中转整合主计划](gateway-integrated-master-plan.md)（154 项）、[中转功能全景](gateway-feature-plan.md)（167 项快照）、
> [出站脱敏](redaction-subsystem.md)、[需求基线](../spec/需求.md)（37 项）。
> **这是计划**：需求状态以 [`需求状态.md`](../需求状态.md) 与 registry 为准，本文不改状态。

## 0. 一页结论

- **三个能力域**：监控（谁在跑/异常/需处理）、中转（接谁/怎么走/花多少）、执行（做什么/谁做/审查与版本）。
- **三个横切**：通知（NOT）、安全与脱敏（SEC）、自动化与运维（AUTO+OPS）。横切服务三域，不另开导航组。
- **9 个名词，一个 home**：Agent 客户端、上游、模型、路由、令牌、请求、执行实例、事件、配置快照。
- **界面 6 组、12→15 个 page key**：概览 / 客户端 / 中转 / 任务 / 用量 / 系统；旧 key 不改名，深链与回归零破坏。
- **代码按导入路径分四层**：`gateway`（纯判定）→ `server/config/ledger`（编排与文件）→ 适配（provider/redact/mcp）→ 外壳。
- **资源与延迟有预算**：网关自身开销 p95 ≤10ms、1 MiB 脱敏 ≤50ms、空闲 CPU <0.5%、账本 O_APPEND + 每请求 fsync（§6）。
- **交付 7 批 + 1 个前置**：B0.5 已完成（SEC-02、GW-11～17 已入 registry，sec02.redact 进 fast/ci）→ B1 单机闭环 → … → B6 治理；**B1-B3 为主干**（约 15-24 轮）。
- **不做**：多节点/ClickHouse、OAuth 套件、充值返利、云托管机器、对抗式计费、静默导入订阅登录态。

## 1. 总表：五套分类的唯一映射

> 这是 v2 的核心修正——需求、能力域、导航组、页面、代码包、批次**只有这张表**。
> 其他章节只引用本表的行，不再各写一套归属。

| 需求 | 能力域 | 导航组 | 页面 | 代码包 | 批次 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| SUP-01 发现与身份 | 监控 | 概览 | `overview` | `agents` `sessionprobe` | — |
| SUP-02 会话状态 | 监控 | 概览 | `overview` | `sessionprobe` `sessioncatalog` | — |
| SUP-03 概览与聚合 | 监控 | 概览 | `overview` `sessions` | `engine`(desktop) | — |
| SUP-04 资源健康 | 监控 | 概览 | `overview` | `trees` `cleaner` `installed` | — |
| SUP-05 灵动岛与无障碍 | 监控 | 三形态 | — | `app/ui` `go-desktop` | — |
| NOT-01 事件与通知中心 | 横切·通知 | 概览 | `overview` | `events` | — |
| NOT-02 邮箱 | 横切·通知 | 系统 | `remote` | `remote` | — |
| NOT-03 SMS | 横切·通知 | 系统 | `remote` | `remote` | 未开始 |
| NOT-04 手机推送 | 横切·通知 | 系统 | `remote` | `remote` | 未开始 |
| NOT-05 策略与交付状态 | 横切·通知 | 系统 | `remote` | `remote` | — |
| NOT-06 应用自更新 | 横切·运维 | 系统 | `settings` | `update` | — |
| GW-01 上游与认证 | 中转 | 中转 | `gateway` | `provider` `connections` | B1 |
| GW-02 模型目录与客户端选择 | 中转 | 中转（目录）/客户端（选择） | `gateway` `provider` | `provider` | B1（目录）/B3（接管） |
| GW-03 四协议网关 | 中转 | 中转 | `gateway` | `gateway` + `gateway/server` | B1（透传）/B2（互转） |
| GW-04 路由组与策略 | 中转 | 中转 | `gateway` | `gateway` | B3 |
| GW-05 条件/意图/黏性 | 中转 | 中转 | `gateway` | `gateway` | B3 |
| GW-06 fallback 与错误分类 | 中转 | 中转 | `gateway` | `gateway` | B1（超时重试）/B3（冷却） |
| GW-07 客户端接管与恢复 | 中转（接管能力） | 客户端 | `provider` | `provider` | B3 |
| GW-08 用量/配额/费用 | 中转 | 用量 | `tokenAnalytics` `logs` | `tokens` `gateway/ledger` | B1（账本）/B4（计费） |
| GW-09 多界面与备份 | 横切·运维 | 系统 | `settings` | `go-desktop` `pkg01` | B1（CLI）/B6 |
| GW-10 扩展与媒体 | 横切·扩展 | 系统 | `settings` | `mcp` `skillspackage` `prompts` | B6 |
| SEC-01 凭据与数据边界 | 横切·安全 | 系统 | `settings` | `redact` `scripts/scan-secrets.sh` | B1 |
| **SEC-02（新）出站脱敏** | 横切·安全 | 系统 | `settings` | `redact` | B1 |
| **GW-11（新）服务端与协议执行** | 中转 | 中转 | `gateway` | `gateway/server` `gateway/auth` | B1/B2 |
| **GW-12（新）路由与可靠性** | 中转 | 中转 | `gateway` | `gateway` | B3 |
| **GW-13（新）令牌与计费** | 中转 | 中转/用量 | `tokens` `logs` | `gateway/auth` `gateway/ledger` | B4 |
| **GW-14（新）可观测与控制台** | 中转 | 用量 | `logs` | `gateway/ledger` | B5 |
| **GW-15（新）多模态与缓存** | 中转 | 中转 | `gateway` | `gateway` | B5/B6 |
| **GW-16（新）客户端接管扩展** | 监控 | 客户端 | `provider` | `provider` | B3 |
| **GW-17（新）治理与扩展机制** | 横切·扩展 | 系统 | `settings` | `mcp` `gateway` | B6 |
| TASK-01 任务与看板 | 执行 | 任务 | `todo` `tasks` | `tasks` | 并行轨道 E |
| TASK-02 Chief 编排 | 执行 | 任务 | `tasks` | `tasks` | E |
| TASK-03 执行生命周期 | 执行 | 任务 | `tasks` | `tasks` `schedule` | E |
| TASK-04 对话与产出 | 执行 | 任务 | `tasks` | `tasks` | E |
| TASK-05 版本与 diff | 执行 | 任务 | `tasks` | `tasks` | E |
| TASK-06 独立审查 | 执行 | 任务 | `tasks` | `tasks` | E |
| TASK-07 Git 隔离 | 执行 | 任务 | `tasks` | `tasks` | E |
| TASK-08 定时触发 | 执行 | 任务 | `schedules` | `schedule` | E |
| TASK-09 多机器 | 执行 | 任务 | `tasks` | `tasks` | E |
| TASK-10 MCP/Skills/Memory | 横切·扩展 | 系统 | `settings` | `mcp` `skillspackage` | E（主）/B6（网关侧） |
| TASK-11 团队与审计 | 横切·安全 | 系统 | `settings` | `projectauth` `audit` | E |
| TASK-12 多端工作台 | 执行 | 任务 | `tasks` | `go-desktop` | 未开始 |
| AUTO-01 自动开发闭环 | 横切·自动化 | 系统 | `settings` | `scripts/automation` | — |
| AUTO-02 复盘与规范升级 | 横切·自动化 | 系统 | `settings` | `scripts/automation` | — |
| OPS-01 资源与灾难恢复 | 横切·运维 | 系统 | `settings` | `pkg01` `scripts` | B1（预算实测）/B6 |

**读法**：一个需求只在一行；页面的唯一职责 = 该行「页面」列；代码包归属 = 「代码包」列；
排期 = 「批次」列。新增功能先加行，再写代码。

## 2. 能力域与横切（为什么是 3+3）

```
        监控（SUP）          中转（GW）            执行（TASK）
     谁在跑 / 异常        接谁 / 怎么走 / 花多少    做什么 / 谁做 / 审查
          │                    │                     │
          └────────┬───────────┴──────────┬──────────┘
                   ▼                      ▼
        横切：通知(NOT)           横切：安全(SEC) 与 自动化+运维(AUTO+OPS)
```

| 域 | 独立边界（可单独启停/计量/排障） |
| :--- | :--- |
| 监控 | 只读外部会话；客户端接管写入不属本域（归 GW-07）；网关故障不影响监控刷新 |
| 中转 | 无请求时不监听外部端口以外的活动；独立账目与预算 |
| 执行 | 独立授权与历史策略；通知失败不触发重复执行 |
| 通知 | 受理 ≠ 送达；渠道独立开关；失败不阻塞业务 |
| 安全 | 密钥只经钥匙串/环境变量；脱敏是出站唯一入口 |
| 自动化+运维 | 默认人工关口；三域分别计量；升级与恢复统一 |

> v1 把 AUTO 与 OPS 拆成两个横切，实际各只有 1-2 项，合并以减少层级（审查建议）。

## 3. 概念模型：9 个名词（避开既有术语）

| 名词 | 定义 | 唯一 home | 与既有术语的关系 |
| :--- | :--- | :--- | :--- |
| **Agent 客户端** | 被接管的 agent 程序（Codex/Claude Code…） | 客户端 | CONTEXT 的「Agent/档案」是**被监控对象**，客户端是**被接管的程序**；同一实体两种视角，UI 文案用「智能体」 |
| **上游** | 外部模型服务端点 + 凭据 + 可用模型集 | 中转 | one-api 的 channel、LiteLLM 的 deployment、Magpie 的 provider 都归此 |
| **模型** | 目录项（能力/价格/上下文） | 中转·模型目录 | 客户端页只**选择**模型，不定义目录 |
| **路由** | 组 + 策略 + 条件 | 中转 | routing group、Router |
| **令牌** | 网关签发的访问凭证 + 范围/配额 | 中转 | API key、virtual key；**预算挂在令牌与全局两处** |
| **请求** | 一次模型调用（含尝试次数） | 用量 | request、invocation |
| **执行实例** | 一次任务执行（Attempt） | 任务 | Todos 的 build、run；**不用 Run**（CONTEXT: `tasks::Run` 是来源观测） |
| **事件** | 状态变化/告警/交付结果 | 概览 | alert、notification |
| **配置快照** | 整体配置的可回滚快照 | 设置 | Magpie 的 profile；**不用 Profile**（CONTEXT: Agent Profile = 档案） |

**四条规则**：① 一个名词一个 home，别处只引用 + 跳转；② 新功能必须声明落在哪个名词的哪个属性上；
③ 名词与 `CONTEXT.md` 冲突时，以 CONTEXT 为准并改本文；④ 同一名词多 scope 用视图切换器，不是多份配置。

## 4. 信息架构：6 组、12→15 个 page key

**不改旧 key，只加分组与 3 个新 key**；`report` 是启动别名不是页面（`navigation.js:13` 只把它当 launch target）。

| 组 | page key（现有 / 新增） | 这组只回答 |
| :--- | :--- | :--- |
| 概览 | `overview` `sessions` | 谁在跑、哪里坏了、什么等我 |
| 客户端 | `provider` `agents` | 哪个智能体被接管、用哪个模型 |
| 中转 | **`gateway`** **`tokens`** | 请求怎么走、给谁发过令牌 |
| 任务 | `todo` `tasks` `schedules` | 什么在等我确认、什么在跑 |
| 用量 | `tokenAnalytics` **`logs`** | 钱花在哪、请求去哪了（`report` 是页内导出，不占 key） |
| 系统 | `workspaces` `windows` `remote` `settings` | 环境、通知与偏好 |

**渲染**：`views.js` 现有「管理」分隔符扩为组头（可折叠，状态入 localStorage）；快速导航别名补 3 个新 key。
**新页需要的数据命令**要同时接三处：`go-desktop/internal/uiassets/ui.go`（命令分发）、
`go-desktop/cmd/agentisland/main.go`（API 装配）、`app/ui/js/views.js` 的 hydrate 分支（`main.js` 只在新增深链意图时改）。

### 4.1 三形态

| 形态 | 只放 | 绝不放 |
| :--- | :--- | :--- |
| 灵动岛 | 谁在跑、最近事件、一键切模型 | 任何配置、任何专家项 |
| 侧栏 | 会话 / 任务 / 待办 + 跳转 | 中转、用量详情 |
| 工作台 | 完整 6 组 | — |

### 4.2 首屏预算（统一口径）

**每页首屏控件 ≤7**（v1 有「每组 ≤7」与「每页 ≤7」两种写法，统一为每页）；其余进抽屉或「高级」。
新页面准入三问：① 服务哪个名词？② 哪一步旅程？③ 现有页为什么放不下？

## 5. 系统架构

### 5.1 分层：按导入路径，不按目录名

```
外壳      go-desktop（Wails 壳） · app/ui（静态页） · cmd/agentisland（CLI 入口）
             │ 只依赖 DTO 与 uiassets 命令，不直接 import 适配层
编排      gateway/server（HTTP/SSE/鉴权/生命周期） · gateway/config（读校验写） · gateway/ledger（落盘与轮转）
             │ 只调用纯判定与适配接口
纯判定    gateway（矩阵/路由/条件/fallback/重试，1814 行 + 561 夹具，无 IO）
             │ 不 import 任何适配层
适配      provider · redact · mcp · skillspackage · remote · otlp · events（文件）
             │ 互不 import；mcp→provider 的既有依赖单独登记
存储      原子 JSON（settings/provider/tasks） · 事件账本 · 钥匙串/环境变量（凭据）
```

**三条硬规则**：① 纯判定层不 import 适配层与外壳；② 适配层之间不互相 import（`mcp→provider` 是既有例外，
改动需 ADR）；③ 外壳只经命令/DTO 访问编排层。

> 修正 v1：v1 说「领域层管账目」又把 `ledger` 放应用层。v2 把**账目的纯规则**（记录结构、保留策略、费用计算）
> 留在 `gateway`，**落盘与轮转**放 `gateway/ledger`，二者以接口相接。

### 5.2 数据所有权

| 实体 | 唯一写入者 | 读取者 | 备注 |
| :--- | :--- | :--- | :--- |
| 上游/令牌/路由 | `gateway/config` | `gateway/server`、UI 只读 | 配置文件 + 校验 + 原子写 |
| 请求账本 | `gateway/ledger` | 用量页、告警 | O_APPEND + 每请求 fsync（见 §6） |
| 脱敏映射 | 会话级 `redact.Redactor` | 还原动作 | 加密落盘，容量上限见 §6 |
| 客户端配置 | `provider` | 客户端页 | 与 MCP/Skills 同写 Codex TOML：**共用提交通道 + 串行锁**（桌面已有锁） |
| 任务/执行实例 | `tasks` | 任务页、概览、通知 | 历史写入在 `tasks/edits.go` |
| 调度状态 | `schedule` | 定时页 | 独立存储，不与任务混写 |
| 通知账本 | `events` | 通知页、概览 | 现有 8 MiB / 64 / 1024 上限沿用 |
| 本机用量 | `tokens`（只读外部库） | 用量页、预算 | 不写第三方库 |

### 5.3 一次请求的顺序（决定延迟与正确性）

```
client → /v1/chat/completions
  1 鉴权（令牌 Bearer + 模型白名单；配额/IP 在 B4）
  2 路由判定（用**原文**：意图/关键词/图片条件不能被占位符破坏）
  3 脱敏（redact，会话级；只在此处发生一次）
  4 执行（上游 HTTP；连接/首字节/空闲超时；首字节前 fallback）
  4.5 账本 intent：在发送响应头之前 append + fsync（失败则 503，不伪造成功）
  5 流式回写（SSE 透传；按 SSE 事件边界脱敏，不按字节窗口）
  6 账本 result：流结束时写结果记录（成功/失败）；**断开且无法写 result 时不硬写**，由读账本时按孤立 intent 判 incomplete，见 §14.5
  7 可选还原（仅本地展示，不回传上游）
```

> v1 把脱敏放在路由之前，会改变意图/关键词判定；v2 改为**先判定、后脱敏**。

## 6. 资源与性能预算（B1 前置，实测后锁定）

> 需求基线要求「预算须在实施前定值，不能把空阈值当通过」。下表是**初始预算**，B1 用基准测试锁定；
> 未达标不得宣称 B1 完成。

| 指标 | 初始预算 | 测量方式 |
| :--- | :--- | :--- |
| 网关自身开销（不含上游） | p95 ≤10ms / 1 KiB 请求 | 桩上游 + 1 KiB 请求（本地回环、单客户端） |
| 首字节附加延迟 | p95 ≤5ms / 1 KiB 请求（本地回环） | `ttfb_added`（路由判定 + 首个 SSE 事件脱敏） |
| 1 MiB 文本脱敏 | p95 ≤50ms，单次扫描 | Benchmark，含 100 个实体；与 1 KiB 请求预算不是同一负载，分别验收 |
| 空闲 CPU（serve） | <0.5% 单核 | 无请求 5 分钟采样 |
| 空闲 RSS（serve） | <80 MiB | 同上（不加载 tokens 采样器、不载入 561 夹具） |
| 双进程合计 RSS | <300 MiB | 桌面壳 + serve 同时空闲 |
| 账本写入 | 意图记录 fsync 后才发响应头；结果记录在流结束/断开时写（SSD 目标 ≤2ms）；聚合计数可批量 ≤100ms；单条 ≤2 KiB | 计数器 + 文件大小 |
| 账本保留 | ≤64 MiB 或 7 天，先到者轮转 | 启动检查 + 日志 |
| 映射容量 | 每会话 ≤5000 条 LRU，超出淘汰最旧 | 单元测试 |
| 事件队列 | 沿用 8 MiB / 64 pending / 1024 身份 | 既有实现 |

**已知实现问题（B1 必须修，不能带病上线）**：

1. `redact.Stream.Write` 每块扫两遍（`spans` + `Redact`），且 `hold=64` 用字节窗口作切点：既拖慢首块（等满 64B），又会在跨块实体上漏半截。修法：**切点改为 SSE 事件边界**——缓冲到 `\n\n` 才处理该事件；事件内一次性检测与替换；单遍扫描；`reSecret`/`reEmail` 加长度上界。事件是完整 JSON 载荷，实体不会跨事件；若上游把事件拆成多块，就继续缓冲直到事件结束。
2. `events` 落盘是 CreateTemp→Sync→Rename（全文重写），账本不得复用该实现；账本走 O_APPEND + 每请求 fsync。
3. 意图判定需模型调用（缓存 TTL 10 分钟）→ 移出请求关键路径，异步判定 + 缓存命中才用。
4. `restore` 是 O(占位符数 × 文本长度) 的逐条 ReplaceAll → 单次构建反向映射，或按出现顺序一次扫描替换。

## 7. 并发、背压与停机

| 项 | 初始值 | 说明 |
| :--- | :--- | :--- |
| 单实例并发 | 64 | 超出排队，不直接拒绝 |
| 排队上限 | 256 | 超出返回 429 + `Retry-After` |
| 每上游并发 | 16 | 防止一个上游拖垮全部 |
| 连接 / 首字节 / 空闲超时 | 5s / 60s / 120s | 首字节前超时才允许 fallback |
| 请求体上限 | 16 MiB | 超限 413，不读入内存 |
| 响应流上限 | 32 MiB | 超限断开并记账 |
| 取消传播 | 客户端断开 → 上游 ctx 取消 | 不重试已取消请求 |
| 账本持久性 | 意图记录 fsync 后发响应头；启动时把无结果的意图记录标为 incomplete | 崩溃后逐条核对，不静默丢 |
| 单实例锁 | 状态目录锁文件 | 第二个 `serve` 直接退出并提示 |
| 优雅停机 | 停止接单 → 排空 ≤30s → 取消 SSE → 补写未完成 result（意图记录已 fsync，无需再刷）→ 解锁 | SIGTERM/SIGINT 同路径 |

> 审查指出的 B1 缺口：v1 没有单实例锁与停机验收，v2 列为 B1 必做项。

## 8. 交互契约（5 原语 + 三层披露）

| 原语 | 规格 | 复用 |
| :--- | :--- | :--- |
| 列表 | 筛选 / 批量 / 空态 / 稳定行身份 | 任务列表、用量表 |
| 详情抽屉 | 不新开页；Esc 返回焦点 | agent 详情 |
| 变更预览 | diff + 确认 + 回滚，所有写操作同一条管道 | `provider` 备份与漂移检测 |
| 状态徽标 | 健康 / 配额 / 失败分类 / 配对 | 健康度与通知状态 |
| 事件流 | 最近发生什么，可筛选可跳转 | `events` 队列 |

**三层披露**：L0 零配置可用（本地模型 / 自动发现 / 内置默认路由）→ L1 日常 → L2 专家（协议矩阵、表达式定价、middleware）收进「高级」并写明代价。

**不乱的可度量指标**（与 [整合主计划 §7.8](gateway-integrated-master-plan.md) 一致）：同义概念 0、每功能入口 1、
每页首屏 ≤7 控件、任意功能 ≤2 层可达、新页面准入三问。门禁化留到 B2。

## 9. 功能归位（154 项 + 脱敏 + 编排）

> 明细见 [整合主计划 §3](gateway-integrated-master-plan.md)（167 项市场原表）与 §6（去重映射）。**A-L 列合计 167 是原口径，去重后 154 项**；本节只给归位口径，
> 与 §1 总表一致，不另立分类。

| 功能域（A-L） | 项数 | 行（§1 总表） |
| :--- | ---: | :--- |
| A 协议与接口 | 20 | GW-03 → GW-11 |
| B 上游与渠道 | 16 | GW-01 |
| C 路由 | 15 | GW-04 → GW-12 |
| D 可靠性 | 16 | GW-06 → GW-12 |
| E 密钥与访问 | 14 | GW-13（令牌） |
| F 配额与计费 | 16 | GW-08 → GW-13 |
| G 缓存 | 11 | GW-15 |
| H 可观测与日志 | 14 | GW-08 → GW-14 |
| I 管理面 | 12 | GW-09 → GW-14 |
| J 治理与安全 | 12 | GW-17 / SEC-01 |
| K 扩展与生态 | 10 | GW-10 → GW-17 |
| L 运维与部署 | 11 | GW-09 / OPS-01 |
| 出站脱敏 | 8 类实体 × 3 策略 | SEC-02 |
| 客户端接管 | 40+ | GW-07 → GW-16 |
| 编排与门禁 | TASK-* | TASK 行（并行轨道 E） |

## 10. 交付批次

| 批次 | 目标 | 范围 | 验收 | 估算 |
| :--- | :--- | :--- | :--- | :--- |
| **B0**（已完成） | 底座 | 判定规则 1814 行 + 561 夹具；脱敏引擎 S1；本文 | 注册表 96 项、ci 92 项 + package 绿 | — |
| **B0.5**（✅ 已完成） | 需求可登记 | SEC-02、GW-11～17 已入 `registry.json`（45 需求 / 97 检查）；`sec02.redact` 进 fast+ci（12 条负例测试）；需求基线与测试矩阵同步补行；矩阵/状态重生成，pipeline 校验 valid | test-test-registry 23/23；sec02.redact 绿 | ✅ |
| **B1** 单机闭环 | 本机接上客户端即可中转 | 见 §10.1 | 见 §10.1 | 5-7 |
| **B2** 协议全矩阵 | 四协议互转 | 四协议非流式与事件级流式互转各覆盖 12 个跨协议方向和 4 个同协议方向。正文实时转发，工具参数按目标协议组装，无法保真表达的字段和语义显式拒绝。 | 本地 HTTP 桩矩阵与拒绝路径已通过。真实上游 E2E 待验 | 6-10 |
| **B3** 选路与接管（进行中） | 路由可信、Top-10 客户端可用 | **已落地**：六策略接 HTTP 入口、首字节前 fallback、429 冷却与连续失败摘除、条件规则与模型别名、接管适配器契约与 Codex 闭环、进程实例隔离的请求 ID。**待做**：意图路由、黏性、其余客户端适配 | 选路确定性、失败切换、条件解析、接管闭环各有负例与隔离变异 | 5-8 |
| **B4** 令牌与计费（进行中） | 多应用可用 | **已落地**：令牌四要素与分组、按账本执行预算**并加并发预留**、非流式用法入账、分档价格表（整数微单位）、按令牌账单导出。**待做**：币种与汇率、会话/项目维度计费、价格历史、跨进程预留 | 超限/超预算/超范围/并发越界/计价重复各有负例与隔离变异 | 4-6 |
| **B5** 观测与控制台（进行中） | 钱与问题都看得到 | **已落地**：分位/错误率聚合、阈值与告警去重、CLI stats、精确缓存、多模态能力登记、OTLP 导出接线（网关四项指标 + 未测量不发 0）、告警决策层（`gateway alert check`：紧凑规则解析、真窗口评估、复用通知事件类与文案预览，`delivered` 恒 false）。**待做**：告警**实际投递**（须走 `remote.Notifier.Dispatch` 并保留总开关/静默时段/仅离开时/节流四道门）、跨进程告警状态、Web 控制台、真实采集端验收、滑动窗口、多模态端点本体、语义缓存 | 分位/告警/缓存/模态/导出各有负例与隔离变异（本轮告警八条变异实测变红） | 4-6 |
| **B6** 治理与扩展（进行中） | 长期可运行 | **已落地**：治理平面开关与阶段声明（关掉即不生效）、配置变更审计（只记差异、敏感路径不落值）。**待做**：真实 body 改写与 transformer 链、MCP 网关、插件注册、团队权限与双轨日志 | 关掉 guardrail 门禁仍绿 → 红（已实测六处）；审计红线六处退化均实测变红 | 4-6 |
| **并行轨道 E** | 执行域补齐 | TASK-01～12；交互与视觉按 26 号 §6-§8（仍有效），不引用其平台顺序表 | 各需求既有验收 | 独立排期 |

### 10.1 B1 具体范围（可直接开工）

**上游预设 Top-10**：OpenAI、Anthropic、Google Gemini、DeepSeek、Moonshot(Kimi)、智谱 GLM、Qwen(DashScope)、MiniMax、Groq、Ollama/LM Studio（本地）。
每个预设只需 baseURL + 鉴权方式 + 模型列表来源；其余走「自定义 OpenAI 兼容端点」。

**令牌最小版**：`Authorization: Bearer <token>` 校验 + 模型白名单；不做 IP/过期/分组（B4 补全四要素）。

**协议范围**：只做 `POST /v1/chat/completions` 与 `GET /v1/models`；SSE **透传**（不转换）。
跨协议转换与 `/v1/messages`、`/v1/responses`、Gemini 入口全部留到 B2。

**账本**：单条 ≤2 KiB（超长截断并标记）、总量 ≤64 MiB 或 7 天、O_APPEND；**两段式**——intent 在响应头前 fsync，result 在流末写（§14.5）。

**桩上游 8 类用例**：非流式、流式、工具调用、客户端取消、首字节超时、429、5xx、畸形响应。

**安全**：SSRF（自定义 baseURL 拒绝内网/元数据地址）、TLS 校验不可关、请求体 16 MiB 上限、日志零密钥。

**生命周期**：单实例锁、SIGTERM 排空 ≤30s、配置热更失败回退上一版。

**不包含**：缓存、配额、多上游路由策略、客户端接管、Web 控制台。

## 11. 门禁与验收（ID 按新需求号重编）

| 批次 | 门禁 ID | 变异证据（必须能拒错） |
| :--- | :--- | :--- |
| B0.5 | `automation.registry`（既有）+ `sec02.redact`（新，挂 SEC-02） | 未登记的检查项被流水线拒跑（validate-registry 已实测） |
| B1 | `gw11.serve` `gw11.config` `gw08.ledger` `sec01.ssrf` `sec01.tls` `sec02.redact` | 放开 SSRF 白名单 → 红；账本写原文 → 红；关掉脱敏 → 红；账本丢一条 → 红 |
| B2 | `gw11.convert` `gw11.reject` `gw11.gemini` `gw11.stream` | `gw11.reject` 捕获能力门控、未知字段、未应答调用与收尾助手守卫被移除。`gw11.gemini` 捕获流式模式字段误写、路径模型缺失、part 互斥失效与 thoughts 用量漏记。`gw11.stream` 隔离实测六项失败：原样转发的终止信号被忽略、断流记成功、跨帧用量覆盖、客户端终止帧缺失、Gemini `finishReason` 被忽略、工具参数分片丢失 |
| B3 | `gw04.select` `gw12.fallback` `gw12.context` `gw07.adopt` | `gw04.select` 四处退化：权重恒等、暂停被忽略、账本与实际上游不一致、未知用量当 0。`gw12.fallback` 四处：任何失败都换候选、冷却不生效、连续失败不摘除、成功不清零。`gw12.context` 五处：忽略规则匹配、别名不改写模型、未知事实当作满足、别名环不拒绝、未解析名称当直连。`gw07.adopt` 四处：跳过路径校验、未知客户端回落、原生 profile 不拒绝、空 ID 也解析 |
| B4 | `gw13.token` `gw13.budget` `gw13.pricing` `gw13.bill` `gw13.reserve` | 预算不生效 → 红：令牌四要素六处、计费五处、并发预留（去掉预留闸后并发用例与两条预算用例同时变红）均实测变红 |
| B5 | `gw14.metrics` `gw14.stats` `gw15.cache` `gw03.multimodal` | 分位算错 → 红（六处）；缓存语义不等价 → 红（六处）；模态能力虚报 → 红（未实现模态标为支持、拒绝不点名协议、不可表达模态放行、未登记模态当支持，四处均实测变红） |
| B6 | `gw17.guard` `gw17.audit`（另计划 `gw10.middleware`） | 关掉 guardrail 门禁仍绿 → 红（六处）；审计把凭据值写进日志 → 红（敏感路径未识别、拆分不拦截、截断尾行、未知版本、空变更记录、拒绝后仍写记录，六处均实测变红） |

- 一个测试文件只归一个检查项；每个新门禁必须有负例或可编译变异。
- SSRF/TLS 属 SEC-01 边界，不另立 GW 号（审查意见）；`gw08.ledger` 沿用既有 GW-08（请求账本属用量），其余新门禁在 GW-11～17 / SEC-02 内。
- 证据分层：单元/门禁、桩上游、真实上游受控端点、跨平台 CI、原生验收分别记录。

## 12. 取舍与不做

| 不做 | 理由 |
| :--- | :--- |
| 多节点 / ClickHouse / Redis 共享限流 | 单机自托管，收益小 |
| OAuth/OIDC/passkey/2FA | 单用户场景 |
| 充值 / 返利 / 邀请 | 商业运营与本产品无关 |
| 云托管机器（Todos platform machine） | 需自营云 |
| 对抗式计费 | 不伪造 usage |
| 静默导入订阅登录态 | ADR 0009：显式授权 + 影响预览 |
| 改冻结夹具（561 条） | 唯一外部 oracle（BUG-029） |
| 重排 page key | 深链与回归绑在 key 上 |
| 把 154 项全做成一级入口 | 用 6 组 + 每页一个名词 |

## 13. 文档关系与下一步

| 文档 | 角色 | 状态 |
| :--- | :--- | :--- |
| **本篇 v3** | 主入口：总表 / 名词 / 架构 / 预算 / 批次 / 协议与生命周期补完（§14） | 当前 |
| [26 号](26-product-master-plan.md) | UI 风格、动效、交互闭环 | 品质章节有效；架构与平台章节被本文/ADR 0046 取代 |
| [整合主计划](gateway-integrated-master-plan.md) | 154 项明细与去重 | 输入 |
| [功能全景](gateway-feature-plan.md) | 167 项市场快照 | 输入（历史） |
| [脱敏子系统](redaction-subsystem.md) | 脱敏设计与 S1-S4 | 输入（子系统） |
| [需求基线](../spec/需求.md) / [需求状态](../需求状态.md) | 权威需求与状态 | 权威 |

**下一步**：B1 第一刀 `gateway/config`（schema + 校验 + 预览，无网络），然后 `gateway/ledger`、回环 `serve`、上游执行器（含 `redact` 接线）。


## 附录 B：go-core 包清单（按分层，v3 校正）

| 层 | 包（实际导入路径） |
| :--- | :--- |
| 纯判定 | `gateway`（矩阵/路由/条件/fallback/重试）、`tasks`、`tokens`、`agents`、`duration`、`cost`、`forecast`、`toolbudget`、`render`、`audit`、`report` |
| 编排（B1 新建） | `gateway/server`、`gateway/config`、`gateway/ledger` |
| 适配 | `provider`、`connections`、`remote`、`otlp`、`redact`、`mcp`、`internal/mcpconfig`、`skillspackage`、`skills`、`prompts`、`settings`、`events`、`plan` |
| 执行与平台 | `schedule`（`internal/schedule`）、`workspaces`、`projectauth`、`layout`、`layoutstore`、`cleaner`、`installed`、`sessionprobe`、`sessioncatalog`、`placement`、`chiefresource`、`update`、`capabilities`、`trees` |
| 外壳 | `go-desktop/internal/uiassets`、`go-desktop/cmd/agentisland`、`app/ui` |

> `internal/mcpconfig` 是 internal 路径；`plan` 只出现一次（Claude 方案采集）；`placement`/`chiefresource`/`update` 为漏列补入。

## 附：v1 → v2 修订对照（审查结论落地）

| 审查发现 | v2 处理 |
| :--- | :--- |
| 五套分类不闭环 | §1 一张总表（需求→域→组→页→包→批次） |
| Profile / Run / 客户端与 CONTEXT 冲突 | §3 改为「配置快照」「执行实例」「Agent 客户端」，并写明与档案/来源观测的关系 |
| 门禁 ID 与需求号错位（gw15.ssrf 等） | §11 重编；SSRF/TLS 归 SEC-01 |
| 模型两个 home、`report` 不是 page key | §4 模型只在模型目录；删 `report` 行；12→15 key |
| 账本分层自相矛盾 | §5.1 纯规则留 `gateway`，落盘放 `gateway/ledger` |
| 11 个名词偏多、四横切偏碎 | §3 收为 9 个；§2 收为 3 横切 |
| 无延迟/资源预算 | §6 初始预算 + 已知实现问题清单 |
| 「无请求零常驻」不成立 | §6 改写为可测的 idle CPU/RSS 预算 |
| 脱敏在关键路径双重扫描、hold 拖延首块且漏跨块实体 | §6 修法（SSE 事件边界切分、单遍、正则上界） |
| 账本实为全文重写 | §6 O_APPEND + 每请求 fsync + 轮转 |
| 缺并发/背压/停机 | §7 表格 + B1 必做 |
| B1 范围含糊 | §10.1 Top-10 清单、8 桩用例、令牌最小版、SSE 透传 |
| SSE 在 B1/B2 两处验收 | §10 B1 只透传，转换归 B2 |
| 执行域指向被作废的 26 号 | §10 并行轨道 E，并注明 26 号 §10 仍有效 |
| 重复 gateway-integrated §7.3-7.8 | 本文只留差异与决策，细则链接 |
| 包表错误（mcpconfig 路径、plan 重复、漏 placement/chiefresource/update） | §1 包列按实际路径校正 |

## 14. v3 补完：协议正确性、配置契约与生命周期（B1 前置）

> 第四轮定向审查（协议正确性 / 配置与运维）两路均判 FAIL，列出 12 项开工前置缺口。
> 本节逐条补完；补齐后 B1 才允许开工。v3 只加约束，不改 §0-§13 的结论。

### 14.1 JSON 协议感知脱敏（必须）

- `redact.Redact` 是**纯文本**替换。直接对请求体替换会把 JSON 数字（11 位手机号形态）
  变成 `[[PHONE_1]]` → **非法 JSON**；替换 key 会改变协议结构。
- **规则**：B1 在网关层做**协议感知脱敏**——解析 JSON，只对**字符串值**脱敏；
  key、数字/布尔/null、结构本身不动。敏感值若出现在 key 或数字字段里：**拒绝请求并给出明确原因**，
  不猜测、不强转字符串（强转等于篡改语义）。
- 非 JSON 负载（SSE 文本、form-data）才用纯文本路径，且按 SSE 事件边界切分（§5.3）。
- **占位符转义**：模型可能输出 `\[\[PHONE_1\]\]`；`Restore` 先归一约定转义形态再还原，
  代码块内原样保留。单测补：转义还原、JSON 字符串内还原、数字字段拒绝。
- **usage 与缓存**：账本记上游实报 usage，缺报记 unknown，不按脱敏后文本重算；
  占位符改变前缀可能降低上游 prompt cache 命中率——会话内确定性占位符（同值同号）是缓解手段，
  该代价写进 §6 预算说明，不隐瞒。
- **保留期对齐**：账本必须**独立可读**——即便映射已淘汰/过期，账本仍能用「类别 + 占位符」解释；
  映射缺失时明确标为「不可还原」，不丢记录。账本不依赖映射存活。

### 14.2 SSE 透传规格（B1 只透传，不转换）

| 项 | 规则 |
| :--- | :--- |
| `[DONE]` | 原样透传，必须是最后一个 payload；之后不得再有内容 |
| `event:` 类型 | `message` / `error` / 心跳注释行（`:` 开头）原样透传 |
| 末块 usage | 若上游给 `usage`，原样透传给客户端并记入账本；缺报记 unknown |
| `event: error` | 透传错误事件并记账为失败；不伪装成功 |
| 提前断流 | 没收到 `[DONE]` 就断开 → 能写 result 就写 `failed/interrupted`；写不进则由读取侧按孤立 intent 判 `incomplete`；通知事件流，不让客户端挂起 |
| 脱敏切点 | 按 SSE 事件边界（`\n\n`），事件内一次检测 + 替换 |

### 14.3 重试禁区（补 §7）

以下情况**禁止重试或 fallback**，即使错误分类允许：

1. 已向下游发出任何 tool_call delta（重试会重复执行工具）。
2. 已向下游发出部分正文（重试会重复计费/拼接回答）。
3. 请求非幂等（如任务型提交、图片生成已受理）。
4. 上游已计费（有 usage 或部分响应证据）。
5. 客户端已取消（ctx 取消后不重试）。

只有「首字节前的连接失败/429/5xx」才允许换候选，且与 §7 超时预算一致。

### 14.4 B1 配置最小字段表（开工契约）

```yaml
schema_version: 1                    # 必须有；单向迁移链；校验失败保留原字节并拒写
listen: { host: 127.0.0.1, port: 3425 }   # 默认只回环；显式配置
upstreams:
  - name: openai-main                # 稳定 ID
    base_url: https://api.openai.com/v1
    auth_ref: KEYCHAIN:openai-main   # 只存引用，不存明文（SEC-01）
    models: [gpt-5]                  # 或 models_from: list 端点
tokens:
  - id: local                        # 网关签发令牌
    hash: sha256:...                 # 只存哈希
    allow_models: ["*"]              # 最小版；B4 加配额/IP/分组
routes:
  - model: gpt-5
    strategy: smart                  # smart/order/rotate/usage/pace/weight
    members: [openai-main]
    conditions: []                   # Condition/Sticky 形状由 go-core/gateway 定义
redaction:
  enabled: true
  policies: { phone: pseudonym, id_card: pseudonym, secret: mask, person_name: off }
```

- 字段形状直接映射现有类型：`routing.go` 的 `Strategy`/`Candidate`、`protocol.go` 的 `Protocol`、
  `conditions.go` 的 `Condition`/`Sticky`。**不从零发明字段**。
- 凭据只写 `auth_ref`（钥匙串/环境变量引用），**禁止明文入库**（SEC-01）。
- schema 版本 + 单向迁移链；校验失败拒写并保留原字节（对齐 `provider/apply.go` 的备份/拒写惯例）。
- **单写者**：`gateway/config` 是唯一写入者。桌面壳与 serve 若要改配置，统一经同一进程的文件锁 + revision CAS；
  其余进程只读。跨平台锁（Windows 用 LockFileEx，不用 darwin 专用 flock）。
- 热更失败回退上一版并保留现场（配置 + 摘要），不静默重载。

### 14.5 账本与监听生命周期（补 §6/§7）

| 项 | 规则 |
| :--- | :--- |
| 记录形态 | **两段式**：`intent`（请求 ID、令牌、模型、路由、时间、脱敏计数）与 `result`（状态、耗时、上游 usage、错误分类）；同一 ID 两行，按序追加 |
| 崩溃语义 | 只有 `intent` 没有 `result` → 标 `incomplete`（不是成功、不是失败）；不重试、不推断；**判定发生在读账本时**，不依赖写盘 |
| 轮转配对 | intent 与 result 必须落在**同一** `ledger-<seq>` 文件：轮转只在无在途请求时发生，或把未收尾的 intent 复制到新段并标注 |
| incomplete 用量口径 | 记 **unknown**（不是 0），用量页单列不计入合计；B4 计费同样按 unknown 处理 |
| 记录 schema 版本 | 每条记录带 `v`；升级只读已知版本，未知版本隔离并拒绝服务，不清空 |
| 轮转文件 | `ledger-<seq>.jsonl`；完成后更新索引；保留 ≤64 MiB 或 7 天 |
| 磁盘满 | **响应头之前**失败 → 拒绝请求（503，不伪造成功）；**流中**失败 → 以 `event: error` 收尾，**不尝试写 result**（盘已满），崩溃/重启后按「intent 无 result」判 `incomplete`，绝不静默丢条目 |
| 启动校验 | 损坏段移入隔离目录 + 明确错误；不自动清空账本 |
| 导出格式 | JSONL（逐行记录）+ CSV 摘要（与既有用量导出一致） |
| health/ready | 仅回环 `/healthz`，无鉴权（不泄密）；返回 `{status, config_version, ledger_ok}`；ready 区分配置是否加载成功 |

### 14.6 跨平台（Windows 最小差异）

1. 监听：显式回环 TCP + 令牌鉴权（或具名管道）；**不用 unix socket**（`plan/receiver.go` 仅 macOS）。
2. CLI 支持 `ENV:<变量名>`。macOS 启用 cgo 时也支持 `KEYCHAIN:<账户>`，读取用户域默认钥匙串中的通用密码项目，服务名固定为 `com.agentisland.gateway.v1`，账户对应引用后缀。后台查询禁用交互，无法读取时拒绝转发。Windows DPAPI 和真实钥匙串生命周期验收仍待完成。
3. 文件锁：Windows `LockFileEx`，不用 darwin flock；临时路径走状态目录，不硬编码 `/private/tmp`。
4. 这些差异写进 B1 的验收边界：B1 先在 macOS 完成，Windows 仅做「不阻塞编译 + 差异清单登记」，
   完整验收在 Windows 阶段（26 号 §9 顺序仍有效）。

### 14.7 基准与门禁锁定（补 §6）

- **谁来测**：B1 新增 `gwbench` 基准文件（Go `testing.B`），不进 ci profile，单独跑；
  结果写入 run 证据，作为 B1 验收附件。
- **测什么**：`BenchmarkGatewayOverhead`（1 KiB，桩上游）、`BenchmarkRedact1MiB`（100 实体）、
  `BenchmarkRestore（5k 映射）、`BenchmarkTTFB`（首个 SSE 事件）、`BenchmarkIdleRSS`（无请求 5 分钟）。
- **门禁**：上述数字未达标 → B1 失败；基准文件缺失 → B1 blocked，不用「没跑就是过」。
- **锁定流程**：B1 实测后把 §6 初始预算改为实测锁定值，写进 `docs/workbench/redaction-subsystem.md` 与本节。

### 14.8 B1 Definition of Done（可逐条验收）

- [ ] `gateway/config` schema 与 §14.4 字段一致；版本/迁移/校验失败拒写有测试。
- [ ] `gateway serve` 只监听 127.0.0.1:port；单实例锁；SIGTERM 排空 ≤30s 后退出。
- [ ] `/v1/chat/completions` 与 `/v1/models` 可用；SSE 按 §14.2 透传，`[DONE]` 与 error 正确。
- [ ] 8 类桩用例全绿（非流式/流式/工具/取消/首字节超时/429/5xx/畸形）。
- [ ] JSON 请求只脱敏字符串值；数字/key 命中敏感值时拒绝；转义还原有测试。
- [ ] 账本：两段式（intent fsync → result）；崩溃后 intent 无 result 标 incomplete；磁盘满两时点行为有测试；§14.5 生命周期项齐；写原文即门禁变红。
- [ ] SSRF/TLS/请求体上限有负例；密钥在日志 0 出现。
- [ ] §14.7 五项基准跑完并达 §6 初始预算；未达标不得宣称 B1 完成。
- [ ] SEC-02/GW-11 已登记 registry，B1 门禁可挂且能拒错。

> **v3 总评口径**：本轮补完后，设计层面已知的开工前置缺口清零；剩余不确定性只来自
> 「预算须实测锁定」与「Windows 完整验收后置」——它们是**计划内的待办**，不是设计矛盾。

### 14.9 B2 已落地口径与按设计的拒绝（2026-11-29）

**已落地**。`gateway/convert` 用协议中立 IR 互转 Chat、Responses、Messages 和 Gemini。`gateway/server` 提供四类入口，上游按 `protocol` 选择。跨协议请求先转换，再脱敏并发送。应答无法转换时返回 502。同协议请求在关闭脱敏时逐字节转发，同协议应答保留原始字节。

**按设计拒绝（不是漏做）**：目标协议没有等价物、丢弃会改变语义或让上游拒收的输入一律显式失败；错误点名字段或能力，不回显字段值。

| 拒绝项 | 理由 |
| :--- | :--- |
| 未知字段（`seed`、`frequency_penalty`、`presence_penalty`、`logprobs`、`response_format`、`metadata`、`include` 等） | 严格解码；丢弃会静默改变输出或上游行为。错误报字段名，便于调用方自行移除 |
| `responses` 有状态字段（`store:true`、`previous_response_id`、`conversation`、`text.format`、`reasoning` 输入项） | 依赖服务端状态，无状态转换无法重建 |
| 思考设置（`thinking`、`reasoning.effort`） | 三族语义不同（预算 / 摘要 / 无），无等价映射 |
| `stop` → `responses`、`n>1`、远程图片 URL → `messages` | 目标协议没有该字段，或只接受 base64 |
| 收尾助手轮次（prefill） | chat 视为续写、messages 视为 prefill、responses 视为历史，互相改写会改变模型被要求做的事 |
| Gemini 的 `topK`、`thinkingConfig`、`candidateCount>1`、`fileData`、thought 内容、`MALFORMED_FUNCTION_CALL` 等未映射的 finishReason | Gemini 独有或没有中立等价物（B2 第三片已落地，其余方向可用） |
| 流式输出中的 Responses reasoning 或 annotations，Gemini thought 内容、签名或 grounding 元数据，以及多候选输出 | 跨协议时缺少可保真表达的增量事件。同协议保留上游事件 |

**Gemini 适配器的三条硬差异（B2 第三片，门禁 `gw11.gemini`）**：

| 差异 | 处理 |
| :--- | :--- |
| 模型与流式模式在 URL 路径（`models/{model}:generateContent` / `:streamGenerateContent?alt=sse`），不在 body | 引入 `convert.Facts{Model, Stream}` 承载；`emitGemini` 永不写 `model`/`stream` 字段（Gemini 没有这两个字段），由 `upstreamPath` 拼进 URL。Facts 传给「把这两项写在 body 里」的三族会被拒绝，避免调用方误以为生效 |
| `functionCall.id` 可省略，`functionResponse` 由 user 轮携带 | 优先沿用上游 ID，缺失时合成 `gemini_<turn>_<index>`。工具结果按 ID 优先配对，缺少 ID 时从尚未应答的同名调用中匹配 |
| `thoughtsTokenCount` 在 `candidatesTokenCount` 之外、却在 `totalTokenCount` 之内 | 输出计数 = candidates + thoughts，`reasoning_tokens` 回填 thoughts；`toolUsePromptTokenCount` 是**加性输入**类别，折入输入计数而不是拒绝——拒绝会让任何带工具的 Gemini 应答都不可用 |

入口：`/v1beta/models/{model}:generateContent` 与 `:streamGenerateContent`；客户端 key 除 Bearer 外支持 `x-goog-api-key` 头，**`?key=` 查询形式拒收**（凭据进 URL 会被日志与 referrer 带走）。body 里的 `model` 与路径不一致直接 400——不挑一个赢家。上游 Gemini 的 URL 由 `upstreamPath` 按 `models/{model}:{method}` 构造，流式追加 `alt=sse`（不加则回的是 JSON 数组而不是事件流）。

**跨协议流式**由 `gw11.stream` 验收。上游 SSE 事件解析为零个或多个 `Delta`，再按客户端协议生成事件。正文随增量转发。Messages 内容块、Responses 函数调用项与 Gemini `functionCall` 在收尾时按调用到达顺序输出完整参数。HTTP 矩阵验证四协议 12 个跨协议方向的正文、终止和用量，以及 4 个同协议方向的原始字节。

| 规则 | 做法 |
| :--- | :--- |
| 终止帧按协议判定 | Chat 用 `data: [DONE]`，Messages 用 `message_stop`，Responses 用 `response.completed` 或 `response.incomplete`，Gemini 用 `finishReason` 并继续读取可能随后到达的用量块。`response.failed` 和上游错误事件记为失败 |
| 断流不伪装成功 | 上游没给终止帧就断流：**不写客户端终止帧**、账本记 `interrupted`。写终止帧等于替上游宣称「答案完整」 |
| 无法转换的帧 | 写客户端协议的错误事件，账本记 `failed` |
| usage 跨帧合并 | Messages 在 `message_start` 报输入、`message_delta` 报输出，故多帧合并而不是后帧覆盖；合并结果记入账本，从未上报则账本留空（与零值区分） |

Chat 在流末尾才报告用量时，Messages 的 `message_start.input_tokens` 先写 0，实值随 `message_delta.usage` 补齐。Gemini 目标在调用参数组装完成后发出 `functionCall` 对象。真实上游 E2E 仍需单独验收。

**唯一记录的损失**：Anthropic 的 `tool_result.is_error` 只有 Messages 有字段。失败的工具结果照常转换、文本保留、回到 Messages 时标志还原；写入 chat/responses 时标志丢失。这是刻意选择——拒绝会让 Claude Code 在任何一次工具失败后整段对话不可用。

**门禁**：`gw11.convert`（十六格 + 应答转换）、`gw11.reject`（拒绝路径）。四处变异均实测使 `gw11.reject` 变红：短路能力门控、去掉 `DisallowUnknownFields`、去掉未应答调用守卫、去掉收尾助手守卫。

