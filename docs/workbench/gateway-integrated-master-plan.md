# 中转「大一统」模块：全功能解构、去重与整体大计划

> **与上一份计划的关系**：[gateway-feature-plan.md](gateway-feature-plan.md) 是市场快照 + 167 项功能表；
> 本篇按你的要求做三件更硬的事：**逐项目全量解构**（Magpie / New API / 网关生态 / 小工具 / Todos）、
> **跨项目去重**（同义功能合并成唯一功能项）、**可行性与整体大计划**（含与现有代码的融合点）。
> 仍然是**计划**：需求状态以 [`需求状态.md`](../需求状态.md) 与 registry 为准。

## 0. 一页结论

- **三个形态的真相**：Magpie 是「**客户端接管 + 订阅共享 + 本地网关**」三合一（40+ 个 agent 适配、
  订阅登录直接变 provider、手术式改配置）；New API 是「**多租户网关 + 计费 + 控制台**」
  （四协议 + Realtime WS + 全端点 + 渠道/令牌/分组/倍率 + 插件市场 + OAuth/passkey/2FA）；
  Todos 是「**Agent 编排 + 门禁**」（Chief 编排、agent 即团队成员、计划/审查双门禁、机器与调度）。
- **去重后**：上一份 167 项 + 本轮新增 49 项 − 跨项目重复 62 项 = **唯一功能项 154 项**，
  分布在 13 个域（原 12 域 + 新增「客户端接管」独立成域）。
- **本项目该走的路**：不是把 New API 的多租户商业面全搬（个人/单机不需要 ClickHouse、返利、
  多节点 SESSION_SECRET），而是「**Magpie 的客户端接管 + New API 的协议/令牌/账本内核 +
  Todos 的编排门禁**」三条腿，按 8 个阶段落地。
- **不杂乱的解法**（§7.3-7.9）：11 个名词单一归属 + 6 组导航（page key 零破坏）+ 模型四视图同源 + 5 个交互原语 + 三层渐进披露，配五条可度量指标。
- **可行性**：单机闭环（阶段 1-3）是**高可行**；四协议全转换与 40+ 客户端适配是**高成本、持续维护**；
  多租户/多节点/OAuth 套件是**低优先级**（个人场景收益小）。见 §8 的逐域评估。

## 1. 调研方法与证据

| 项目 | 版本/来源 | 证据层级 |
| :--- | :--- | :--- |
| Magpie | 固定提交 `743fcc0` 的 `docs/reference.md`（172KB 全文）+ README | **已抓取全文** |
| New API | 官方 README（英文，含 Capabilities / Protocols / Deployment 表） | **已抓取全文** |
| Todos | `todos.dev/docs/overview` | **已抓取页面** |
| LiteLLM / Portkey / OpenRouter / Cloudflare / Bifrost / gpt-load / uni-api / claude-code-router / Helicone | 官方文档/README 检索摘录 | 官方页/镜像摘录（见上一份计划 §2） |

> 纪律：`已抓取` 的页面按原文解构；`摘录` 的按功能族登记，落地前回本源核对。

## 2. Magpie 全功能解构（已抓取全文）

### 2.1 形态与界面

| 能力 | 事实 |
| :--- | :--- |
| 单二进制 | 带桌面约 30MB（Wails + 系统 webview，不打包浏览器）；仅终端 <30MB；macOS/Linux/Windows |
| 菜单栏面板 | 点图标下拉；同一屏也可作普通窗口打开；记住上次所在页 |
| 终端形态 | `magpie tui`：占用时同时提供网关（若 app/`magpie web`/`magpie serve` 未占用），状态行注明；退出即断连 |
| 其他入口 | CLI（`magpie visible`/`profiles` 等子命令）、`magpie web`、`magpie serve`、Docker |
| 视觉 | 纯 HTML + 系统 webview；品牌图标来自 lobehub/icons（无框架） |

### 2.2 客户端接管（40+ agent，逐文件逐字段）

> 这是 Magpie 最重的一块，也是把「一个入口换模型」做成产品的核心。按托管对象分三类：

| 类别 | 代表 | 接管内容与边界 |
| :--- | :--- | :--- |
| 配置文件型 | Claude Code `~/.claude/settings.json`；Codex `~/.codex/config.toml`；Gemini CLI；OpenCode；Goose；Crush；Cline；Qoder；Kimi Code；Qwen Code；mcode；Droid；Hermes；Devin；Pi；StepCode；omp；Command Code；fx；Snow CLI 等 | 只改一个 key（provider/model/effort/opus-sonnet-haiku 档位），注释/顺序/缩进保真、原子写；部分需重启客户端 |
| 桌面应用型 | Claude Desktop（第三方网关模式，Code 与 Cowork 走 magpie；subagent 模型）；Grok App；JetBrains Air（ACP）；Alma（本地 API） | 写多份位置（Windows MSIX 双写）；绑定 provider 组 + 目录；退出时只回滚自己写入的键 |
| IDE/插件型 | VS Code Chat（`chat.defaultModel` + Custom Endpoint 组，1.122+，无需 Copilot 登录）；VS Code Insiders / VSCodium（独立 token 区分用量）；Copilot JetBrains（`byok.json`，BYOK 计划）；Cursor CLI | 每 profile 一套（`User/profiles/<id>/`）；模型出现在 IDE 自带选择器；隐藏模型在同步后仍隐藏 |
| 特殊适配 | dsh（`cordis.patch.yml` + `.env` 的 `MAGPIE_GATEWAY_KEY` + 自身 credentials；web-search 行也可走网关）；Ante（网关对本机任意 token 放行，因为它不认证空 provider）；Mister Morph（Responses API `openai_response_compatible`）；T3 Code（provider 实例挂在 Claude Code 上） | 每家都有「为什么这样接」的约束（User-Agent 无标识、计费方式、API 形状）；这些约束正是适配成本所在 |

**能力要点**：连接/断开成对（断开只回滚自己写的键，用户原值恢复）；连接后模型出现在该客户端自己的选择器；
「模型被隐藏后同步仍隐藏」；部分客户端需重启、部分热生效——逐客户端登记。

### 2.3 配置手术（为什么不能简单覆盖）

- 只触碰**用户改的那一个键**；`settings.json` / `config.toml` / `opencode.jsonc` / `config.yaml` 的
  注释、键序、缩进全部保留；写入原子（临时文件 + 改名）。
- 已在本仓 GW-07 落地（最小字段写入、注释保真、外部漂移检测、预览备份）——**这块是复用而非重写**。

### 2.4 网关（一个端点服务所有 agent）

- 协议：OpenAI **chat completions**、OpenAI **Responses**、Anthropic **Messages**；转发到实际厂商；
  翻译含流式与 tool calls；所有 agent 指向 `127.0.0.1:3425/v1`。
- 订阅共享：登录 Claude Code / Codex（ChatGPT）/ Copilot 后，该登录**直接成为 provider**，
  其他 agent 通过网关用它的模型——不复制 token、不粘贴 key。
- Provider：**28 个预设**（Anthropic、OpenAI、Gemini、DeepSeek、Kimi、GLM、MiniMax、StepFun、Qwen、
  Baidu Qianfan、Tencent Cloud Token Plan、Huawei Cloud MaaS、Volcengine Ark、Mistral、Groq、Nous Portal、
  xAI、OpenRouter、Together、Fireworks、SiliconFlow、NVIDIA NIM、ModelScope、AiHubMix、PipeLLM、302.AI、
  Ollama、LM Studio）+ 自定义（名字 + baseURL）；**从不读 shell 环境变量里的 key**。
- 模型目录：有 key 时**问厂商要真实列表**；[models.dev](https://models.dev) 补名字/推理档位/无目录厂商的清单；
  过期后台刷新；Azure 部署保留自己的名字；可按 provider 选择暴露全部或部分。
- 每 agent 的模型清单：「Showing 5 / 32 models」逐项勾选；「Only models I pick」开关（后加的新模型默认不进），
  `magpie visible <agent> --only-picked` / `--show-new`；按名字直接请求的模型仍然可用。

### 2.5 Profiles 与用量

- Profiles：把**所有 agent 的设置**快照成一个名字，一键整体切换；正在使用的 profile 打勾；
  托盘按钮显示名字；`magpie profiles` 标 ✓。
- 用量：token/cache/reasoning/成本/配额/余额/上下文/会话分析；OTLP；区分「经网关」与「直连」避免双计。
- 账单、余额、订阅窗口（5 小时/周额度）——本机 magpie-quota 技能即查这些。

### 2.6 路由与可靠性（已移植到 `go-core/gateway/`）

- 路由组与策略：`smart` / `order` / `rotate` / `usage` / `pace` / `weight`；自动同名分组；嵌套组、循环与深度边界。
- 条件/意图：首规则、AND、项目/时间/图片/上下文条件；意图判定 + 超时/冷却/缓存 + 降级。
- 黏性：Auto / Session / Turn / Off / Strict；轮内一致；长上下文升级。
- fallback：账号/key 后接 provider；429 冷却；错误分类（认证/模型/内容/额度）；首字节前切换，流中失败不拼接。

### 2.7 扩展与运维

- 认证插件、middleware、Instructions / MCP / Skills、搜索 / 图像 / 视频、更新检查、WSL、预热、隐私模式；
  每个 provider/宿主/插件单独登记子能力（不能把「支持扩展」当全部完成）。
- 会话重定位：项目文件夹改名后，Claude Code 会话仍可用（`session-relocation`）。
- 单二进制、Docker、`serve` 常驻、`web` 本地控制台、TUI 兼职网关。

## 3. New API 全功能解构（已抓取 README）

### 3.1 能力总表（官方 Capabilities 原文归纳）

| 域 | 能力 |
| :--- | :--- |
| 模型接入 | OpenAI Chat Completions、Responses、Anthropic Messages、Gemini 四协议；流式、tools、reasoning、多模态（按上游支持） |
| 路由 | 模型映射、渠道优先级与权重、重试、**渠道亲和（channel affinity）**、多渠道多 key |
| 用量与成本 | 配额（quota）、**订阅（subscription）**、用量日志、缓存计费（cache accounting）、**表达式定价（按用量分档）** |
| 访问控制 | 用户、分组、**细粒度权限**、API key 限制；OAuth/OIDC、**passkey**、**2FA**、登录会话管理 |
| 异步任务 | 用 **JavaScript 插件**扩展 image/video/task API，含任务状态与产物获取 |
| Web 控制台 | 渠道与模型配置、用量与审计日志、**playground 试玩**；7 种语言 |

### 3.2 协议与端点（官方表格）

| 接口 | 端点 |
| :--- | :--- |
| OpenAI Chat / Responses | `POST /v1/chat/completions`、`POST /v1/responses` |
| Anthropic Messages | `POST /v1/messages` |
| Gemini | `POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent` |
| **Realtime / Responses WebSocket** | `GET /v1/realtime`、`GET /v1/responses`（WebSocket 升级） |
| 图像 / 音频 | `/v1/images/generations`、`/v1/images/edits`、`/v1/audio/speech`、`/v1/audio/transcriptions`、`/v1/audio/translations` |
| Embeddings / rerank | `POST /v1/embeddings`、`POST /v1/rerank` |
| 任务插件 | `POST /v1/tasks/{pluginKey}`、`GET /v1/tasks/{taskId}` + 插件自定义路由 |

**RelayKit**：四类文本协议之间的请求/响应/流式转换；官方明确「能力取决于渠道、上游模型与转换路径，
协议专属 tools/字段可能不能精确映射；WebSocket 需要兼容上游」——与本仓协议矩阵的「逐格标注」同一口径。

### 3.3 渠道与路由（渠道 = 上游接入点）

- 渠道字段：上游 key、可用模型、分组归属、优先级、权重、多 key、测试按钮。
- 路由行为：模型映射（换模型名）、优先级、权重、重试、**渠道亲和**（同一会话粘同一渠道）。
- 分组：渠道分组 × 用户/令牌分组，分组可带倍率。

### 3.4 令牌、用户与权限

- 令牌（API key）：额度、过期、模型范围、IP 限制；控制台签发与吊销。
- 用户体系：注册/登录（邮箱、OAuth/OIDC、passkey、2FA）、会话管理、分组、细粒度权限。
- 审计：登录与配置变更留痕（审计日志页）。

### 3.5 计费与账本

- 配额（quota）与订阅（subscription）两种账户形态；令牌级/用户级额度。
- 价格：**表达式定价**（按 usage 分档）、模型价格表、缓存 token 单独计费（与响应缓存区分）。
- 日志：每条记录模型、token、耗时、费用；支持**独立日志库**（MySQL/PG/**ClickHouse**）。

### 3.6 控制台与插件

- Web 控制台：渠道/模型/用量/审计/playground；模型广场（价格与可用性）；插件市场（安装状态）。
- 插件：JavaScript 插件接入异步任务 API（绘画/视频等），带任务状态与产物获取。

### 3.7 部署与运维

- 存储：SQLite / MySQL ≥5.7.8 / PostgreSQL ≥9.6；可选独立日志库（含 ClickHouse）。
- 缓存与限流：可选 Redis（多节点共享限流）。
- 多节点：共享 `SESSION_SECRET`、`CRYPTO_SECRET`；cookie Secure/Trusted URL；`TRUSTED_PROXIES`。
- Docker Compose：默认 New API + PostgreSQL + Redis。

## 4. 网关生态全量解构（9 家，按功能族）

| 项目 | 形态 | 独有能力（本表只列别家没有或更强的） |
| :--- | :--- | :--- |
| LiteLLM Proxy | SDK + 自托管网关 | 100+ provider 统一格式；Router 级 retry/fallback/多部署；virtual keys + teams + cost tracking + admin UI；Redis 缓存；guardrails；latency/usage 负载均衡 |
| Portkey | 网关 + guardrails | 语义缓存；**canary 灰度**；条件路由；MCP 连接；请求超时；预算（费用或 token）；小时/日/分钟限流（请求或 token）；virtual keys vault |
| OpenRouter | 托管聚合 | 按**有效价格/吞吐/TTFT/限流**实时择优；provider 偏好排序与回退；`:free` 变体；BYOK；**区域数据驻留**；视频 API 不跨 provider 重试 |
| Cloudflare AI Gateway | 云网关 | 边缘缓存；限流；**模型别名**；动态路由；分析（请求/token/费用）；全套餐可用 |
| Bifrost | Go 网关 | 加权路由多 key/provider；语义缓存；virtual keys + 预算；宣称 µs 级开销 |
| gpt-load | Go 透明代理 | **完整保留原生 API 格式**；key 池分组/轮换/失败恢复；加权负载均衡；高并发 |
| uni-api | 纯配置文件 | 无前端；四渠道加权/Vertex 区域级/round_robin/单渠道多 key；原生 tool use 与识图 |
| claude-code-router | 场景路由 | 按场景（后台/思考/长上下文/搜索/FIM/图像）路由；保留 tools/thinking/多轮上下文 |
| Helicone | 观测代理 | 请求日志、告警、报表、**HQL 查询**、会话聚合、团队层级 |

## 5. Todos（todos.dev）全功能解构

> **更正记录**：早先版本把「Tooldo」误当成产品名，分析了 tooldo.online（浏览器本地文件工具站）。
> 按用户口径，这里只指 **Todos**；Tooldo 小节与相关计数已删除（本版为更正版）。

### 5.1 产品形态与角色模型

- **Chief**：一个常驻编排会话，覆盖全部项目；自己**不写代码**，只做判断——梳理 backlog、决定什么该跑、
  派给哪个 agent、跟进回报；每个团队一个 Chief。
- **Agent**：团队里的 AI 成员 = 名字 + 角色描述 + runtime + 模型（+ 自己的 memory）；**不绑定机器**，
  有活时跑在任意在线空闲机器上，除非把该次运行钉到某台机器。
- **Workspace**：Chief 会话 + 看板同屏；看板四列 **Backlog / In progress / To confirm / Done**，
  顶部四段色环按活跃卡片数比例；Board overview 给出总数、各列计数与占比、`+N idle 7d+`、
  **Waiting on you / Running now / Failed**、当前筛选与一键清除。
- **To confirm 列**汇总所有停在门禁或出错的任务：待确认计划、待接受改动、失败运行、已回复/提问的研究类任务；
  「等你」的任务带琥珀色人形标，别人的任务带灰标 `Waiting on {name}`。
- **编辑两条路**：自己在 agent 页改，或让 Chief 改——两者写同一份配置、结果一致；改动需要团队管理员。

### 5.2 Agent 配置面（细节最值得借的一块）

- **Profile 卡**：头像/名字/角色描述可编辑；runtime、模型、**可复制的 agent ID**；
  底部统计条 **Memories / Skills / Base tokens / Age**——Base tokens 点开是**基础上下文分解**：
  系统提示、角色、memory、默认 skills、平台工具定义、connections、secrets 各占多少。
- **Overview 页**：In progress（在做的任务）；**Default configuration + 最多 8 个已存备用配置（runPresets）**，
  每行显示 runtime 徽标、模型、thinking 档位、（已知时）上下文窗口；「Move to top」把备用提为默认、
  旧默认降为第一个备用；可编辑/删除/新增配置。
- **按槽位选配置**：启动任务、Switch agent & machine、topic 的 Configuration and machine、以及通过 Chief，
  都可以为当前这一次运行挑任一已存配置——这是「一个 agent 多套模型组合」的落地方式。
- Default skills、connections、工具权限、分享卡（含二维码）都在同一个页面。

### 5.3 运行与机器

- **Machines claim runs**：机器抢运行，agent 不拥有运行；没有可用机器时**什么都不跑**。
- 自己的机器：装 desktop app 一键入队，或 `npm i -g @todos-dev/cli` + `tds start`；
  无头服务器用 `tds start --api-key <key> --team <id>` 非交互入队；
  `~/.tds/device.json` 已被别的账号占用时有明确处理步骤。
- 每台机器独立开关：**Builds**（认领 build/plan/AI review/Chief 轮次，默认开）、
  **Remote shell**（授权 agent 在本机执行命令，**默认关**）等；daemon 数秒内生效，无需重启。
- **Keep this computer awake**（默认开，macOS/Windows/Linux；CLI 同名开关）。

### 5.4 调度

- 四种形状：**每小时第 M 分 / 每天 H:M / 每周 D H:M / 一次性未来时刻**；
  一律按**本地时区的墙钟**求值（跨夏令时仍是 09:00）。
- 每条规则可覆盖 **Agent**（默认任务自己的 agent）与 **Machine**（默认 Automatic）。
- 可用自然语言让 Chief 建规则（「每天早上八点跑」）；Chief 只调度你明确要求的，自己想到的会先问。
- 触发语义：**从默认分支起一个全新 build，直接进 Building（不经过 plan）**，代码改动仍停在 **Review**；
  每轮都是新会话、不携带上一轮聊天；该知道的东西写进任务描述、skill 或已合入的仓库文件。

### 5.5 门禁与授权（本项目直接借鉴的部分）

- **Plan gate（Confirm）**：agent 写完计划停住等确认；**Review gate（Review）**：diff 完成再停等接受。
- 推进方式三种：点按钮、在任务对话里说（`confirm` / `LGTM, merge it`）、或**委托 Chief**
  （如「计划落地就确认」「审查过了就合并」「别问我，直接推进」）——全自动流。
- **工具开关默认关**：push 分支、merge 分支、打 tag、remote shell，逐个 agent 开。
- **Secrets 默认关**：团队/项目 secrets 按 agent 注入环境变量；Chief 只有在管理员明确要求时才开工具或 secret，
  **绝不主动授权**。

### 5.6 与中转模块的关系（借什么、不借什么）

- **借**：危险开关默认关（网关侧同样默认关 middleware/guardrails）；门禁「停下来等人」的语义
  （对应预算超限/高风险请求的人工确认）；**按槽位选配置**（对应网关的多令牌/多 profile）；
  **Base tokens 分解**（对应网关的上下文预算估算）；调度按本地墙钟（既有 TASK-08 已实现）。
- **不借**：云平台机器（Pro 托管）、团队协作计费面——单机不做；网关不需要 Chief 这种编排角色。
- **映射**：TASK-01～TASK-12 已按 Todos 对齐；网关模块只吸收上表四条默认值，不重复设计任务系统。

## 6. 跨项目去重（同义功能合并）

> 去重规则：**同名不同实现**合并为一项并在实现说明里保留各家取舍；**同名但语义不同**（如「缓存 token 计费」vs「响应缓存」）分开；
> 只出现在单一项目且与个人单机场景无关的（返利、邀请、云托管套餐）标「不做」。

| 重复功能（来源） | 合并后唯一项 | 采纳决策 |
| :--- | :--- | :--- |
| 模型映射（one-api/New API）、模型别名（Cloudflare）、客户端模型映射（Magpie）、自定义模型 ID（Magpie） | **M1 模型别名链** | 做：对外稳定名 → 内部真模型 → 渠道；不重建请求体（避免 one-api 的字段丢传问题） |
| 令牌额度/过期/模型/IP（one-api）、API key restrictions（New API）、virtual keys（LiteLLM/Portkey/Bifrost） | **A1 虚拟令牌四要素 + 预算** | 做：额度/过期/模型/IP 为基础，预算与限流为扩展 |
| 用户分组（one-api）、groups（New API）、teams（LiteLLM）、workspaces（Portkey） | **A2 分组与配额域** | 单机版做「令牌分组」；团队/工作区标 P2 |
| 渠道权重（one-api/New API）、渠道加权（uni-api）、weighted routing（Bifrost）、`weight`（Magpie） | **R1 加权路由** | 做：与六策略统一在路由层 |
| 渠道优先级（one-api/New API） | **R2 优先级分层** | 做：与 `order` 策略合并 |
| 渠道亲和（New API）、会话黏性（Magpie Auto/Session/Turn/Strict） | **R3 亲和与黏性** | 做：同一机制两个名字 |
| 重试/fallback（LiteLLM/Portkey/CF/Bifrost/Magpie/one-api） | **D1 首字节前 fallback** + **D2 流中失败不拼接** | 做：两段语义分开验收 |
| 语义缓存（Portkey/Bifrost）、精确缓存（CF/LiteLLM/New API） | **G1 精确缓存** + **G2 语义缓存** | 先精确（零依赖）后语义（需嵌入） |
| 用量日志（New API）、请求日志（Helicone）、分析（CF） | **H1 请求账本** | 做：一条记录承载状态/耗时/模型/token/费用/渠道 |
| Web 控制台（New API/LiteLLM）、playground（New API）、TUI/CLI（Magpie） | **U1 多界面（CLI/TUI/Web/托盘）** | 分界面实现，能力矩阵登记（GW-09） |
| OAuth/OIDC/passkey/2FA/会话管理（New API） | **A3 多人登录套件** | P2/不做：单机无此需求 |
| ClickHouse/独立日志库/Redis 共享限流/多节点 SESSION_SECRET（New API） | **L1 多节点部署** | P2/不做：单机 SQLite 或内存足够 |
| 订阅共享（Magpie：Claude/Codex/Copilot 登录即 provider） | **C1 订阅登录共享** | 做但强约束：显式授权 + 影响预览（ADR 0009） |
| 每月模型清单（Magpie）、模型广场（New API） | **B1 模型目录与能力登记** | 做：vendor 列表 + models.dev 补名 + 价格 |
| 计划门禁/审查门禁/工具开关/Secrets（Todos） | **X1 编排门禁** | 已有 TASK 系列承接；网关侧只借「危险开关默认关」 |
| 图像/音频/嵌入/rerank/任务插件（New API/LiteLLM） | **P1 多模态端点族** | 做（P2 优先级）：端点形态统一、能力逐格标注 |
| Realtime/Responses WebSocket（New API） | **P2 实时语音通道** | P2：依赖上游支持，先登记不支持 |
| 表达式定价/订阅账户（New API） | **F1 定价模型** | 单机做分档价格表；订阅账户标 P2 |
| 渠道测试（New API）、健康检查（gpt-load） | **B2 渠道探测与健康** | 做：测试按钮 + 周期健康 + 摘除 |
| 日志检索（New API）、HQL（Helicone） | **H2 日志查询** | 做简化版筛选；HQL 不做 |
| 会话聚合（Helicone） | **H3 会话视图** | 复用既有任务/会话模型 |

### 6.1 去重结果

| 项 | 数量 |
| :--- | :--- |
| 上一份计划（gateway-feature-plan）功能项 | 167 |
| 本轮新增（Realtime WS、images/edits、audio×3、embeddings、rerank、tasks 插件、passkey/2FA/OIDC、审计、渠道亲和、表达式定价、订阅账户、ClickHouse、Redis 限流、多节点、模型广场、playground、7 语言、插件市场、40+ 适配、会话重定位、MSIX 双写、per-profile 配置、only-picked 可见性、订阅共享、canary、区域驻留等） | +49 |
| 跨项目重复合并 | −62 |
| **唯一功能项** | **154** |

> 154 项仍是「目标口径」，不是承诺全部做完；分期见 §9，取舍理由见 §8。

## 7. 整合为一个模块：Gateway Hub

```
                    ┌──────────── 界面层 U1 ────────────┐
                    │  CLI · TUI · Web 控制台 · 托盘 面板 │
                    └───────────────┬───────────────────┘
       ┌────────────────────────────┴────────────────────────────┐
       │                      配置层（YAML/JSON + 校验/预览/热载）    │
       ├──────────────┬──────────────┬──────────────┬─────────────┤
       │ 渠道层        │ 协议层       │ 路由层       │ 鉴权层       │
       │ 预设/自定义   │ 4 原生+12 转 │ 六策略       │ 虚拟令牌     │
       │ 多 key 池     │ 流式/工具    │ 条件/意图    │ 预算/限流    │
       │ 健康/目录     │ 多模态端点   │ 别名/灰度    │ 调用方认证   │
       ├──────────────┴──────────────┴──────────────┴─────────────┤
       │                    执行层（超时/重试/fallback/冷却）        │
       ├──────────────────────────────────────────────────────────┤
       │            账本层（请求日志·费用·脱敏·导出·告警）           │
       ├────────────────────────┬─────────────────────────────────┤
       │ 接管层（40+ agent 适配，订阅共享）                        │
       └────────────────────────┴─────────────────────────────────┘
```

### 7.1 与现有代码的融合点

| 层 | 复用现有 | 新增 |
| :--- | :--- | :--- |
| 决策（路由/条件/fallback/重试/协议矩阵） | `go-core/gateway/`（1814 行 + 561 夹具） | 无 |
| 配置存储 | `go-core/provider/`（原子写、备份、掩码、漂移检测） | 渠道/令牌 schema（`gwconfig`） |
| 用量与账本 | `go-core/tokens/`、`go-core/otlp/` | 请求级账本（`gwledger`） |
| 事件与通知 | `go-core/events/`（队列/持久化）、`go-core/remote/` | 网关告警事件 |
| 客户端接管 | GW-07 已有（最小字段/备份/漂移） | 40+ agent 适配表逐步扩 |
| 桌面界面 | `go-desktop/internal/uiassets`（命令分发 176 命令） | 中转页命令 |
| 守护/服务 | 桌面进程内 | `gateway serve` 独立子命令（回环） |

### 7.2 硬边界（同一套，不打折）

- **凭据**：只从钥匙串/环境变量读取；日志零密钥；订阅登录共享需显式授权与影响预览（ADR 0009 / 0038）。
- **出站脱敏**：可逆假名化引擎见 [redaction-subsystem.md](redaction-subsystem.md)（`go-core/redact`），接在上游执行器之前。
- **网络**：自定义 baseURL 走 SSRF 校验（拒绝内网/元数据地址）；上游 TLS 校验不可关；请求体大小上限。
- **正确性**：协议转换逐格标注；不可逆组合显式拒绝（宁可不转，不静默降级）；流中失败不拼接。
- **对拍**：561 条冻结夹具不改；新增能力新增夹具（BUG-029）。
- **不做**：对抗式计费、伪造 usage、云托管套餐、返利/充值。

### 7.3 概念收敛：11 个核心名词，每个只有一个家

> 杂乱的第一来源是**同义名词**：channel / provider / upstream / 渠道 / 连接 / 站点说的是同一件事，
> token / key / 令牌 / 访问密钥也是。做法：只认 11 个名词，其他叫法一律映射过去，
> 每个名词只有一个「主页」，别的页面只能引用 ID + 跳转。

| 名词 | 定义 | 唯一 home（页面） | 各工具的叫法（映射到左列） |
| :--- | :--- | :--- | :--- |
| **客户端** Client | 被接管的 agent 程序 | 客户端 | Magpie 的 agent 行 / 各工具名（Codex、Claude Code…） |
| **上游** Upstream | 外部模型服务端点 | 中转 · 上游 | channel（one-api/New API）、deployment（LiteLLM）、upstream（gpt-load）、provider（Magpie 的厂商） |
| **渠道** Channel | 上游 + 凭据 + 模型集 + 策略参数 | 中转 · 上游详情 | channel、渠道、model list（LiteLLM） |
| **模型** Model | 目录项（能力/价格/上下文） | 中转 · 模型目录 | model、models.dev entry、模型广场 |
| **路由** Route | 组 + 策略 + 条件 | 中转 · 路由 | routing group、Router、smart/order/rotate… |
| **令牌** Token | 访问凭证 + 配额/模型/IP 范围 | 中转 · 访问令牌 | API key（New API）、virtual key（LiteLLM/Portkey）、令牌 |
| **请求** Request | 一次模型调用 | 用量 · 请求日志 | request、invocation、调用 |
| **运行** Run | 一次任务执行 | 任务 · 运行详情 | build（Todos）、run、attempt |
| **预算** Budget | 费用/用量上限（可带告警） | 用量 · 预算 | quota、budget、额度 |
| **事件** Event | 状态变化 / 告警 / 交付结果 | 概览 · 事件流 | alert、notification、log event |
| **配置快照** Profile | 某一时刻整体配置的可回滚快照 | 设置 · 配置快照 | profile（Magpie）、配置、preset（注意：runPresets 是**运行**预设，不是配置快照） |

**四条规则**：

1. 每个名词只有一个 home；其他页面**引用 ID + 跳转**，不得复制编辑入口。
2. 新功能必须声明「我落在哪个名词的哪个属性/动作/视图上」，声明不了就不做。
3. 术语表进 `CONTEXT.md`（本轮只登记建议，不改口径正文）。
4. 同一名词的多个 scope 用**视图切换器**，不是多份配置（见 7.5）。

### 7.4 信息架构：分组，而不是重排（page key 零破坏）

现状是 12 个平铺页（`app/ui/js/navigation.js:5`），深链与浏览器回归都绑在这些 key 上
（`localStorage agentisland.workbench.page`、`boot-route`、`test-go-desktop-*.mjs`）。
因此**不改 key，只加 `group` 字段**：导航按 6 组渲染（`views.js` 现有「管理」分隔符扩成组头，可折叠），
旧 key 永久保留为别名，新 key 只增不改。

| 组 | 现有 key | 新增 key | 这组只回答一个问题 |
| :--- | :--- | :--- | :--- |
| **概览** | `overview`、`sessions` | — | 谁在跑、花了多少、哪里坏了 |
| **客户端** | `provider`（模型与连接）、`agents` | — | 哪个客户端被接管、用哪个模型 |
| **中转** | — | `gateway`（上游与路由）、`tokens`（访问令牌）、`logs`（请求日志） | 请求怎么走、给谁发过令牌 |
| **任务** | `todo`、`tasks`、`schedules` | — | 什么在等我确认、什么在跑 |
| **用量** | `tokenAnalytics`、`report` | — | 钱花在哪、省了多少 |
| **系统** | `workspaces`、`windows`、`remote`、`settings` | — | 环境、通知与偏好 |

- 组头可折叠，状态记在 localStorage（与现有折叠行为一致）。
- 快速导航（`views.js` 的 aliases）扩到新 key：`gateway` 的别名含「上游 渠道 路由 协议」，
  `tokens` 含「令牌 key 配额」，`logs` 含「请求 日志 延迟」。
- **首屏每页只放 7 个以内的控件**，其余进抽屉或「高级」。

### 7.5 四视图同源：模型只存一份

同一个「模型」在四处出现，容易变成四份配置——这是第二个杂乱源。做法：**单一数据源 + scope 切换器**。

```
模型目录（有什么：能力/价格/上下文）
   └─ 渠道视图（这个渠道能提供什么）      ← 只读引用 + 「去目录编辑」
        └─ 令牌视图（这个令牌允许什么）   ← 只读引用 + 「去令牌编辑」
             └─ 客户端视图（这个客户端显示什么） ← 只读引用 + 「去客户端编辑」
```

- 编辑永远发生在**数据源那一层**（目录 / 渠道 / 令牌 / 客户端各自的 home），其他层只读 + 跳转。
- 统一用同一个「模型选择器」组件（搜索 + 能力过滤 + 批量），四个 scope 传不同参数。
- 令牌的模型白名单用**通配符**表达（uni-api 的做法），避免逐条勾选造成长列表。

### 7.6 交互原语：五个组件覆盖全部页面

| 原语 | 用途 | 复用点 |
| :--- | :--- | :--- |
| 列表（筛选/批量/空态） | 上游、令牌、模型、请求、运行 | 现有任务列表与用量表 |
| 详情抽屉 | 任一实体的详情，不新开页 | 现有 agent 详情 |
| 变更预览（diff + 确认 + 回滚） | 所有写操作 | `go-core/provider` 的备份/漂移检测 |
| 状态徽标 | 健康 / 配额 / 失败分类 / 配对 | 现有健康度与通知状态 |
| 事件流 | 最近发生了什么（可筛选） | `go-core/events` 队列 |

**三层渐进披露**：L0 零配置就能用（本地模型 + 自动发现 + 内置默认路由）；L1 日常（选模型、开关、看额度、排障）；
L2 专家（协议矩阵、表达式定价、middleware、多节点）收进「高级」折叠，并在开启时写明代价。

### 7.7 三形态各自承载什么（island / sidebar / workbench）

| 形态 | 只放 | 绝不放 |
| :--- | :--- | :--- |
| 灵动岛 `shell=island` | 谁在跑、最近事件、一键切模型 | 任何配置、任何 L2 |
| 侧边栏 `shell=sidebar` | 会话 / 任务 / 待办 三视图 + 跳转 | 中转、用量详情 |
| 工作台 `shell=workbench` | 完整 6 组导航 | — |

规则：**同一个名词在不同形态是不同详略的同一视图**，不是三套实现；island/sidebar 只做只读 + 快捷动作。

### 7.8 不杂乱要可度量（约定，下一轮再门禁化）

| 指标 | 目标 | 检查方式（当前） |
| :--- | :--- | :--- |
| 同义概念数 | 0 | 术语表 × UI 字符串对照（新增文案时人工过一遍） |
| 每功能入口数 | 1 | 功能 → home 表：其他入口只能跳转 |
| 每组首屏控件数 | ≤ 7 | 评审时数 |
| 任意功能可达层数 | ≤ 2（组 → 页 → 抽屉） | 走查新页面 |
| 新页面准入 | 必须回答「哪个名词 + 哪个旅程步骤 + 现有页为什么放不下」 | 评审清单 |

> 这五条先作为**评审约定**（写进本节）；要变成门禁需在 `registry.json` 登记检查项与测试文件，
> 按既有规则一个测试文件只归一个检查项。

### 7.9 迁移路径（增量、可回退、每步跑回归）

1. **加分组**：`workbenchPages` 增补 `group` 字段 + 组头渲染（不新增页面、不改 key）→ 跑 `test-go-desktop-*.mjs`。
2. **加三个新 key**：`gateway`、`tokens`、`logs`，先用列表/抽屉原语接静态数据 → 浏览器回归扩一条深链用例。
3. **模型四视图**：先做只读聚合（目录汇总到渠道/令牌/客户端视图），再把编辑收口到各自 home。
4. **深链兼容**：旧 key 永久当别名；`boot-route` 增 `gateway`/`tokens`/`logs`，旧深链不改。
5. **每步验收**：`go -C go-desktop test ./...` + 对应 `.mjs` 回归 + 深链用例；任何一步失败就停在这一步，不回退成「重排页面」。

## 8. 可实施性评估

| 域 | 规模 | 风险 | 依赖与前置 | 建议 |
| :--- | :--- | :--- | :--- | :--- |
| 配置层（schema/校验/预览/热载） | M | 低 | 无 | **先做**（第一批就绿） |
| 渠道层（预设/多 key/健康/目录） | L | 中（预设维护量） | 配置层 | 做 Top-10 预设 + 自定义端点 |
| 协议层（4 原生 + 12 转换） | XL | **高**（正确性） | 渠道层 | 分两步：先原生透传，再逐格转换 |
| 多模态端点（images/audio/embeddings/rerank/tasks） | L | 中 | 协议层 | P2；先登记能力再实现。已落地首片：images/generations、embeddings、audio/speech（gw15.endpoints），multipart 三族与 rerank/tasks 仍未做 |
| Realtime WS | M | 高（上游差异） | 协议层 + WS 基础设施 | P2；先显式不支持 |
| 路由层（六策略/条件/意图/黏性/别名/灰度） | L | 中 | 决策规则已有 | 策略真实化是重点 |
| 执行层（超时/重试/fallback/冷却/熔断） | M | 中 | 渠道层 | 与决策规则对拍 |
| 鉴权层（虚拟令牌/预算/限流） | M | 中（安全） | 配置层 + 账本 | 令牌四要素先做 |
| 账本层（日志/费用/脱敏/导出） | M | 中（脱敏红线） | 执行层 | 与 tokens 去重口径 |
| 界面层（CLI/TUI/Web/托盘/playground） | L | 低-中 | 各层 API | CLI 优先，Web 后置 |
| 接管层（40+ agent） | XL | **高**（持续维护） | GW-07 | 分层：Top-10 + 通用 OpenAI 兼容路径 |
| 多租户/多节点/OAuth 套件 | XL | 高 | 全部 | 不做（个人场景） |

### 8.1 成本与维护的诚实结论

- **协议转换**是正确性风险最高的部分：12 个有向组合 × 特性矩阵（流式/工具/推理/用量/取消），
  参考 Redis/LiteLLM 的做法——**逐格用例 + 不可逆显式拒绝**，不追「看着能跑」。
- **40+ 客户端适配**是运营成本最高的部分：每家都在变（VS Code 1.122+、Copilot BYOK 计划、MSIX 路径）；
  分层策略：Top-10 深度适配 + 其余走「通用 OpenAI 兼容 provider」一条路，避免长尾拖垮维护。
- **订阅登录共享**法律与条款风险由用户承担，产品侧只做「显式授权 + 影响预览 + 可诊断」，
  不做静默导入（ADR 0009）。

## 9. 整体大计划（8 个阶段）

> 计量单位：**轮次** = 一次会话级交付（改代码 + 门禁 + 文档 + 提交），不是日历承诺。
> 每阶段完成定义：功能实现 + 需求登记 + **能拒错的门禁**（含变异证据）+ 文档同步。

### 阶段 0：已完成的底座

- `go-core/gateway/`：协议矩阵、六策略、条件/意图、fallback、重试（1814 行 + 561 条冻结夹具）。
- 两份计划文档（市场快照 + 本篇整合主计划）。
- **未完成**：没有任何可运行的中转服务（本阶段之后的全部工作都建立在此）。

### 阶段 1：单机闭环（P0，约 3-5 轮）

- **范围**：配置 schema + 回环 serve + OpenAI Chat 原生透传 + Top-10 渠道预设 + 自定义端点 +
  密钥来源（钥匙串/环境变量）+ 请求账本（脱敏/容量）+ SSRF/TLS/大小上限 + CLI `gateway serve` + 单实例锁 + 优雅关闭。
- **交付物**：`agentisland gateway serve --config <path>` 起一个只监听 127.0.0.1 的 OpenAI 兼容端点；
  `curl` 即可完成一次流式对话；账本逐条可查；密钥在日志中零出现。
- **验收**：桩上游上的 8 类用例（流式/非流式/工具/取消/超时/429/5xx/畸形响应）；
  配置校验拒绝未知字段、SSRF 内网地址、超大请求；单实例锁拒绝第二个进程；SIGTERM 后无残留连接。
- **门禁**：`gw11.serve`、`gw11.config`、`gw11.ledger`、`gw15.ssrf`、`gw15.tls`（各带负例/变异）。
- **风险**：低。这一段不依赖任何上游真实服务（全部桩）。

### 阶段 2：协议全矩阵（XL，约 6-10 轮）

- **范围**：12 个有向转换组合逐格实现；tools / reasoning / usage / cancel 归一；不可逆组合显式拒绝；
  新增转换夹具（不动旧夹具）。
- **交付物**：四协议互转的转换层（RelayKit 式）+ 逐格能力标注与用例；`/v1/messages`、`/v1/responses`、
  Gemini 入口。
- **验收**：每格至少一个正例 + 一个拒绝例；`usage` 归一含 cache/reasoning token；流式首字节与结束语义正确；
  取消传播到上游。
- **门禁**：`gw03.convert`（逐格对拍）、`gw03.reject`（不可逆组合拒绝）。
- **风险**：**最高**。缓解：先原生透传（阶段 1 已完成 chat），再一个组合一个组合地做，不批量上。

### 阶段 3：路由与可靠性真实化（L，约 4-6 轮）

- **范围**：六策略接真实渠道模型（权重/额度/健康）；条件/意图/黏性接上下文来源；模型别名链；
  fallback/冷却/健康探测/摘除；渠道测试按钮（CLI 先）。
- **交付物**：给定配置与健康状态，选路确定性可复现；429 后冷却并自动恢复；渠道故障摘除与回补。
- **验收**：选路用例（权重分布、order、rotate 循环、usage 额度、pace）；fallback 只在首字节前；
  流中失败不拼接不双计。
- **门禁**：`gw04.select`、`gw06.fallback`、`gw05.context`。
- **风险**：中。依赖阶段 1 的渠道模型与阶段 2 的错误分类映射。

### 阶段 4：令牌、配额与计费（L，约 4-6 轮）

- **范围**：虚拟令牌四要素（额度/过期/模型/IP）+ 分组 + 价格表（分档）+ 预算执行点 + 令牌级账本 + 导出。
- **交付物**：多应用/多机器可各拿一个令牌；超预算/超额度/超模型范围各有明确拒绝；账本按令牌隔离。
- **验收**：拒绝路径各有负例；价格变更只影响新请求；与 `go-core/tokens` 去重口径（经网关 vs 直连）。
- **门禁**：`gw08.pricing`、`gw08.budget`、`gw08.token`。
- **风险**：中（安全面）。不伪造 usage；不追「与账单对不上算赚」。

### 阶段 5：可观测与管理面（L，约 4-6 轮）

- **范围**：日志查询/筛选、延迟分位、错误率、告警接既有通知体系、OTLP/Prometheus（可选）、
  CLI/TUI/Web 控制台（先 CLI，再 Web）、playground。
- **交付物**：一屏看清「谁在什么时候用哪个渠道花了多少」；慢请求可诊断。
- **验收**：分位计算与样本数口径；告警去重；Web 与 CLI 能力矩阵一致。
- **门禁**：`gw13.metrics`、`gw13.alert`、`gw09.matrix`。
- **风险**：低-中。

### 阶段 6：多模态与缓存（L，约 4-6 轮）

- **范围**：images（generations/edits）、audio（speech/transcriptions/translations）、embeddings、rerank、
  任务型插件端点；精确缓存（默认关）+ 语义缓存（P2）；缓存旁路/隔离/失效/节省统计。
- **交付物**：多模态端点可用且能力逐格登记；缓存命中可验证不改变语义。
- **验收**：缓存前后响应等价（限定可逆转换）；跨令牌不串；模型版本变更触发失效。
- **门禁**：`gw12.cache`、`gw03.multimodal`。
- **风险**：中。Realtime WS 单独评估（先显式不支持）。

### 阶段 7：客户端接管与订阅共享（XL，约 6-10 轮）

- **范围**：Top-10 agent 深度适配（Claude Code / Codex / Gemini CLI / OpenCode / VS Code Chat / Cursor /
  Zed / Copilot CLI / mcode / Qoder）+ 其余走通用 OpenAI 兼容路径；订阅登录共享（授权门控）；
  profiles 扩展（快照全部 agent）；会话重定位。
- **交付物**：一个面板切换所有 agent 的模型；订阅登录可见为 provider（需显式授权）。
- **验收**：每客户端「连接→改字段→断开→原值恢复」闭环；注释/顺序保真；Windows 路径/MSIX 双写；
- **门禁**：`gw07.adopt`（逐客户端夹具）、`gw07.profile`。
- **风险**：**运营成本最高**。缓解：Top-10 深度 + 通用路径兜底，长尾不承诺。

### 阶段 8：治理与可选企业面（M，约 4-6 轮）

- **范围**：guardrails 钩子、middleware/transformer 注册、MCP 网关、审计日志、PII 脱敏导出；
  多节点/OAuth/passkey/2FA/ClickHouse **明确不做或仅登记**。
- **交付物**：治理开关默认关，打开有代价说明；插件注册机制稳定。
- **验收**：治理项「关掉它门禁就红」的变异证据；插件失败降级明确。
- **门禁**：`gw15.guard`、`gw10.middleware`。
- **风险**：中（安全面）。

### 9.1 里程碑

| 里程碑 | 判定标准 | 阶段 |
| :--- | :--- | :--- |
| M1 单机可用 | `gateway serve` + 账本 + 安全门禁全绿 | 1 |
| M2 协议全矩阵 | 12 组合逐格通过，不可逆组合显式拒绝 | 2 |
| M3 选路可信 | 六策略确定性 + fallback/冷却有桩证据 | 3 |
| M4 多应用可用 | 虚拟令牌 + 预算 + 令牌账本隔离 | 4 |
| M5 可观测 | 分位/错误率/告警 + CLI 控制台 | 5 |
| M6 多模态与缓存 | 端点族可用；缓存语义等价 | 6 |
| M7 客户端接管 | Top-10 客户端闭环 | 7 |
| M8 治理 | guardrails/middleware + 审计 | 8 |

### 9.2 估算与不确定性

- 总轮次估算 **35-55 轮**（AI 辅助、单主线）；阶段 2 与阶段 7 的方差最大（协议正确性 / 客户端漂移）。
- 不承诺日历时间；每轮按「功能 + 门禁 + 文档 + 提交」收尾，随时可停在一个可用状态。
- 若只做 M1-M3（单机可用 + 协议矩阵 + 选路），**约 13-21 轮**，已能替代 Magpie 的核心网关价值。

## 10. 与既有文档的关系与下一步

| 文档 | 定位 |
| :--- | :--- |
| [gateway-feature-plan.md](gateway-feature-plan.md) | 市场快照 + 167 项功能表 + 五期路线（**输入**） |
| 本篇 | 全量解构 + 去重（154 项）+ 整合模块 + 可行性 + 8 阶段主计划（**主计划**） |
| [功能对齐清单](../spec/功能对齐清单.md) | Magpie/Todos 的官方能力快照（需求来源） |
| [需求.md](../spec/需求.md) | 现行需求基线（45 项：含 SEC-02 与 GW-11～17，B0.5 已登记） | 权威 |

**建议新增需求（B0.5 已登记，2026-11-29；门禁随批次挂）**：

| 建议 ID | 覆盖 |
| :--- | :--- |
| GW-11 | 中转服务端与协议执行（阶段 1-2） |
| GW-12 | 路由与可靠性真实化（阶段 3） |
| GW-13 | 令牌、配额与计费（阶段 4） |
| GW-14 | 可观测与管理面（阶段 5） |
| GW-15 | 多模态与缓存（阶段 6） |
| GW-16 | 客户端接管扩展与订阅共享（阶段 7） |
| GW-17 | 治理与扩展机制（阶段 8） |

**下一步（阶段 1 第一批，按依赖）**：

1. `gwconfig`：渠道/令牌配置 schema + 校验 + 预览（无网络）。
2. `gwledger`：请求账本（脱敏/容量/追加写）。
3. `gateway serve`：回环 HTTP + `/v1/models`（无上游）。
4. 上游执行器 + 桩上游：`/v1/chat/completions` 流式/非流式 + 错误码映射。
5. 密钥来源 + 日志脱敏门禁。
6. SSRF/TLS/大小上限三条安全门禁。
7. CLI `gateway serve` + 单实例锁 + 优雅关闭。
8. 与 `go-core/tokens` 的账本去重口径核对。

## 附录 A：数据与来源

| 指标 | 值 |
| :--- | :--- |
| 解构项目 | 11（Magpie、New API、Todos、LiteLLM、Portkey、OpenRouter、Cloudflare AI Gateway、Bifrost、gpt-load、uni-api、claude-code-router、Helicone） |
| 上一份功能项 | 167 |
| 本轮新增 | 58 |
| 去重合并 | 63 |
| 唯一功能项 | 154 |
| 阶段数 | 8（M1-M8） |
| 估算轮次 | 35-55（M1-M3 约 13-21） |

**来源**：Magpie `docs/reference.md`（提交 `743fcc0`，已抓取全文）；New API README（已抓取，含 Capabilities/Protocols/Deployment）；
Todos `todos.dev/docs` 的 overview/agents/chief/schedules/machines 已抓取正文（permissions/secrets/plans-and-diffs/memory 为 JS 渲染页，未取得正文）；其余 9 家为官方文档/README 检索摘录（见 gateway-feature-plan.md §2）。

**待核实**：

- Magpie `reference.md` 的提交 `743fcc0` 是否仍为当前（2026-11 抓取）。
- New API 具体版本号与中文文档差异（README 为英文主力文档）。
- 订阅登录共享的上游条款逐家核对（法律风险由用户承担，产品只做授权门控）。
