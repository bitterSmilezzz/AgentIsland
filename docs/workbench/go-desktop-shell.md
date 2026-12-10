# Go 桌面外壳 · 复用现有 Web UI

`go-desktop/` 是独立模块（Wails v3.1.0），把 `app/ui` 原样搬进桌面窗口。`go-core` 保持无 GUI 依赖，桌面通过 `agentisland.local/core/schedule` 这个公开包读取数据。

## 接线方式

界面与原生层只有一个接触面：`app/ui/js/tauri.js` 等待 `window.__TAURI__`，只用 `core.invoke` 与 `event.listen`。因此外壳做两件事：

1. 在首页 `</head>` 前注入 `/shim.js`，把 `__TAURI__.core.invoke` 转成 `POST /api/invoke`，把 `event.listen` 转成 `EventSource /api/events`。
2. 自定义 `http.Handler` 同时服务静态资源与 `/api/*`：`schedule_snapshot` 走 Go 核心渲染，`get_boot_args` 决定首屏页面，未知命令返回 404 而不是静默成功。

`scripts/stage-go-ui.sh` 把 `app/ui` 复制进 `go-desktop/internal/uiassets/assets`（gitignored）供 `embed` 使用，`app/ui` 仍是唯一源。

## 已验证

- 进程内测试：首页注入 shim 且在 `</head>` 之前、`schedule_snapshot` 返回任务快照并写回执、未知命令 404、坏存储报错而不假装空表。
- 真实进程：以合成任务表启动 Wails 原生窗口并直达 `schedules` 页，回执 `UI_RECEIPT {"command":"schedule_snapshot","tasks":1}`，任务表字节未改。
- 浏览器回归：锁定的 Playwright Chromium 加载同一 Go HTTP 处理器服务的工作台页面，真点新建、暂停、删除，再逐项核对 v1 任务表中的规格与状态。
- 门禁 `task08.go_desktop`：暂存 → `go vet` → `go test`（含浏览器回归）→ 真实构建 Wails 二进制（17.8 MB，含嵌入 UI）。

## 还没接的

界面实际调用的命令有 **125 个**，到第 198 轮已全部接线——没有命令会再得到「unknown command」。窗口/托盘/快捷键/更新等原生能力已在原型中验证可用（见 [Wails 原型](go-migration-spike.md)）；其中窗口控制已接产品路径，更新器的网络与签名部分仍未迁。

命令接完不等于能力接完：判据层（路由、条件、重试、降级、协议矩阵等纯函数）正在逐块对拍迁入 Go，而依赖真实网络、原生权限或服务端协议的部分尚未迁。

**2026-11-29 起主线只剩 Go**：Rust 实现与只服务它的工具链已归档到分支 `archive/rust-final-2026-11-29`（见 [第 200 轮](#主线切成-gorust-全部归档第-200-轮)）。本文件是 Go 主线的现状记录；`docs/workbench/implementation/` 下的 Rust 期逐功能记录是**历史证据**，不是当前实现口径。

[常驻循环](go-schedule-resident.md) · [写入与结算](go-schedule-write.md) · [桌面入口](../../go-desktop/cmd/agentisland/main.go)

## 待办页迁移（第 72 轮）

`go-core/todos` 按 Rust 语义实现新增、勾选、删除、清除已完成与坏文件留档。Go 以相同操作写出的 `todos.json` 与 Rust 生产序列化器的输出逐字节相同（188 字节）。

桌面桥接增加五条待办命令。锁定的 Chromium 真点新增、勾选、删除、清除，并核对落盘文件。浏览器两次失败分别定位到 Go 响应字段名大写与空列表编码为 `null`，现已由 `TestWireJSONMatchesRustFieldNames` 钉住。

## 设置页迁移（第 73 轮）

`go-core/settings` 按 Rust 语义实现默认值、脏值归一、原子落盘与坏文件留档；`get_settings` / `patch_settings` 已接到桥接。

字节口径由 Rust 自己产出：`settings.rs` 新增 `default_settings_json_is_the_wire_contract` 打印默认设置 JSON，Go 以它为 golden（`go-core/settings/testdata/default-settings.json`）逐字节比对。两个格式细节必须同时成立：字段顺序是 Rust 结构体声明顺序，浮点一律带小数点（`420.0` 而非 `420`）。

实现上踩到两处：

- Go 的 `encoding/json` 对实现了 `MarshalJSON` 的类型会**再压缩一次**，缩进丢失。改为显式 `Document()` 产出文件字节。
- API 需要 snake_case 字段名（界面按名读取），文件需要 Rust 顺序与浮点形态，两者形状不同：`MarshalJSON` 供 API，`Document()` 供落盘。

锁定的 Chromium 真点设置页：切换外观为深色、关闭完成提示音，逐项核对落盘文件与 `get_settings` 返回；未触碰的字段保持 Rust 默认值。

## 窗口与外壳命令（第 74 轮）

桥接新增 6 条命令：`set_shell_mode`、`set_sidebar_edge`、`log_from_ui`、`window_is_visible`、`show_workbench`、`hide_workbench`。

窗口能力通过 `WindowControl` 接口注入，Wails 侧用 `wailsWindow` 适配原生窗口（可见性读的是原生 `IsVisible()`，不是缓存标志）。测试用记录器替换它，因此「显示/隐藏真的发生了」在无 GUI 环境也能断言；没有窗口时命令返回 503 而不是假装成功。

已实现的界面命令从 5 条增加到 11 条，剩余 114 条仍返回明确的 `unknown command`。

## 提示词库迁移（第 76 轮）

`go-core/prompts` 按 Rust 语义实现版本化提示词库：`revision` 做比较并交换（两个窗口同时改，后到的拿到「已变化，请刷新」而不是覆盖），名称去空白后校验、同名拒绝、容量上限 100 条 / 512 KiB。

安全判据照搬 Rust 的已知凭据形状（token 前缀、`api_key=` 这类赋值、`Authorization:`/`bearer`、URL 里的口令或 token 查询参数）。这只挡已知形状，不是通用密钥检测——注释与文档都这么写。

空库字节以 Rust 自产 golden 为准（`testdata/default-library.json`）：`schema_version`/`revision`/`items` 字段顺序与两空格缩进一致。

桥接新增 `prompts_list`、`prompt_save`、`prompt_remove` 三条命令，覆盖创建、更新、过期 revision 拒绝、凭据拒绝、删除，并核对落盘文件与最后一次响应一致。



## 工具预算（第 77 轮）

`go-core/toolbudget` 按 Rust `ToolBudgetReport` 组装行项目：camelCase 的 `agentId`/`used`/`alertsEnabled`，用量缺失时为 `unavailable` 而非 0，80% 与 100% 档位与 Rust 一致。`Set` 走 settings 存储：`expectedBudget` 做 CAS，未知工具、非法区间、容量 128 条与中文错误文案与引擎侧对齐。

桥接新增 `tool_budget_list`、`tool_budget_set`；`API.ToolUsage` 可注入演示用量，未配置时列表仍返回默认 profile 行。

## 工作空间（第 78 轮）

`go-core/workspaces` 复现 Rust 的工作空间库：`revision` 比较并交换、名称去空白后 1–80 字符、同名拒绝、工具引用必须命中 registry 内置 26 个身份、上限 50 条 / 256 KiB，损坏文件只报错不覆盖。

预览按引用逐项给步骤：同 id 出现两次报「引用身份不明确」，找不到报「引用已删除」，找到了但来源标不支持报「当前能力不支持」——三者文案与 Rust 一致。保存时只要任一步不可用就整体拒绝，而不是存下一份打不开的组合。

桥接新增 `workspaces_list`、`workspace_catalog`、`workspace_save`、`workspace_remove`、`workspace_preview`。项目、档位与布局三个来源尚未迁移，目录按 Rust 的原话报告不可用（不是伪装成空列表），因此当前只能保存「只含工具」的组合——这是诚实的边界，不是遗漏。

空库字节以 Rust 自产 golden 为准（`testdata/default-list.json`）。

锁定的 Chromium 真点走完整流程：展开编辑器与工具选择器、勾选工具、保存并核对 `workspaces.v1.json` 的 revision/名称/工具三项、点开组合核对预览只有一条智能体步骤、移除后文件回到 revision 2 且空表。两次失败都是选择器选到了折叠区里的兄弟节点（编辑器里同时有两层 summary、工具选择器默认折叠），改用带作用域的选择器并先展开——这与 Rust 侧无关，是选择器写法。

已实现界面命令 22/125，剩余 103 条。

## 更新命令（第 79 轮）

`go-core/update` 迁移了跳过版本判据与整套命令状态机：三段 SemVer 数字比较（`0.0.10 > 0.0.9`，畸形版本号拒绝）、降级与同版本不提示、跳过只对**更高**版本生效、跳过一个版本不影响下一个版本的提示；插件错误收敛成不泄漏 URL 与路径的分类文案（签名/超时/清单/网络/其他）。

状态机保持 Rust 的顺序约束：安装必须在一次成功检查之后，重启必须在一次成功安装之后，签名校验拒绝必须先被关闭才能再检查，检查/安装进行中不允许恢复跳过记录。**一处看似 bug 的行为照抄了**：`session_status` 在 `Available` 相位返回 `idle`——可用性随检查结果走，不随会话相位走，改掉就会与界面契约不一致（代码里写了注释）。

桥接新增 9 条命令：`update_current_version`、`update_session_status`、`update_dismiss_rejection`、`update_skipped_version`、`update_skip_version`、`update_restore_skipped_version`、`update_check`、`update_install`、`update_restart`。

**网络更新器没有迁**：`update_check` 报「更新服务未接入本构建」并把相位落到 `failed`，而不是返回 `available=false` 冒充「已是最新」；`update_install` / `update_restart` 由状态机按序拒绝。安装与重启要等真实更新器（含签名校验）接入后才有意义——绕过签名校验的安装不算迁移完成。

版本号由门禁用 `-ldflags -X main.version=` 从 `tauri.conf.json` 打进二进制，并断言该字面量确实出现在产物里；未打标的构建如实报 `dev`。

已实现界面命令 38/125，剩余 87 条。（前几轮报告的 22 条**少算了**多名称的 `case` 标签，本轮换了精确统计脚本一并更正。）

## 连接配置（第 80 轮）

`go-core/connections` 复现 Rust 的连接偏好库：**只存偏好、不存凭据**（凭据引用只记环境变量名）。类型按线格式对齐——`kind` 用 snake_case（`new_api`/`magpie`/`cc_switch`/`custom_endpoint`），认证方案与凭据引用都是带 `kind` 标签的联合，未知字段一律拒绝（对应 Rust 的 `deny_unknown_fields`）。

判据逐条照搬：地址必须规范化（补尾斜杠、去默认端口、主机小写，拒绝登录信息/查询参数/片段/凭据串），环境变量名必须大写开头且只含大写字母数字下划线，自定义头名必须是合法 HTTP token（允许 CR/LF 或空格等于允许头注入），声明刷新必须同时有认证方案且令牌端点走同一条传输策略（会发凭据的地址必须 HTTPS，本机回环除外），余额端点拒绝路径穿越，余额/套餐提取路径必须点分隔。**保存时才查 HTTPS 那条**——读路径永远不拦，否则用户就看不见也修不了自己的旧明文配置。

桥接新增 4 条：`connections_list`、`connection_save`、`connection_remove`、`connection_test`。前三条是纯存储（`revision` 比较并交换，`created_ms` 在编辑时保留、`updated_ms` 不倒退）；`connection_test` 未迁探测器，明确报「服务检测未接入本构建」——报「离线」等于声称我们问过服务。

空快照字节以 Rust 自产 golden 为准（`testdata/snapshot.json`，含两种连接形态）。

已实现界面命令 42/125，剩余 83 条。

## 外发预览（第 81 轮）

`go-core/render` 迁移了「发送预览」的完整链路：事件 → 消息 → 具体请求 → 脱敏描述。四种转义各走各的（HTTP 头 / 查询串 / 表单 / JSON），因为同一段正文在四种格式里需要四种编码——混用就是参数注入或静默丢字；头值必须是纯 ASCII，否则中文标题会在对端被静默丢掉。

预览的核心是「**真发之前先看见哪些字节会离开这台机器**」：密钥一律打码（`{key}` 掩码、`Authorization` 掩码、URL 里的高熵片段按规则打码），`includeActionDetail` 关着时动作/路径/命令绝不进正文。渲染是纯函数，不碰网络也不读钥匙串，所以能被完整对拍。

golden 由 Rust 自产（`testdata/previews.json`，五种通道形态：ntfy 两种、Server酱表单、SMTP 无密钥、飞书占位）。过程中修掉两处真实差异：Go 的 `encoding/json` 默认转义 `& < >`（serde_json 不转义），改用 `SetEscapeHTML(false)`；`JSONString` 的引号分支少转义了一层。

桥接新增 7 条：`remote_preview` 真实现；`remote_recent` / `remote_escalations` 返回空数组——本构建没有通知器，它确实一条也没发过，空列表是事实不是占位；`remote_status` / `remote_send_test` / `remote_secret_set` / `remote_secret_delete` 明确报未接入（状态读取要钥匙串与在场信号，发送与密钥写入要本构建没有的集成；答「未配置」等于对我们没读过的用户配置下结论）。

已实现界面命令 49/125，剩余 76 条。

## 布局规则与历史（第 82 轮）

`go-core/layoutstore` 迁移两套纯存储：布局规则（`window-layouts.v1.json`）与窗口历史（`window-layout-history.v1.json`）。规则按 `revision` 比较并交换删除，名称/模板/屏幕偏好做校验；历史的 `revision` 是**文件原文的 SHA-256**，删除时先比哈希再原子替换，读回后再核一次哈希——内容没变才算删成功。

`go-core/workspaces` 补上操作日志读取（`workspace-operations.v1.json`），按工作空间 id 过滤；Rust 侧本来就没有按时间窗口筛选，这里也不加——时间窗判据会随后续投递不断变宽。

桥接新增 6 条：`window_layout_rules_list`、`window_layout_remove_rule`、`window_layout_history`、`window_layout_history_remove`、`workspace_operations`、`skills_package_capability`。前五条都需要显式传入存储路径（不碰用户真实配置）；最后一条按运行系统如实报告（macOS 为 true）。

真正的窗口预览/应用/恢复仍属原生能力（需要辅助功能权限与屏幕读数），未迁的命令保持明确拒绝。

已实现界面命令 55/125，剩余 70 条。

## 任务数据模型（第 83 轮）

`go-core/tasks` 迁移任务文档的**读取与校验**：`tasks.v1.json` 的完整 schema（项目/任务/运行/关注点/产出/事件回执）、`deny_unknown_fields`、文件类型与容量检查，以及 Rust 侧 190 行的关联校验——唯一 id、项目名称与凭据形状、依赖图（未知/重复/自依赖/循环/深度 8 层）、任务↔运行↔产出↔回执的交叉引用、产出版本链（连续 revision、逻辑产出必须有本地产出与根条目）、验证清单（≤100 条/≤2000 条、uuid、标题去空白、备注 ≤2KB、凭据形状拒绝）、本地产出总字节上限。

golden 由 Rust 自产（`testdata/tasks.json`，含两项目依赖、任务/运行/关注点/带清单的产出/事件回执），Go 解码再编码必须逐字节相同——顺带发现两处实现错误：UUID 连字符位置按 4-4-4-4 算成了 4/9/14/19（正确是 8/13/18/23），以及错误消息在依赖校验里被通用拒绝吞掉。

桥接新增 `tasks_snapshot`：成功返回文档，失败返回与 Rust 同形状的 `{code, message}`（`read_only` / `io_error`），界面仍能读到结构化错误码。其余 10 条任务命令依赖运行授权与产物服务，未迁。

**更正（第 83 轮发现）**：第 80/82 轮文档写了 `--connections-store`、`--layout-rules`、`--layout-journal` 三个参数，但实际从未加进 `main.go`——脚本替换没命中却打印了「已接线」。本轮补齐这四个参数（含 `--tasks-store`），并用 `./agentisland -h` 核对二进制确实认识它们。相关 5 条存储命令此前只能靠测试夹具设置路径，命令行的缺口现在补上了。

已实现界面命令 56/125，剩余 69 条。

## 关注点聚合与跳转目标（第 84 轮）

`go-core/tasks` 补上关注点聚合：按 **run** 计数（一个 run 可挂多个 open 关注点，异常数据里也可能被多个任务指为 current_run，两者都只能算一条），优先级 answer → plan_approval → result_review → confirmation → 等待处理 → 执行失败，同级按 updated_ms 倒序、再按任务 id 排。归档任务、非 open 关注点、与 current_run 不匹配的 run 都不计入。

`go-core/agents` 迁移导航目标：内置档案表（26 个 agent 的 id 与 bundle id）、`resolve` 与 `stored_target` 的完整判定——CLI 专用档案（aider/goose/cline…）没有桌面应用，Codex 只有 `rollout-<uuid>.jsonl` 这样的规范会话文件名才算「精确定位」，其余一律「打开工具」。目标里的 label/hint/bundleId/codex 深链 URL 都与 Rust 一致。

golden 由 Rust 自产（`testdata/attention.json`：输入文档 + 聚合结果，含 claude 与 codex 两种目标）。对拍时踩到一个序列化细节：Rust 锚点最初用 `json!` 包装，`Value` 走 BTreeMap 会把字段按字母序输出；改成自定义结构体后才还原声明顺序，Go 的逐字节比较才成立。

桥接新增 `tasks_attention_summary`，失败仍返回同形状的 `{code, message}`（并把这段错误写出提取成 `writeTaskError` 复用）。

已实现界面命令 57/125，剩余 68 条。

## 本地产出正文（第 85 轮）

`go-core/tasks` 补上本地产出的读取链路：`LocalArtifactContentRef` 先核 revision、任务归属、run 归属和产物归属，再把摘要与长度交给 `BlobStore.Read`——读取时二次校验文件类型、大小、SHA-256 与记录长度，任何不符都是损坏，不会当成空正文。`LocalContent` 在展示前重新检查凭据形状、64 KiB 上限与空白正文。

桥接 `task_artifact_content` 可查看本地产出正文，也可按旧任务文档保存的运行来源与事件指纹查看 Codex 的明确问题和成功完成结果。Codex 来源目录沿用桌面采样器的配置，查找最多 10,000 个目录项、文件尾窗 256 KiB、展示正文最多 64 KiB。读取后复核聚合 revision，正文只在读取回执返回，回执不能缓存。无法核实的来源会提示打开来源工具。Codex 活进程的近期明确问题或完成结果可在已绑定任务中形成事件引用与去重收据，正文不落任务文件。已经保存的 Claude 引用可查看对应问题、明确内联方案与主会话完成结果。Claude 转录目录来自 `--claude-home` 或默认 `.claude`，方案路径字段不会触发文件读取。Claude 活进程的近期主会话可投影明确提问、方案关口和经校验的完成结果。没有内联正文时保留关口，不写入正文引用。两种来源同拍更新只写一次任务 revision。显式启用方案采集后，缺内联正文的方案关口可读取临时保留的正文与剩余有效期；暂停采集即清除，过期后回到来源工具。同一调用的冲突或私密载荷会撤销旧捕获的正文与绑定，使其后读取不可用——这是有意的契约（与凭据零容忍同口径），代码里不再保留「失败恢复旧状态」的回滚，读与写在同一把锁下串行；`TestReceiverRevokesTheOldReferenceOnAConflictingPayload` 经真实接收器固定该语义。**平台边界（按平台如实记录）**：`darwin` 是唯一实跑平台，`go test -race ./plan/` 通过。`linux` 交叉编译通过（`GOOS=linux go vet ./...`、`go test -c` 全过），但**运行未验证**——在 macOS 执行 Linux 测试二进制是 `exec format error`；且该平台走的是未实现分支——本实现未提供 dev/inode 与 birth time，身份会被判为不可核实而拒绝（只补 created 时间仍会拒，`verifiable` 只看 dev/inode），即采集在 linux 上「不可用」而非「不安全地可用」。`go-core/plan/identity_test.go` 不带构建标签，归三平台的 `go.core`：fail-closed 的断言在走未实现分支的平台上才有证据。Windows 网关锁移植已通过 amd64 与 arm64 交叉编译（BUG-036）。通知账本的 Windows 文件适配已解除核心库构建阻塞，amd64 与 arm64 整库交叉构建通过（BUG-037）。Windows 要求文件由当前用户拥有且 DACL 禁止继承，只向当前用户授予访问权。继承旧权限或带额外授予的账本保留原文件并停写，当前无自动迁移。文件系统无法保留此 ACL 时，暂存失败且正文不会写入。网关锁与账本的四项安全契约已由 Windows CI 原生 PASS（47202878952）；账本的 8 条用例覆盖 6 类契约（含重启恢复与并发入队），已由 47223390422 逐项判为 PASS、整份日志 SKIP 为 0；方案采集仍待验。Windows 桌面模块已解除编译阻塞（BUG-038）：窗口探针收敛为共享类型，实时监控接线只在 Darwin 绑定采样器，非 Darwin 的引擎状态、预测、报表、进程树与终止入口返回明确的不可用响应，top 缺采集器时走既有提示。仍缺 Windows 进程采样、完成历史持久化、进程终止与窗口排列，Windows 原生运行未验。`go-core/plan` 的 `receiver`/`runtime`/`store` 三个测试已加 `//go:build darwin`，非 darwin 由构建排除而非放宽断言。要判该链路在 Linux/Windows 可用，需在对应机器实跑 `go test -race ./plan/`。其他工具仍待接入。产物目录由 `--tasks-store` 派生，正文调用只接受任务、运行、产出标识与修订。

本轮未迁 `task_artifact_compare`（需同逻辑产物的版本链比较与 LCS 行差异），留待下一轮。

已实现界面命令 58/125，剩余 67 条。

## 产出版本比较（第 86 轮）

`go-core/tasks` 补上本地产出的版本比较：`LocalArtifactVersionPair` 校验 revision、任务归属与「同一逻辑产物」，`CompareContent` 输出 revision/标题/跨 run 与正文差异。正文差异用 LCS 逐行比对；超过 250,000 个 LCS 单元时退化为**精确公共前缀/后缀包住唯一变更段**，64 KiB 正文不会触发无界计算。

golden 由 Rust 自产（小差异、大正文退化路径、完全相同三种情形）。对拍抓到两处：Go 的 `strings.SplitAfter` 在结尾换行后会多一个空元素，而 Rust 的 `split_inclusive` 不会；夹具里 600 行必须真的逐行编号，不能用同一行重复 600 次。

桥接 `task_artifact_compare` 读完两个 blob 后**再核一次 revision**，失效结果直接丢弃——与 Rust 的并发口径一致。

已实现界面命令 59/125，剩余 66 条。

## 能力清单（第 87 轮）

`go-core/capabilities` 迁移只读能力清单：Codex 的 MCP 服务器表（`command`/`url` 齐备 → 「已配置 · 未验证连接」，`enabled=false` → 「配置为禁用」，两者都不满足 → 「缺少 command / url」）与三个技能根目录（`~/.codex/skills`、`~/.claude/skills`、`~/.agents/skills`）的 `SKILL.md` 存在性与软链状态。清单**只导出元数据**：命令行、URL、环境变量值与技能正文一律不进入响应，测试里用 `private-command`/`private-value`/`private skill content` 断言过。

为此写了一个 TOML 子集解析器（表头、`key = value`、字符串/布尔/数字/数组/行内表、注释、重复键报错）。**它不是完整 TOML**：遇到 `[[...]]` 数组表、多行字符串等构造会判为「配置结构不可读」并给出提示，而不是猜测。Codex 实际配置走表头风格，能覆盖；这条限制在测试里固化了。

golden 由 Rust 自产（`testdata/inventory.json`：一个 MCP 服务、一个禁用服务、两个技能目录），Go 解码再编码必须逐字节相同。锚点最初把 Python 的 `chr(10)` 拼进了 Rust 源码，编译失败两次才换成 raw string。

桥接 `provider_capabilities` 要求显式传 `--codex-home` 与 `--agent-home`，不读用户真实目录；未配置时明确报未接入。

已实现界面命令 60/125，剩余 65 条。

## 档位清单与备份列表（第 88 轮）

`go-core/provider` 迁移档位存储的读取侧：`profiles.json` 解析、逐条 `Normalized()` 校验（必填字段、模型与目录标识的保守字符集、id/provider_id 只许字母数字与 `- _ .`、`env_key` 只许大写环境变量名、推理档位只收 Codex 认识的四个值、API 地址不许带认证信息/查询串/片段、`wire_api` 只能 chat 或 responses、标识与名称不能含凭据或控制字符），并按 Rust 同样顺序修剪与回填默认名称。

`ListBackups` 只认**本工具写过的** `config-<毫秒>.toml` 名字，按时间倒序、同刻按名字排序；还原入口只接受这份清单给出的名字，避免「还原」变成任意文件覆盖的入口。

golden 由 Rust 自产（`testdata/list.json`：两个档位 + 三个备份文件，其中一个不合规），Go 解码再编码必须逐字节相同。

桥接新增 `provider_list_profiles` 与 `provider_list_backups`，均要求显式 `--provider-dir`；未配置时明确报未接入。`provider_status` 与 `inspect_codex_config`（TOML 侧的生效 provider 反查与漂移判定）留待下一轮。

已实现界面命令 62/125，剩余 63 条。

## 档位状态与漂移（第 89 轮）

`go-core/provider` 补上档位状态：`InspectCodexConfig` 读 Codex 的 `config.toml`，给出生效的 provider/model（优先 `profiles.<选中>` 覆盖，回落根键）、当前配置能否收成档位（`CaptureCodexProfile`：拒绝含 `http_headers`/`env_http_headers`/`experimental_bearer_token`/`query_params` 等认证或扩展字段的 Provider，因为有损复制会改变语义）、当前配置与哪个档位相等（`MatchesCodexProfile`，**多于一个相等就不指认**——同名别名是歧义的）、上次应用的档位是否漂移，以及文件是否可备份（`CanBackup`：MCP 表形状、凭据形状文本、私有字段名与 `args` 里的凭据参数）。

`ProviderLimitations` 逐字上屏，必须是纯文本——早前版本用 `**` 强调，界面上把星号原样显示了出来。

为了跨包消费，`go-core/capabilities` 的 TOML 解析器补了数组元素与原始源文（`raw`），并导出 `ParseTOML`/`Table`/`Value` 及只读访问器；解析器内部仍是包私有。

golden 由 Rust 自产（`testdata/status.json`：一个生效档位、两个档位、一条过期的 applied 记录）。`config_path` 是环境相关的临时路径，对比时把两侧都归一到夹具路径，其余字段逐字节比。

桥接 `provider_status` 要求显式 `--provider-dir` 与 `--codex-home`；读档位清单失败时**记录到 `record_error` 而不是让命令失败**——界面仍要显示配置侧。

已实现界面命令 63/125，剩余 62 条。

## 模型目录读取（第 90 轮）

`go-core/provider` 迁移 `provider_read_models`：先按 `ProfileForApply` 重读档位并要求与界面持有的完全相等（并发编辑 → `target_invalidated`，而不是换个目标继续读），再按传输策略解析端点——**非本机地址只允许 HTTPS**，明文 HTTP 仅限回环，这条判定发生在建连之前，因为一旦发出请求凭据已经在报文里。然后从环境变量取凭据、GET `<base>/models`、解析清单。

清单解析的规矩：`object=list` 且无 `error`、条目 ≤4096、id 必须是保守字符集且 ≤160 字符、不含凭据形状、**不能包含刚用过的凭据本身**；按字典序去重，只回前 200 个并报告 `total` 与 `truncated`。响应体上限 512 KiB，超限报「服务响应过大」而不是截断后解析。

传输层分类与 Rust 一致：重定向（不跟随）、401 拒绝凭据、403 无权限、429 限流、超时、不可达、过大——每类都有稳定 `code` 与人话 `message`，界面显示 message，门禁断言 code。

golden 由 Rust 自产（`testdata/models.json`：排序去重、带凭据、错误对象、凭据形状 id、对象类型不符五种），Go 以 `{"Ok":…}` / `{"Err":…}` 同形状回编后逐字节比。

桥接测试用**本机回环 httptest 服务**跑真实 HTTP：断言请求路径 `/v1/models` 与 `Authorization: Bearer`，再断言过期档位被拒。测试不触网、不读真实凭据。

已实现界面命令 64/125，剩余 61 条。

### 桥接存储串行化（第 90 轮修的真问题）

浏览器回归在第 84、88、90 轮三次间歇性失败，形态都是「第二条待办没出现」。**根因不是测试竞态，而是桥接真的会丢更新**：每个请求各自 `todos.New(dir)` 做读-改-写，两个并发的 `add` 会互相覆盖——Rust 侧用每存储 Mutex 天然串行，Go 侧没有。

修法：`invoke` 入口对**所有触碰存储文件的命令**持一把 `storeMu`，仅放行两个网络命令（`provider_read_models`、`update_check`），避免网络等待把整个界面卡住。修完后 todos 浏览器回归从「偶发 30 秒超时」变成稳定 1.3 秒通过。

教训：间歇性浏览器失败要当成**产品缺陷的线索**，不是测试脾气——补 `waitFor` 只是把症状往后推，锁才是根治。

## 档位写入与删除（第 91 轮）

`go-core/provider` 补齐档位写路径：`SaveProfile` 先 `Normalized()` 再 `EnsureWritableProtocol()`——**旧 Chat 档位可读但不可写**，保存会明确报「当前 Codex 仅支持 Responses…」，不会把用户配置改成 Codex 不接受的形式。随后在 `ListChecked` 的清单上按 id upsert，`DeleteProfile` 按 id 删除（不存在的 id 与 Rust 一样是空操作）。

落盘统一走 `WriteProfiles`：同目录临时文件 → 写 → `Sync` → 关闭 → **回读并按严格 JSON 解析** → 才 `Rename`。校验不过就保留原文件，损坏的档位清单不会被一次保存悄悄覆盖。

golden 由 Rust 自产（`testdata/mutations.json`：一条旧档位 + 空白被修剪的新档位 + 删除后的清单），Go 对返回的档位、落盘**原始字节**、删除后清单三者逐字节比。

桥接 `provider_save_profile` / `provider_delete_profile` 要求显式 `--provider-dir`，靠第 90 轮的 `storeMu` 与其它存储写串行；`provider_read_models` 这类网络命令不持锁。

已实现界面命令 66/125，剩余 59 条。

## 备份还原与应用记录（第 92 轮）

`go-core/provider` 补齐还原侧：`RestoreConfig` 按**名字**读备份（只认 `config-<毫秒>.toml`、拒绝软链、上限 2 MB），双重校验当前配置与备份的 revision，两边都过 `CanBackup` 才允许继续——有私有字段或未支持形式就明确拒绝，**既不复原也不新建备份**。

顺序是钉死的：先把当前配置的**原始字节**以独占创建发布成 `config-<now>.toml`（同名占用即失败，绝不覆盖别人已存的状态），再重读目标确认未变，最后原子替换。应用记录 `applied.json` 随后清除；清不掉就报 `record_warning`「配置已还原，应用记录未清除；请刷新核对，勿重复还原」，不假装成功。

目标路径白名单：必须是 `config.toml` 且位于 `CODEX_HOME` 或 `.codex` 目录，其它路径一律「拒绝写入非 Codex 配置路径」。`ConfigSummary` 只渲染保守字段，字段名/接口地址/环境变量名/协议都先校验，不展示 header 与 token。

`KeepCurrent` 单独也是一个界面命令：删掉应用记录，让界面不再声称「配置等于某个档位」。

本轮**没有** Rust 逐字节 golden：Rust 的还原备份名取自真实时钟（`tokens::now_ms()`），不可离线复现；改以行为测试覆盖往返、过期 revision 不改文件、软链拒绝、越界目标拒绝。备份名的生成规则（`config-<毫秒>.toml`）在两侧一致。

桥接 `provider_restore_backup` / `provider_keep_current` 要求显式 `--provider-dir` 与 `--codex-home`。

已实现界面命令 67/125，剩余 58 条。

## 备份还原预览（第 93 轮）

`PreviewBackup` 是还原前的完整只读预览：两侧配置各自解析，计算 MCP 服务器差异（新增/移除/内容变更，按名称字典序，超 200 条截断）、Skills 配置差异（启停覆盖恢复，同样截断）、安全摘要字段（model/provider/base_url/env_key/wire_api，每个都过校验）、revision（当前配置与备份各一个）、以及是否逐字节相同。`writable` 标记表示两侧都通过 `CanBackup`（无 MCP 不支持形式、无私有字段、无凭据形状），界面据此决定还原按钮是否可用。

MCP 差异比较用 `CanonicalString()` 对每个 server 表做规范化后再哈希——TOML 表的键顺序不同但语义相同不会误报变更。

`McpBackupChanges` / `SkillsBackupChanges` 都返回中文提示消息（「恢复条目」「移除条目」「还原条目内容」「Skills 结构不在摘要范围」等），与 Rust 侧逐字对齐。

已实现界面命令 68/125，剩余 57 条。

## 档位导入（第 94 轮）

`PreviewImport` / `ImportBundle` 迁移导入链路：先只读分类（新增 vs 已存在，重复 ID 直接拒绝），给出清单 revision；导入时**再次**比对 revision，且在真正写入前重新读一遍清单再比对一次——并发编辑会让导入失效而不是合并进已经变动的清单。

`ProfileBundle` 与 `CodexProfile` 都拒绝未知字段（`DisallowUnknownFields` 对应 Rust 的 `deny_unknown_fields`），64 KB 上限、100 条上限、schema_version 必须为 1。

**编码对齐**：`ListRevision` 用紧凑 JSON 的 sha256（对应 `serde_json::to_vec`），`WriteProfiles` 用两空格缩进（对应 `to_string_pretty`）。两者都必须**关闭 HTML 转义**——Go 默认会把 `& < >` 改写成 `\u0026` 等，Rust 从不这么做；一旦档位里出现这些字符，revision 就会两侧不一致。为此新增 `marshalJSON(value, pretty)` 统一编码路径，`ListRevision` 与 `WriteProfiles` 都走它。

golden 由 Rust 自产（`testdata/import.json`：一个已存在 + 一个新增），Go 逐字节比。

已实现界面命令 70/125，剩余 55 条。

## 档位导出与加密备份（第 95 轮）

`provider_export_file` / `provider_export_encrypted_file` / `provider_preview_encrypted_import` 迁移到 Go。**导出目标目录是显式 flag**（`--export-dir`），预览构建不默认写用户下载目录。

加密容器（`backup_crypt`）：`AIBK` 魔数 + 版本 1 + 16 字节随机盐 + 12 字节随机 nonce + AES-256-GCM 密文，密钥由 PBKDF2-HMAC-SHA256（210,000 次迭代，OWASP 2023 建议）从口令派生。**口令只在单次调用内使用，不落盘、不进日志**；错误口令与被篡改文件返回同一个 `decrypt_failed`——分开报错等于告诉攻击者「口令猜对了，只是文件坏了」。空 AAD 与 Rust 实现一致（头字段不在认证范围内，靠魔数+版本拒绝非本格式文件）。

**跨语言互操作已验证**：Rust 生成的容器（golden `testdata/container.hex`）在 Go 侧解密逐字节正确；Go 加密后同样格式可被 Rust 解开（结构由同一规范定义）。测试覆盖：明文不泄露进密文、错误口令与篡改同错、魔数/版本/截断/空口令拒绝。

导出用 `create_new`：同名时间戳冲突必须失败，绝不覆盖不是我们写的文件。

已实现界面命令 73/125，剩余 52 条。

## 本机技能清单（第 96 轮）

`skills_inspect` 迁移到 Go（新包 `go-core/skills`）：扫描 `~/.agents/skills` 下带 `SKILL.md` 的目录（≤200 项、跳过点目录、名称必须安全——不含凭据形状、无控制字符），对每个技能取**逻辑路径 + 解析后的真实路径 + 大小 + 修改时间**做身份哈希，再与 `[[skills.config]]` 里的启停配置合并。同一技能的链接与目标出现重复配置时明确拒绝，而不是猜一个。

**TOML 解析器补了数组表**（`[[skills.config]]`）：此前解析器只认 `[table]` 头，会直接拒绝技能配置。现在 `[[a.b]]` 会向路径末段追加一张新表，后续键值写进这张表；与标量/普通表冲突即报错。

**golden 对拍的一个坑**：技能身份里含 **mtime**，首次对拍 revision 不一致——Rust 与 Go 各自跑测试时写文件的时刻不同。修法是 Rust 锚点用 `File::set_modified` 把 mtime 钉在 `1_700_000_000`，Go 测试用 `os.Chtimes` 钉同一时刻，fixture 路径也固定为 `<tmp>/agentisland-skills-fixture`（`id` 是路径哈希，路径不固定同样对不上）。

`writable` 复用第 89 轮的 `provider.CanBackup`：配置含私有字段时 Skills 保留只读，通知文案逐字对齐。

已实现界面命令 74/125，剩余 51 条。

## 技能启停预览（第 97 轮）

`skills_preview` 迁移到 Go（`PreviewToggle`）：**只读规划**——校验操作标识（64 位十六进制）、重读配置与技能算 revision 并与界面持有的比对、结构校验、可写性检查、按 id 找技能、读当前启停状态、拒绝无变化请求，最后给出 `plan_id`（对 `revision + id + enabled` 取 sha256）。**不写任何文件**：TOML 的写路径（`skills_apply`）不在本轮 125 条清单内，写能力留待需要时再补。

拒绝顺序与 Rust `plan()` 逐条对齐（标识 → 读配置 → 发现技能 → revision → 结构 → 可写 → 找技能 → 无变化 → 上限），这样同一条错误请求在两侧得到同一句话。

golden 由 Rust 自产（`testdata/preview.json`），fixture 路径与 mtime 沿用第 96 轮的钉法（身份含路径与时间）。

已实现界面命令 75/125，剩余 50 条。

## MCP 配置检视（第 98 轮）

新包 `go-core/mcp` 迁移 `mcp_inspect`：只读列出 `mcp_servers`（≤200 项），每条给出**可安全展示的**名字（不安全则显示占位文案）、启停状态（显式 bool 优先；表里没这个键才是 true；类型不对是 `null` 而不是猜）、传输草稿（stdio 带 command/args/env_vars，http 带 url/bearer_token_env_var），以及不能展示时的原因——**不回显原值**。

`draft_from` 的规矩逐条对齐：恰好 command 或 url 之一、参数与环境变量逐条校验（凭据形状/控制字符/非大写变量名一律拒绝）、`experimental_environment` 非 `local` 或含私有字段就**不给草稿**（远程放置不可当本地传输编辑）。

档位、MCP 和 Skills 共用完整文件的备份判据。MCP 和 Skills 检视仍另行校验 MCP 区段结构与 200 项管理上限。

`Transport` 用自定义 `MarshalJSON` 保持 Rust 的字段顺序（kind 在前，另一变体的字段完全不出现），`Option` 字段无条件输出 `null`。

golden 由 Rust 自产（`testdata/snapshot.json`：stdio + http + 远程放置三条），Go 逐字节比。

已实现界面命令 76/125，剩余 49 条。

## MCP 编辑预览（第 99 轮）

`mcp_preview` 迁移到 Go（`PreviewOperation`）：只读规划三种操作（`save`/`set_enabled`/`remove`），拒绝顺序与 Rust `patch()` 逐条对齐——先比 revision，再结构/私有字段检查，然后按操作分支校验（新增与编辑的 replace 语义、条目已不存在、200 项上限），最后给出 `plan_id`（对 `revision + 操作的 serde JSON` 取 sha256）。

**不写任何文件**：`after` 草稿用**内存内模拟**得到——把现有条目复制一份、按操作替换传输键，再跑一遍 `draft_from`，于是预览能显示「改完长什么样」而磁盘一个字节没动。

`Operation` 自定义 `UnmarshalJSON`/`MarshalJSON` 复现 serde 的编码（`kind` 在前、变体字段按声明顺序、严格拒绝未知字段），这样 `plan_id` 才能与 Rust 逐字节相同。

**已知差距（如实记录）**：Rust `patch()` 在算 `plan_id` 前还检查「更新后配置超过 2 MB」。Go 预览跳过这一条——它需要把整份 TOML 序列化才能量长度，而写路径不在本轮清单内；读取侧已有的 2 MB 上限把影响面压到「原文接近 2 MB 且操作恰好增大」的极窄场景。写入实现时必须补上。

`capabilities` 为此新增导出的构造器（`NewTableValue`/`StringValue`/`BoolValue`/`StringArrayValue`/`Set`），供兄弟包在内存里拼文档。

已实现界面命令 77/125，剩余 48 条。

## 指令备份清单（第 100 轮）

`prompt_backups` 迁移到 Go（`prompts.Backups`）：列出 `instructions-<uuid>.md` 备份，**只认本工具写过的文件名**（UUID 校验含连字符位置），其余一律不进清单。读取有界——目录项超过 200 就明确报错而不是给一份悄悄截断的列表；**软链条目直接报「类型不可核实」**，不跟随。按名字典序排序。

`ClientBackups` 复刻 Rust 的客户端分支：Codex 用顶层目录，Claude 用 `claude/` 子目录，`CLAUDE_CONFIG_DIR` 存在时**拒绝**而不是猜一个默认目录。

导出目标是显式 flag（`--instruction-backups-dir`），预览构建不碰用户配置目录。

golden 由 Rust 自产（`testdata/backups.json`：两条有效 + 两条无效文件名），Go 逐字节比。

已实现界面命令 78/125，剩余 47 条。

## 会话目录（第 101 轮）

新包 `go-core/sessioncatalog` 迁移 `session_catalog_read`：按 Rust 注册表的默认根——`<codex-home>/sessions`、`<codex-home>/archived_sessions`、`<agent-home>/.claude/projects`——**不跟随符号链接**地遍历（Codex 最深 4 层、Claude 2 层），逐个文件分类：

- **Codex**：`rollout-…<uuid>.jsonl`，首行必须是 `session_meta` 且 `payload.id` 是合法 UUID，`target.url` 必须等于 `codex://threads/<id>`（文件名与头部不一致即 invalid，不猜）
- **Claude**：深度 2、文件名即 UUID、头部要读到**主对话消息**（`user`/`assistant` 且非 sidechain）才认身份
- **打开文件用 `O_NOFOLLOW|O_NONBLOCK`**：避免检查与打开之间被换成软链
- **压缩文件**（`.jsonl.zst`）只计数不解压；超深目录计数不递归
- **gaps 五项**（unreadable/invalid/compressed/deep_directories/missing_roots）逐条累加——「读不到」与「为零」分开表达
- 排序：modified 倒序，再按 session_id 升序；`generation` 是随机 UUID（golden 两侧都替换成 `GENERATION` 占位）

golden 由 Rust 自产（`testdata/catalog.json`：一条有效 Codex 会话 + pinned mtime），Go 逐字节比。

**过程记录**：Rust 锚点调试时先后踩了三个脚本生成缺陷——头部 JSON 的 id 少了引号（被判 invalid）、清理调试输出时误删了 `gaps.invalid += 1` 计数行、还原测试辅助函数时改写了它的双行夹具。最终 `git diff` 对该文件是**纯新增 68 行、0 删除**，模块测试全绿后才继续。

已实现界面命令 79/125，剩余 46 条。

## 资源配置快照（第 102 轮）

Go 桌面通过 `chief_resources_snapshot` 读取 `--chief-resources-store` 指定的文件。缺失文件返回 schema 1、revision 0 和空清单。损坏、超限、软链或声明不相容的文件返回 `read_only`，保留原字节。角色所需的能力须同时出现在运行时和模型声明中，记忆范围须属于角色授予的范围。

桌面门禁运行资源存储对拍和 HTTP 桥接测试。Go 返回值与 Rust 生成的快照逐字节一致。原有直接调用统计为 80/125，另有动态调用需要纳入最终验收。

## 资源配置保存与删除（第 103 轮）

`chief_resources_save` 和 `chief_resources_delete` 使用同一显式资源配置路径。Go 在进程内串行核对 `expectedRevision` 与发布文件，通过同目录临时文件、同步、回读校验和原子替换提交新版本。编辑和删除的落盘字节与 Rust 对拍。

桥接保留结构化错误码。Chromium 从资源页新增配置，并在另一个请求提交新版本后验证冲突、草稿保留、刷新、采用最新版本与删除。跨窗口的 `chief-resources://changed` 自动刷新仍依赖待迁移的事件桥接。

## 从会话目录打开工具（第 104 轮）

`session_catalog_open` 按最近一次目录代次和完整 `source` 选择服务端记录。打开前复核目录链、文件身份和会话头部。正常追加记录仍可打开，文件或父目录被替换后须刷新。会话头部读取限定为 2 MiB，路径只留在 Go 进程内。

macOS 桌面构建通过系统 `open` 启动注册表指定的应用。Codex 使用已核验的线程地址，Claude 打开应用。Chromium 验证观测来源不可用时仍可从本机目录发起打开操作。桥接测试用注入的启动器核对目标，原生应用跳转仍待隔离桌面验收。Rust 与 Go 的目录夹具分别核对路径哈希，再替换随机代次和环境相关的会话标识，逐字节比对公开快照。

## 从任务记录打开来源（第 105 轮）

`task_open_source` 复用任务来源解析：版本一致才继续，运行与产出引用必须归属所选任务，历史记录只用自己的来源，不继承任务的新来源。无来源时按原口径报「未保存来源/尚未关联来源」。桌面桥接把解析出的来源交给与目录打开相同的启动器；任务详情与历史记录入口均可打开。

Rust 在对拍夹具上断言任务、历史运行与产出引用三条路径解析一致并断言历史运行保留自己的会话；Go 用同一份任务文档逐条比对解析结果，并拒绝过期版本、外部运行与外部产出引用。

## 任务写入命令（第 106 轮）

任务的全部写入命令已迁入 Go：新建/编辑/归档任务、关联来源、标记处理、记录进度与产出、追加/恢复产出版本、清单增改、看板拖拽（状态与归属）以及项目增删与依赖更新。写入共用同一条路径：按快照版本 CAS → 校验（名称 1–500 字并拒绝凭据形态）→ 全文校验 → 同目录暂存文件 → 读回校验 → 原子改名。产出正文写入任务文件旁的内容寻址 blob 存储（独占创建，重名时核对既有字节）；版本链严格递增，外部来源产物不推进；清单挂在本地正文之上。

看板拖拽按 Rust 判据实现：派生列不直接改状态，拖入状态列必须在确认对话框选定具体进度且与目标列匹配；拖入项目分组改归属；拖回原处无事可做且不推进版本。桥接测试覆盖创建/过期版本/未知项目/凭据标题、状态拖拽的拒绝与落盘、noop 拖拽不推版本，以及进度记录写正文 blob 后可读回。

## 提示词应用与恢复（第 107 轮）

共享提示词库迁移完成：预览计算目标正文的内容哈希与 plan_id，应用先写备份再换目标文件，恢复把备份正文带回目标；Codex 写用户级 AGENTS.md，Claude 写 ~/.claude/CLAUDE.md，自定义 CLAUDE_CONFIG_DIR 拒绝而不猜测。AGENTS.override.md 存在时拒绝 Codex 写入。plan_id 绑定目标、版本与正文，任一变化都要求重新预览。发布采用独占创建备份 + 暂存文件读回 + 原子改名，读回不一致或目标并发变化都中止且备份保留。

## MCP 配置写入

Go 桌面已接通 `mcp_apply`，并与 Rust 逐字节对拍通过。编辑路径改为「解析器记录位置、只拼接被寻址的键或表」：capabilities 用完整 TOML 解析器（`github.com/pelletier/go-toml/v2` v2.4.3）保留每个赋值与表头的字节范围，`table_edit.go` 据此改值、删除条目或整表、追加新条目；不再重建条目，也不再按字面表头匹配。写前用 `preservesKeys` 复核目标上下文中每个非受控字段与 Rust 语义一致，任何漂移都在落盘前拒绝。

真实 Rust 夹具覆盖五种布局（表头、内联、mixed、dotted、带引号名称）× 四步操作（编辑、启停、删除、新增）；首步对拍完整预览（含 `plan_id`）与回执，新增与删除另对拍配置语义。Go 另测：非目标内容逐字节不变（含 CRLF 与字符串里的伪表头）、高级字段留存、超限与重复表拒绝且不创建备份。

披露：后续步骤的 `plan_id` 以本实现落盘后的字节省略对拍，因为两种写入器对被改行的空白保留方式不同；条目增删与字段语义仍逐条比对。BUG-021 已关闭。

## 档位应用与重新应用

\`provider_apply_profile\` 与 \`provider_reapply\` 迁入 Go。计划阶段（\`PlanCodexApply\`）复现 Rust 的七条判据：旧 Chat 档位拒绝写入、Codex 原生 profile 存在时拒绝、目标 Provider 含 http_headers/env_http_headers/experimental_bearer_token/query_params 或 requires_openai_auth 时拒绝、根键 model/model_provider 就地替换、只在明确选过时写 model_reasoning_effort、Provider 表只更新 name/base_url/env_key/wire_api 四个键、其余键与注释不动。

真实 Rust 夹具覆盖 7 种情形：既有根键与既有 Provider 表、空文件（需新建 model_providers 与子表）、只有其他 Provider、带推理档位、原生 profile 拒绝、认证字段拒绝、旧 Chat 拒绝。前四种（含新建父表时 Rust 会输出的空 model_providers 表头）逐字节相同，后三种错误文案逐字相同。

写入顺序与 Rust 一致：独占创建 config-毫秒.toml 备份 → 复查 revision → 原子替换 → 保存 applied.json。备份名同毫秒冲突即拒绝而不是覆盖。应用记录写不进去只报 record_warning，不算切换失败（配置已落盘）。重新应用读取上次应用记录，没有记录时明确拒绝。

档位应用沿用 Rust 的通用失败提示「配置切换未完成，请刷新核对配置与备份」。

## 工作空间档位应用与恢复（第 112 轮）

`workspace_apply_profile` 与 `workspace_restore_profile` 已接入 Go。操作先持久化为 `pending`，再写配置。成功后登记备份名并标记为 `applied` 或 `restored`。配置写入失败时登记 `failed`，并返回原始错误。

应用前核对工作空间版本及其档位引用。恢复还要绑定同一工作空间、同一档位和同名备份的已完成记录。日志损坏、超限或格式不受支持时，保留原件并拒绝写入配置。配置已写入但日志最终更新失败时，回执保留备份名，返回空 `operation_id` 并提示核对配置。

工作空间目录从档位库读取可选档位。旧 Chat 档位可以显示，应用时仍要求 Responses。Rust 夹具中的三种日志结果与 Go 写出的文件逐字节一致。HTTP 测试从目录选择与保存组合开始，覆盖预览、应用、日志查询、备份恢复和过期工作空间版本拒绝。

工作空间复用档位写入的备份判据。BUG-022 的 Rust 九例对拍和 HTTP 回归已覆盖独立档位与工作空间两条路径。

## 观测会话与来源关联（第 114 轮）

`task_sources` 与 `session_open_observed` 接入 Go。会话来源现在是服务端持有的完整样本：`ObservedSources` 只在引擎采样后整体替换，空样本表示「采样过、没有会话」，未发布表示「本构建没有采样器」，两者分别返回 200 空表与 503。

来源身份由语义证据推导：数据库会话必须用解析器选中的行键并匹配该档位声明的数据库路径，指向工具而不是猜会话；文件路径的来源只有在信号带语义指纹时才成立，活跃态还要求进程存活且选中事件的时间在窗口内。指纹另存事件身份，数据库 revision 变化只改指纹不改身份。

`session_open_observed` 匹配完整来源（agent、会话、线程），点击陈旧会话被拒绝而不是打开另一个会话；`task_link_source` 改为从当前观测样本取来源，不再从已保存任务里反查（旧实现会把「曾经关联过」当成「现在仍然观测到」）。响应不包含转写路径或原始指纹。

## 事件推送（第 115 轮）

`event.listen` 通过同源 `/api/events` 接收服务器发送事件。每个 WebView 共享一条 `EventSource` 连接，按事件名分派，最后一次退订后关闭连接。任务与团队资源写入成功后发布版本号，设置保存后发布设置快照。被拒绝的任务编辑通过命令回执返回错误。

事件流只发送连接期间发布的消息。订阅队列有上限，队列满时会丢帧。初次加载时，页面通过各自的读取命令取得当前状态。

Chromium 回归验证了外部保存后自动显示新版本、保留编辑草稿、暂停保存，直到用户确认采用最新版本。真实 HTTP 测试核对了成功写入后的事件和被拒写入的行为，隔离的 macOS WKWebView 收到了合成设置写入后发出的事件。

## 从任务提醒打开工作台

侧边栏的任务提醒通过 `task_show_workbench` 打开命名工作台窗口。Go 按任务快照版本、任务归档状态和当前运行身份复核点击，随后唤起或创建工作台。窗口显隐操作由 Wails 在主线程执行。

工作台从最多 32 条的队列按顺序读取导航意图。正常事件队列满时，独立的通知仍会唤醒工作台；事件流重连也会通知有待处理的意图。只有工作台形态接收并读取这条队列。

观测服务不可用时，任务页继续加载已保存快照。无来源的任务会显示观测不可用提示。Chromium 验证真实侧边栏点击能定位同一任务的冷启动与已连接工作台，macOS 隔离探针验证了工作台的创建、详情定位和隐藏。

## 摆位（第 117 轮）

`place_island`、`place_sidebar`、`set_dock_edge`、`set_sidebar_width`、`snap_nearest_edge` 改用与 Rust 同一套纯数学：细条锚点模型、侧边栏贴边铺满、最近边选择，全部放在 `go-core/placement`。窗口比工作区还大时退回工作区原点而不是算出负坐标；工作区 0×0 时不会出现 NaN。

桥接层把工作区与窗口几何抽象成 `FrameControl`，测试用记录器核对每次请求的帧。Wails 实现用 DIP 窗口边界与屏幕工作区，按 `screen_follow_mode` 选屏（跟随窗口所在屏 / 主屏 / 内置屏 / 外接屏），取不到目标屏时回落主屏。`set_sidebar_edge` 保存后立即重新摆位，与 Rust 一致。

侧边栏宽度上下界统一到 280/720（NaN 回落 420）。Go 设置此前自带 320 下界，会把 280..319 静默改写；BUG-024 已修复，两处现在引用同一常量。

原生移动尚未实测：本轮验证的是数学、桥接与构建，隔离 Wails 探针留待下一轮。

## 工作台空闲租约（第 118 轮）

`set_workbench_draft` 让页面把草稿状态报给后端。隐藏工作台时开始的 90 秒释放计时由后端控制：代次失效（重新显示）或草稿未保存都不会释放；只有仍然隐藏且草稿已保存的窗口会被销毁，并清空待读的导航意图。

租约规则逐条对照 Rust 的两个测试（新建窗口视为草稿未知、重新显示作废旧代次）。桥接测试用手动计时器验证隐藏后延迟释放、草稿阻止释放、重新显示使旧计时器无效，以及坏参数不改变状态。

## 开机自启（第 119 轮）

`set_launch_at_login` 与 `launch_at_login_state` 接入 Go。后端以 launchd LaunchAgent 的 plist 为可见注册状态：启用时原子写入 plist 再 `launchctl bootstrap`，注册失败就删除 plist；关闭时先 `bootout`，失败则保留 plist。命令返回的是操作后的实际读数，不是请求的布尔值——系统拒绝时界面会显示「系统拒绝了」。

路径通过 `--launch-agent-dir` 与 `--launchctl` 注入，测试在临时目录用假 `launchctl` 验证真实文件与调用序列，包括 bootstrap 与 bootout 分别失败时的诚实回读。

## 窗口排列能力探测（第 120 轮）

`window_layout_capabilities` 与 `window_layout_open_permissions` 接入 Go。macOS 实现直接读取 AXIsProcessTrusted，不主动弹权限请求：没有辅助功能权限时返回 `supported=true`、`permission_granted=false` 和说明，页面据此隐藏窗口列表并展示授权入口，而不是把「没有权限」伪装成「没有窗口」。

打开系统设置使用 `/usr/bin/open`，区分无法启动与退出码非零两种失败；命令返回错误而不是静默成功。桥接层用可注入的 `LayoutAccess` 验证字段逐字过线、拒绝状态带原因、权限入口失败会报给页面。

## 技能来源清单（第 121 轮）

`skills_package_inventory` 接入 Go。它按工具（Codex 的 `.agents/skills`、Claude Code 的 `.claude/skills`）列出候选目录，只承认真实目录加普通 `SKILL.md`：目录链接、缺失元数据都标为不可用并保留原因，Claude 的 `synced` 与 `anthropic-skills` 视为保留名不纳入同步。目录不可读或超过 200 项时整档记为 unavailable 并给出说明，不把读失败推断成空。

清单只返回名称、工具、可用标记和指纹代次；路径与目录身份留在内存，供后续预览核对。Go 测试覆盖目录链接不跟随、缺元数据、保留名、根目录不是目录以及超过上限五种情形，桥接测试核对命令返回的字段。

## 技能安装记录（第 122 轮）

`skills_package_recoveries` 接入 Go。它读取 `.agents/.agentisland-skill-installs` 里的收据，按目标树与保留包的实际指纹判定 `applied`、`inactive`、`conflict`，读不清的记录保留原件并标为 `unreadable`，排序按创建时间倒序再按 id。

指纹用与 Rust 相同的树扫描：条目排序后按名字长度、名字、类型位、内容长度与内容做 SHA-256；拒绝隐藏与凭据文件、大小写冲突、链接与特殊文件。恢复 revision 也按 Rust 的调试字符串格式计算，便于后续恢复命令复核同一记录。

Go 测试覆盖 applied/inactive/conflict/unreadable 四种状态与 revision 公式，桥接测试核对命令返回的状态、名称与目标。

## 技能恢复预览（第 123 轮）

`skills_package_restore_preview` 用已核对的安装记录和两棵目录树计算差异。目标或记录版本变化时要求刷新，最多显示按路径排序的前 100 条，同时返回完整差异数量。预览只读取目录和记录。Rust 实际安装及更新生成的两份收据与预览夹具覆盖移回首次安装和恢复更新前版本。

技能来源与恢复记录的目录链按父目录描述符逐级打开，拒绝跟随符号链接。文件读取设上限并复核身份和元数据。旧收据缺少目标字段时按 Rust 规则识别为 Codex，未知目标或尾随 JSON 令记录不可读。

## 技能恢复写入（第 124 轮）

`skills_package_restore` 在预览的基础上执行恢复。两个方向都不用复制并覆盖的做法：首次安装把保留包移回技能目录，更新过的版本则在 macOS 上交换两个完整目录。动作前再次核对目标、保留包和结果，动作后读回安装记录与目录树，收据和客户端启停配置不动。

Rust 实际安装和更新生成的两份夹具包含恢复后的既有状态、结果回执和读回记录；Go 与它们逐字段一致。变异测试表明去掉交换标志或专属发布标志都会让恢复误覆盖或误报。

## 技能安装与同步（第 125 轮）

`skills_package_sync_preview`、`skills_package_apply`、`skills_package_cancel` 接入 Go。预览记录 5 分钟有效期、最多 16 个待处理，并核对来源目录身份、已装版本与保留名；确认时把整包暂存到安装记录，重扫校验后写入收据，再核对目标与记录目录身份，首次用专属发布、更新用原子交换，最后读回。

同步预览先核对清单代次、来源目录身份与 `SKILL.md` 的文件戳，再把完整包复制到另一个工具；工具专属字段和正文语法不转换。

Rust 真实安装与更新生成的夹具与 Go 的预览、回执、收据、记录逐字段一致；随机事务 id 及其派生的记录版本号只核对形状与公式。目录预览依赖的原生选择器尚未接入；元数据解析用 yaml.v3，锚点与文档数量限制与 Rust 的 YAML 预算不完全相同。

## 网关判据迁入 Go（第 199 轮）

GW-03/04/05/06 的**判据层**迁入 Go：四协议兼容矩阵（`gateway_protocol`）、六策略确定性选择与嵌套组（`gateway_routing`）、首规则/AND/意图降级/黏性/Strict/意图缓存（`gateway_conditions`）、重试资格分类（`gateway_retry`）与有序降级链（`gateway_fallback`）。Go 侧新包 `go-core/gateway`，五个模块都是纯函数，不碰网络、不读时钟。

按 ADR 0046 的对拍口径，Rust 侧仍是真值：新增 `app/src-tauri/src/gateway_fixture.rs` 作为 env 门控的夹具出口（`AGENTISLAND_GATEWAY_FIXTURE_DIR`），产出 561 条用例——矩阵 20 格、策略选择 360 组、组校验 5 组、组展开 1 组、重试分类 120 组、降级链 10 组、规则匹配 32 组、意图缓存 2 组、路径边界 9 组、路由序列 2 组。Go 侧逐条比对决策结果：两侧对同一批输入必须给出同一个答案。

门禁 `gateway.goparity`（`scripts/test-go-gateway-parity.py`）重新生成夹具、要求与入库夹具逐字节相同、再跑 Go 侧比对，因此入库夹具陈旧也会红。变异验证注入 11 处（weight 种子常数、smart 的健康度与用量决胜方向、429 的归类、重试预算上限、路径边界改回前缀、时间窗结束分钟、缓存 TTL 边界、限流是否降级、降级链长上限等）全部被对应断言捕获；其中「已知健康度优于未知」一处最初**没被抓住**，据此补了「未知健康度排在前面」的候选集才真正覆盖到那条分支。

Rust 全量回归 1882 passed / 0 failed。尚未迁的是流中失败状态机、SSE 增量解析、工具调用聚合、usage 字段映射，以及网关转发层本身。

顺带修掉一条**依赖真实机器状态的门禁**：`remote_status` 的「离开」判定读的是系统输入空闲时间（CoreGraphics），`TestRemoteStatusReadsSettingsWithoutSecretValue` 直接断言它为 true——于是这条测试只在「没人碰键盘鼠标」时才通过，机器一有人操作就红。`task08.go_desktop` 因此长期飘红。桌面 API 补了 `Presence` 注入点（与既有的 `Now`、`Window` 同一路子），生产路径仍读原生探针，测试改注入确定值。修后该门禁在有人操作机器时同样通过。

## 主线切成 Go：Rust 全部归档（第 200 轮）

按 [ADR 0046](../../docs/adr/0046-go-rewrite-migration.md)，`main` 从此**只有 Go**。Rust/Tauri 实现（`app/src-tauri/` 183 个文件 + `vendor/` 149 个文件）从仓库删除，完整状态在分支 `archive/rust-final-2026-11-29`（9522ebe）；只服务 Rust 的 34 个脚本一并退役（`build-app.sh`、`release.sh`、`restart-app.sh`、`native-gates-vm.py`、`automation/artifact.py`、`automation/render-update-manifest.py`、Windows 片段与整 crate 检查、入口能力矩阵与扩展矩阵、无头日志二进制检查等）。

这一轮真正动了判据层的地方有三处：

1. **对拍夹具从「可再生」变成「冻结」**。第 199 轮那套 `gateway.goparity` 门禁靠 Rust 侧 `gateway_fixture.rs` 重新生成夹具、要求与入库夹具逐字节相同。Rust 归档后这条再生链断了，561 条用例（`go-core/gateway/testdata/` 10 个文件）**冻结入库**，成为 Go 侧唯一的外部 oracle。门禁改为直接跑 Go 的 `./gateway` 包对拍夹具。代价说清楚：**改夹具等于改判据**，夹具不再是「由真值自动校对」的东西了。
2. **协议矩阵的文档核对从 Rust 改指 Go**。原来 `scripts/test-protocol-matrix.py` 解析 Rust 的 `cell()` 匹配臂；现在是 `go-core/gateway/protocol_doc_test.go`，直接用 `Matrix()` 的返回值逐格比对 `docs/spec/协议兼容矩阵.md`，并要求文档指向唯一声明处 `go-core/gateway/protocol.go`。这条门禁在文档没改时能过、改了矩阵表立刻变红——变异验证过。
3. **通知键名契约换了落点**。`app/src-tauri/tests/fixtures/contracts/notify-keys.json` 迁到 `go-desktop/internal/engine/testdata/notify-keys.json`，浏览器回归与 Go 侧读同一份文件；`go-desktop/internal/engine/notify_contract_test.go` 断言 `EngineState` 的 JSON 键名与事件类型/开关键清单一致。

另外补上一处**迁移期漏掉的语义**：Rust 版在看板 no-op（revision 未推进）时不广播 `tasks://changed`，Go 桥接原本无条件广播。已在 `go-desktop/internal/uiassets/ui.go` 加守卫（`result.Revision != expected` 时才广播），否则所有窗口会在没有真实变化时重拉快照。这条是 `scripts/test-task-board-drag.mjs` 的静态锚点断言逼出来的——把命令从桥接里改名后该回归立刻变红。

界面命令接线的不变量也换了实现：`scripts/lib/go-commands.mjs` 从 Go 桥接源码扫出命令表（`case "…"` 与 `request.Cmd == "…"`），浏览器回归据此断言「界面调用的每个命令都已接线」；此前这条锚在 Rust 的 `tauri::generate_handler!` 上。命令名一律含下划线，所以通知器的事件类型开关（`completed`/`attention` 等）不会混进命令表。

主线切换时，注册表从 182 项检查收敛到 93 项：38 项 `cargo` 定向单测随实现归档，仍可用的改指 Go（新增 `go.core` 跑 go-core 全量单测，`gw03.protocolmatrix` 与 `not01.contracts` 是两项新建的 Go 门禁）。`package`/`native`/`soak`/`release`/`manual` 五个 profile 删除，并新增一条不变量：**profile 只能存在于它的驱动脚本还在时**。

Go 主线的 macOS 本地打包由 `scripts/package-app.sh` 与 `scripts/package-dist.sh` 提供，使用 ad-hoc 签名。恢复后的 `package` profile 包含实际构建、隔离回归与分发包三项检查，注册表现有 96 项；v0.1.0 已于 2026-11-29 手动发布为 GitHub Release。Developer ID 签名与公证待建。Rust 迁移前基线为 1882 passed / 0 failed / 17 ignored。

## 未确认提醒的重启恢复（第 194 轮）

显式指定 `--settings-dir` 时，事件队列把最多 64 条待处理提醒及 1024 条身份写入 `notify-ledger.json`。文件只含身份、登记过的档案 ID、规范化事件类型、毫秒时间戳、耗时和外部投递标记；正文、详情、会话目标与客户端名字不会落盘。重启后恢复的提醒使用固定占位文案，不伪造原始正文。

读取采用不跟随符号链接的受限打开，拒绝宽权限、超大、损坏、未知版本或未知档案的文件，原字节保留且状态明确标记为阻塞。写入由后台线程取最新快照，先暂存、设权限、同步、读回后原子改名；确认提醒也会持久化。状态发布 generation / attempted_generation / saved_generation / pending 与失败计数，退出时等待最后一代写完。身份重放计入重复；显式身份配不同正文计入冲突；容量淘汰单独计数，重启恢复的身份再次出现只算重复，不凭空声称冲突。

## 状态索引数据库（ZCode / WorkBuddy）

Go 按档案声明的查询读取最新会话状态：`awaiting_approval` 等十五个请求态转为待确认，`completed` / `done` 等五个完成态仅在十五分钟内报完成。状态词先转小写并只保留字母数字，因此大小写与下划线差异不影响识别。ZCode 已有 JSONL 信号时优先 JSONL，只有 JSONL 没有结论才查询 `tasks-index.sqlite`；WorkBuddy 与 WorkBuddy AI 直接查询各自的 `workbuddy.db`。库文件超过 24 小时不读，查询失败在快照中保留诊断。

## MiniMax Code 运行时库

Go 只读查询 `~/.minimax/v2/sqlite/runtime-state.sqlite` 的会话与用量表。`started` 状态在五分钟内报在途；`idle` 只有在同一会话存在不晚于更新时刻、且相差不超过一分钟的用量记录时才算完成，避免把从未使用过的空闲会话报成完成。归档会话不参与完成判定。

## OpenCode 与 Xiaomi MiMo 会话数据库

Go 以只读模式查询两款工具各自的 `.local/share` 数据库，兼容 `message` / `session` 与 `session_message` / `session_v2`。两套表并存时优先使用新表。以最近更新会话中的最新消息判定状态，在途窗口为 5 分钟，完成窗口为 15 分钟。Go 与 DimAgent 共用 SQLite 打开和 WAL 采样逻辑。Token 用量及任务来源钻取仍待接入。

## DimAgent 会话数据库

Go 从 `~/.dimcode/v2/dimcode.sqlite` 只读查询最新会话的最新消息。只有 assistant 消息的最后一段含非空 `endTime` 才产生完成信号，信号保留 15 分钟。采样纳入 WAL 中已提交的消息，并使用数据库和 WAL 中较新的修改时间。缺库时无信号，查询失败时快照携带诊断。DimAgent 的 Token 用量账本与任务来源钻取仍待接入。

## Roo Code 任务会话（第 198 轮）

Roo Code 与 Cline 共用 `ui_messages.json` 形状，但扩展目录不同。Go 采样器现在分别定位 `saoudrizwan.claude-dev` 与 `rooveterinaryinc.roo-cline` 两套任务目录；Roo 没有独立进程，状态新鲜时仍生成快照。

## Antigravity 记录会话（第 197 轮）

Go 采样器从 `~/.gemini/antigravity/brain` 下的 `transcript.jsonl` 读取记录。未回答的 `ask_question` 报待确认并带出问题原文；工具调用报动作行；最终回答保留完成态 15 分钟。

这一族的在途保护期只有 5 分钟：记录文件持续追加，旧行留着不代表还在跑，因此超过 5 分钟的在途信号逐拍退回无信号。

## DSH 投影会话（第 196 轮）

Go 采样器从 `~/.dsh/sessions` 与 `~/.dsh/storages/session_projcache/sessions` 选择最新的 `.json` 投影。等待批准的投影优先报待确认；仍在刷新的投影报标题与步骤，超过 30 分钟退回无信号；轮次结束保留完成态 15 分钟，指纹带会话、轮次与总步数。投影读不出与格式不符分别带诊断。

## Qoder 会话状态

Go 采样器每分钟在 `~/.qoder/projects` 更新 JSONL 候选，并在采样时按最新修改时间排序。读取上限为 8 MiB 和末尾 600 条非空记录。待确认优先于在途工具，同一人工指令的续跑共享完成身份，缺少人工轮次时使用会话文件身份。完成信号最多保留 15 分钟，桌面完成状态仍需满足引擎的近期写入条件。

目录扫描最多深入 4 层，保留修改时间最新的 16 个候选。探测采用第一个有信号的会话。文件身份、大小或修改时间变化时重新解析，读取失败时继续探测。若所有候选都读不出，快照在 `session_probe_health` 中给出失败原因、路径与观测时刻，五分钟内有效；此时不把文件修改时间当作近期活动。

## 原生显示器验收前置（第 188 轮）

macOS 锁屏时 CoreGraphics 的在线显示器仍为 1，活动显示器列表却返回 0，会话字典标记 CGSSessionScreenIsLocked。原生枚举用例据此显式跳过并写明原因；这不等于原生布局验收通过，桌面解锁后仍须实际复跑。

## 会话事件入队

采样器将会话探针产生的待确认和完成事件加入队列。事件 ID 由档案、事件种类和会话指纹计算，避免同名指纹相互覆盖。配置设置目录后，账本也能对这两种事件跨重启去重。

主循环从同一份队列快照读取队首与待处理数，审计读取队首副本。关闭当前事件后，下一条按入队顺序显示。完成事件包含工作时长，待确认事件包含经私密文本检查的问题文案。

事件入队时绑定跳转目标，快照通过 `event_navigation` 发布队首及排队事件的目标。Codex 使用产生提醒的 rollout 标识打开对应会话，其他有桌面入口的工具打开已登记的应用。关闭或淘汰提醒后，对应目标随队列移除。跳转时复核事件与档案的归属以及调用方提供的预期 URL。外部通知发送仍待迁移。

## 完成去重跨重启（第 184 轮）

Go 桌面显式指定 `--settings-dir` 时，在该目录读写 `dedup-state.json`；沿用 Rust 版本 2 结构和 SHA-256 身份，最多保留 512 条。Rust 写出的账本 Go 能读，Go 写出的完成身份 Rust 能读；Rust 持锁时 Go 不改动账本字节。

## 自检覆盖会话探针（第 182 轮）

`run_selftest` 新增 6 条合成断言：Claude 待回答的 AskUserQuestion ⇒ 待确认、工具结果收口后不再在途、Codex `task_complete` ⇒ 完成、Cline `followup` ⇒ 待确认、ZCode 超过三分钟的旧请求不算活动、Claude 结果事件键可生成。

全部使用内存中的 JSON 合成数据，不读真实会话。

## Cline 会话探针与无进程快照（第 181 轮）

迁入 Cline/Roo `ui_messages.json` 探针：最后一条消息是 `ask=command/tool/followup/plan_mode_respond` → 待确认（80 字截断），`say=command/command_output/tool` → 在途中，`say=completion_result` → 完成。指纹包含数组下标，避免同长度提问撞键。

Cline 没有独立进程，采样器在 `~/Library/Application Support/{Code,Cursor}/…/saoudrizwan.claude-dev/tasks` 找最新 `ui_messages.json`；有信号时即使进程没命中也会生成一张会话快照，没信号则维持原离线行。

## 默认家目录（第 180 轮）

未显式传 `--codex-home` / `--agent-home` 时，启动改为回退到家目录：Codex 用 `~/.codex`，会话/技能根用整个家目录。此前旗标默认空，真实运行时 Claude/Codex/ZCode 会话与 token 扫描都不会发生。

显式旗标仍然优先；空家目录（拿不到 `UserHomeDir`）保持空，不猜路径。

## ZCode 会话状态探针（第 179 轮）

迁入 ZCode `model-io` JSONL 探针：最近一次请求的最后一个工具调用算在途动作，`completedAt` 三分钟内才算活动；过期或无工具调用但三分钟内则写「正在推理」，其余回退到进程/文件信号。

采样器在提供 `agentHome` 时扫 `~/.zcode/cli/rollout` 的最新文件；信号过期后会按分钟重算，避免把一次旧请求永久显示为工作中。

## Claude 结果事件键（第 178 轮）

完成态指纹接上 Rust 的 artifact 结果键：只接受主记录（`isSidechain=false`）、规范小写 UUID、`stop_reason=end_turn/stop_sequence`、全部内容块为 text 且至少一段非空；键为 `sha256([uuid, message])`（键排序与 UTF-8 直写对齐 serde_json）。

Rust 夹具逐值对拍；不满足条件时回退到文本指纹。

## Codex 会话状态探针（第 177 轮）

迁入 Codex rollout JSONL 探针：function_call / custom_tool_call 在途（`request_user_input` 视为待确认）、output 按 call_id 收口、task_complete 完成、reasoning 清掉完成信号、user 消息清空在途。

采样器每分钟找 `codexHome/sessions` 下最新 rollout，读尾部 256KB 并跑探针；与 Claude 一样写入 attention/working/completed、current_action。

仍未移植 artifact 结果去重键；ZCode 等方言未覆盖。

## Claude 会话状态探针（第 176 轮）

迁入 Claude Code JSONL 尾部探针：等待用户确认（AskUserQuestion / ExitPlanMode）、在途工具（按工具名给出「运行/修改/读取/搜索」文案）、文本回复即完成；用户中断短语会撤销更早的在途调用，子代理条目单独计数。

采样器每分钟找最新的 Claude 会话文件，读尾部 256KB（最多 400 行）并跑探针；待确认 → attention、在途 → working、完成 → completed，同时填 current_action 与子代理数。

仍未移植 artifact 结果去重键（暂用文本指纹）及 Codex/ZCode 等其它方言。

## 无头自检 CLI（第 175 轮）

`agentisland --selftest`（也接受 `selftest`）现在走无头入口：不启动 UI、不建引擎，直接跑合成检查并打印 `✅/❌` 文本，有失败时退出码 1。

输出格式与 Rust `Report::text` 一致（首行标题、逐条结果、末行总结）。

## 终止复核接入 argv（第 174 轮）

`terminate_agent` 的身份复核不再只看进程名与路径：读取该 PID 的 argv，按档案的 `cmdline_hints` 与解释器脚本入口再判一次。名字对不上但脚本入口对得上的 CLI 也能被正确认；复核不过仍然直接返回，不发信号。

## 调用契约守卫（第 173 轮）

新增 Go 侧 `every_invoke_has_a_backing_command` 守卫：扫描 `app/ui/js/*.js` 的静态 `invoke(...)`，要求每条命令都在 Go 路由里，或登记为已知缺口（claude plan 6 条、项目授权 6 条）。

解析支持一个 case 列多条命令；当前 125 条调用全部有落点或缺口登记。

## OTLP 版本与自检装机项（第 172 轮）

OTLP 报文的 scope `version` 不再写死，改为使用应用实际版本（空值回退 `dev`）；测试解析请求体验证。

自检补上装机探测的三态组合：缓存未热给「未核实」、CLI 命中给「已安装」、缺应用包证据不判「未安装」。

## 采样器读取 argv（第 171 轮）

采样器现在用 `sysctl(KERN_PROCARGS2)` 读取解释器进程的 argv：遇到档案没按进程名命中、但登记了 `cmdline_hints` 时，用真实脚本入口再判一次。只对 node/bun/python 进程取参数，避免每拍扫全部进程的参数。

自检里的 npm CLI 断言与真实采样路径由此接通；argv 读取失败按「没命中」处理，不阻断其它档案。

## 命令行提示匹配（第 170 轮）

迁入 Rust 的进程身份判定：名字命中或 argv 的脚本入口命中 `cmdline_hints`；解释器（node/bun/python）会解析出真实脚本，不把业务参数当入口。路径 `contains` 有则必须命中、`excludes` 命中即否决。

自检新增 npm CLI 命中与路径排除两条断言；采样器尚未读取 argv，接入是下一步。

## 任务效能统计（第 169 轮）

迁入任务耗时统计：`duration <= 0` 不记、每个档案只留最近 100 条（丢最早）、窗口按 `now - timestamp <= 24h`（含未来时间戳）；总时长与平均时长排版与 Rust 同口径（`0秒` / `4分钟` / `1小时5分` / `—` / `3分12秒/次`）。

Rust 夹具逐值对拍，自检新增两条效能断言。Go 桌面把采样到的任务耗时发布到快照 `work_stats`。完成信号须有对应会话的近期写入，至少观测到 3.5 秒工作才纳入 24 小时统计。待确认、离线与进程身份变化会清除工作起点。完成指纹最多保留 512 条。Go 预览显式提供 `--settings-dir` 时，在该目录读写 `dedup-state.json`。账本沿用 Rust 的版本 2 结构和 SHA-256 身份，只保存哈希。跳过历史完成身份后，时长窗口仍从本次启动重新累计。损坏、旧版或未来版本账本会保留原件并退回内存去重。已有文件加锁并复核身份、修改时间与内容，首次写入采用独占发布。

Cline 按分钟发现会话文件，近期的会话信号可在没有独立进程时参与统计。会话超出活动窗口后恢复离线，已记录的时长仍可从快照读取。

## 无头自检（第 168 轮）

`run_selftest` 现在跑一组合成检查：活动判定四态、相对时间文案、档案唯一性/数量、进程匹配的命中与不误报、临时文件活动、卡死三态、待办往返与坏文件恢复、安装「未核实」语义。全部只碰合成数据或自己的临时目录。

与 Rust 自检相比仍是子集（缺少任务效能、更多探针与平台路径项），命令已先可用。

## 会话活动信号（第 167 轮）

采样器每分钟读一次会话目录，按档案取最近修改时间；运行中的进程若在设置的活动窗口内有会话写入，就判为 working，并把「刚刚 / Ns 前 / Nm 前 / Nh 前」写进最近活动。没有信号仍是 `—`，不冒充「刚刚」。

时间文案与 Rust 的 file_ago_text 同口径。

## 用量修订与按文件去重（第 166 轮）

扫描器对齐 Rust 口径：可修订的流式消息在同一文件内取「最完整」的一版（token 数更大者），不是先见先算；普通身份按文件去重，Codex 的 response_id 才跨文件归并。

测试覆盖同文件两版修订取大、同一消息出现在两个文件时各算一次、跨文件 response 重复只算一次。

## Token 报表导出（第 165 轮）

迁出 token 报表：按 day/week/month 扫各来源根，统计周期用量与费用、未计价来源提示、按用量降序的 Markdown 表；CSV 带 BOM 与公式注入护栏，文件名统一 `AgentIsland_TokenReport_`。

`token_report_csv` 与 `token_report_markdown` 接线，缺省/非法周期按 day。Rust 夹具逐字节对拍两种格式。

## Claude 方案采集核心（第 140 轮）

Go 已迁入只读的 Claude 方案采集协议与内存缓存：严格 JSON（逐层拒绝重复键）、只接受 `PreToolUse` + `ExitPlanMode`、正文上限 64 KiB、输入上限 512 KiB、最多保留 32 条 / 2 MiB 正文、15 分钟 TTL；私密或疑似凭据正文不落缓存，并撤销同一调用的旧引用。来源必须位于配置的 transcript 根目录内、文件名与 session 一致、路径链无符号链接且不可被他人改写。事件绑定要求工具输入属于同一条主 assistant 消息，正文只在已绑定的精确事件上可读。

Go 另迁入 hook 配置的纯逻辑：识别凭据键与 env 引用、拒绝字面量密钥、逐层严格 JSON、256 KiB 上限、只增删本工具拥有的 `ExitPlanMode` 组，未知组元数据保留；多出的同名 hook 视为归属冲突。

Unix socket 接收器与 `--claude-plan-hook` 收集命令也已迁入 Go：私有目录 0700、socket 0600、同用户对端校验、4 字节大端长度帧、750ms 交换上限、单帧 EOF 校验，拒绝时不写入缓存；收集命令从 stdin 读取有界正文并等待 0/1 ACK。

配置存储已迁入 Go：严格读取现有设置、版本化 owner 标记、原子写入 0600、独占备份目录与 receipt；启用/停用都要求 revision 未变，备份达 20 条即拒写。

备份恢复也已迁入：只有当前配置与备份记录的 after 摘要一致、且保存的正文仍安全时才可恢复。

生命周期核心已迁入 Go：显式启用/暂停、配置 revision 绑定、持久化 opt-in、启动自检、缓存清空与 0/1 ACK 计数；配置变化时自动恢复会停在 changed 状态并清空缓存。

六个 `claude_plan_*` UI 命令已接线：状态、启用/停用/恢复的预览与确认、暂停、取消；页面展开后读真实状态，配置写入前必须核对 revision。备份清理入口也已接线：核对 receipt 后把备份移入废纸篓，Claude 配置保持不变。

## 项目授权策略

Go 能解析 Rust v2 授权策略并核对锚记录中的原始字节摘要、epoch 和 revision。v1 只在无锚读取路径识别，供逐项目重新确认。macOS 目录身份沿用 Rust 的设备号和 inode 布局，通过打开的目录句柄取值，复核时拒绝符号链接和同路径替换的目录。

macOS 钥匙串读写沿用 Rust 的服务名与账户名；策略写入采用文件锁、pending 日志、锚写入回读、策略发布、committed 锚写入回读、删日志的顺序。策略与锚只匹配一份精确字节摘要，旧策略回放、缺失策略、权限过宽、符号链接和损坏内容均拒绝；未锚定的 v1/v2 策略只在显式重新确认后采用所选项目并生成新 epoch。原生钥匙串的隔离 VM 验收仍待完成。

Go 桌面接入项目授权的六条命令。系统目录选择只生成五分钟有效的一次性确认令牌。确认时复核项目、目录身份和策略 revision。角色与历史采集有独立版本，已授权项目须先撤销才能删除。命令走现有的 `/api/invoke` 路由，静态调用守卫要求每条调用都有实际路由。

## 通知状态（第 150 轮）

Go 桌面通过 `remote_status` 返回通道配置、静默时段、事件开关和钥匙串条目存在性。写入与删除沿用 Swift/Rust 的固定条目名。飞书 Webhook 和 OneBot 令牌在写入前校验。

`remote_send_test` 和通知核心共用策略、传输和最近记录。发送测试遵守总开关与事件类型开关，跳过静默、在场与节流判定，仅尝试一次。自动发送的节流预登记覆盖首次请求与重试。临时失败重试一次，连续三次临时失败停止重试，成功后复位。429/503 单列为限流。最近 20 条记录包含被策略挡下的结果，收到的服务端消息和凭据不进入历史。

Go 采样器新增的 completed/attention 事件会异步交给通知调度器，外发不再占用采样线程；钥匙串读取仍在策略闸门之后。在场信号接入 CoreGraphics 的输入空闲与主显示器睡眠查询，锁屏与 Rust 一样暂按未锁屏处理。外发延迟统计已接入：从实际网络尝试开始计时，保留最近 1000 条非负样本，按 nearest-rank 计算 p95；负样本计入 discarded 并阻止达标判定，至少 20 条有效样本才给出结论。入队延迟（服务入口到事件入队）仍待接入。SMTP 使用 465 隐式 TLS，实际服务端验收仍待完成。

## 用量明细报告（第 139 轮）

`get_report` 不再只有演示数据。Go 按 Agent 组装分析页所需的用量明细：24 小时与累计总量、按模型分布、30 天逐小时桶，以及会话来源核对表。会话来源只记录会话服务与请求模型，身份必须与同文件的 `session_meta` / `turn_context` 记录一致才对得上，对不上的用量记为未核对。字段名与前端契约一致（`context24h`、`usage`、`models24h`、`models_total`、`hourly30d`）。全部 Agent 汇总时按模型与小时桶合并，来源表最多 32 行。没有可读来源时 `usage` 为 `null`，可读但无用量的来源保留零值。汇总包含部分来源时，合计下显示未计入的工具来源数量。实时采样及用量导出使用同一套 JSONL 目录与文件读取判定。可读空目录保留实测零，未读取的数据在实时卡片及 Markdown 中显示 `—`，CSV 用量字段留空。JSONL 扫描或 SQLite 明细查询中断时，失败批次的已读记录不进入计算。合计用量 `grand_total` 在任一运行中工具缺少读数时为 `null`，界面显示 `—`；没有工具在运行时为实测零。OTLP 在合计未知时省略 tokens/cost 两条 gauge，实测零照常发送。

## SQLite 用量账本

Go 读取四族记录型用量：DimAgent 的 `usage_ledger`、MiniMax 的 `local_runtime_token_usage`、OpenCode 与 MiMo 的 assistant 消息，以及 ZCode 的 canonical `message` 表。Dim 的净 token 为 `promptTokens − cacheReadTokens` 加 `completionTokens`；OpenCode 为 input + output + reasoning + cache.write；ZCode 为 input − cache.read 加 output。数据库成本是记录值。ZCode 的 rollout 是 SQLite 账本的镜像。实时采样、分析页及 day/week/month 导出在账本可读时采用其结果，包括空账本。账本缺失或读取失败时回退到 rollout。DimAgent 等有独立 JSONL 和 SQLite 记录的来源仍按 Agent 合并。JSONL 根也覆盖 WorkBuddy 两个 projects 目录。

## 用量扫描与 Codex/Claude 取数（第 164 轮）

新增根目录扫描：递归读 JSONL，按用量行解析求和，response/message 身份全局去重，24 小时与累计分开统计，并记录按模型分布。

采样器每分钟扫 `~/.codex/sessions` 与 `~/.claude/projects`、`~/.claude/sessions`，把 token 用量写进对应快照；未配置根的档案保持未知而不是 0。总量汇总改为对快照求和。

## JSONL 用量行解析（第 163 轮）

迁入三种 JSONL 用量方言：Claude 的 `message.usage`、Codex 的 `token_usage_record.payload.usage`、ZCode 的 `response.usage`。缓存命中按方言决定是否从输入扣减，未知模型写 `unknown` 且不编价；时间戳按 UTC 换算。

Rust 生成三组夹具逐字段对拍（token 数、成本、模型、身份、跨文件/可修订标记、时间戳）。

## 成本费率表（第 162 轮）

迁入 Rust/Swift 同源的模型费率表：37 条，顺序即语义（更具体的模式在前，`RateFor` 取首条命中）；估价按 3:1 输入/输出混合单价乘以总 token，估不出来返回 `null`，不编价。

金额排版同口径：零为空串、低于一美分为 `<$0.01`。Rust 生成夹具逐条对拍费率、混合单价与 100 万 token 估价。

## 卡死三态与持续观测（第 161 轮）

采样器维护每个档案的「首次观测」与「高 CPU 起点」：观测窗口不足时 `is_hung` 为 `null`（不宣布清白也不判卡死）；窗口足够后，CPU 高负荷持续达到设置里的 runaway 时长才判 `true`，否则 `false`。CPU 降回阈值以下就重置高负荷起点，离线则清空观测状态。

阈值与时长来自设置（不是硬编码），健康评分接上三态。

## 健康评分（第 160 轮）

把 Rust 健康评分的可观测维度迁入：CPU ≥80 扣 25 分、≥50 扣 10 分；未运行给 100 分「待机休眠」；死锁/CPU 本轮无法判定时不扣分，但把「健康」降级为「观测不全」并说明原因。

快照不再写死 0 分；运行中快照按实际 CPU 得出评级与建议，离线快照按未运行口径。测试覆盖无进程、未知、高负载、中负载与 CPU 无窗口。

## 采样身份与安装刷新（第 159 轮）

进程采样补读启动时间：CPU 差值只在同一 PID 与同一启动时间之间计算，PID 复用不会造出虚假高占用；首次采样没有差分窗口，CPU 保持未知。

安装扫描缓存改为每 60 秒按需刷新，运行中新装的应用能被看到。

## 安装状态扫描（第 158 轮）

新增 `go-core/installed`：扫 `/Applications` 与 `~/Applications` 的 XML Info.plist 取 `CFBundleIdentifier`，再按 PATH 与常见目录探测 CLI；binary plist 或读不到的文件会让这趟扫描失去否定能力，相关档案保持「未核实」。

采样器启动时汇总档案进程名做一次扫描，离线行写入三态 `installed`；不把「没扫到」硬判成「没装」。

## 离线档案行（第 157 轮）

采样状态现在覆盖全部档案：匹配到进程的给真实 PID/CPU/内存，其余补一条 `offline` 行（`installed` 保持未知而非 false），与 Rust 引擎的「每个档案一条快照」对齐。

## OTLP 指标导出（第 156 轮）

`go-core/otlp` 迁出 OTLP/HTTP JSON 导出：只发四个聚合 gauge（tokens 总量、成本、运行中数量、待处理事件），不接受凭据、不跟随重定向、5 秒超时；HTTPS 或仅回环 HTTP，建连前判定。

`export_otlp_metrics` 接线；测试用本机临时 HTTP 端点验证报文、无 Authorization、回执字段与传输策略拒绝。

## 终止代理命令（第 155 轮）

`terminate_agent` 先按档案复核：PID 必须在安全下限之上、名字命中档案进程名、可执行路径满足包含/排除规则；复核不过直接返回。通过才走 SIGTERM + 300ms 优雅期，仍在则 SIGKILL。

验证与终止逻辑拆成可注入的纯函数，测试用假 kill/alive，不碰真实进程。

## 审计 Markdown 导出（第 154 轮）

Markdown 审计报告按 Rust 版式迁入：头部合计与口径说明、健康与资源表（带出处后缀、无差分窗口用 `—`）、会话源不可读单列、Token 表（未取到用量整行 `—`）、最近 20 条事件流水。

`audit_report_markdown` 和 `report_text` 的 Markdown 格式从当前队列按队首到队尾写入最多 20 条事件。关闭提醒后，下一次导出会更新流水。报告头部使用当前引擎快照的 Token 和成本总量。Rust 生成的版式夹具与 Go 输出逐字节一致。

## 审计 CSV 导出（第 153 轮）

迁出审计报告 CSV 生成：表头、本地时间、公式注入护栏（OWASP 触发字符）、RFC 4180 转义、没取到用量留空而不是写 0，文件名口径统一由一处生成。

`audit_report_csv` 与 `report_text --format csv` 已接线；markdown 导出仍未迁移，明确返回 503。Rust 夹具（含公式样式名称）逐字节一致。

## 外部事件与通知命令（第 152 轮）

`go-core/events` 迁出有界事件队列：队首可见、其余入 64 项上限的恢复尾，身份去重；`clear_latest_event` 是确认队首并推下一条，不是覆盖式清空。

`notify_external` 按档案大小写不敏感地校验投递目标，并把深链类型别名归一到同一种事件类型；未知档案返回 false。`open_agent_session` 现在也能按事件 id 找到对应工具并跳转。

## 窗口控制命令（第 151 轮）

`reposition_now` 复用现有的定位逻辑：按当前设置的工作区、贴边与锚点重新摆放指定宽高的岛窗；`collapse_to_tray` 广播 `ui://collapse` 交给界面收拢，不直接改窗口状态。

## 派生进程树（第 150 轮）

`go-core/trees` 迁出纯函数建树：按父 PID 广度遍历、全局已访问集合防环与重复挂载、逆层序装配子树；CPU 无差分窗口用 `null` 表示而不是 0，并单列有读数的子进程数。

采样器补读父 PID 与可执行路径；`agent_process_tree` 从引擎快照拿到工具 PID 后现场构建进程树，找不到时返回 `null`。CLI 侧未做递归，避免深链爆栈。

## 月末预估（第 149 轮）

把 Rust/Swift 同口径的月末预估迁到 `go-core/forecast`：24 小时活跃度线性外推到当月天数，预算乘用饱和运算防溢出，金额与 token 排版（含 `12.00M` 尾零与 `$0.00` 兜底）只在一处实现。

`token_forecast` 使用启用工具的 24 小时用量与设置中的日预算。没有启用来源或任一来源缺少用量读数时返回 `null`。使用实测读数时，预测公式与 Rust 的五组夹具逐字段一致。工作台用量分析在来源不完整时保留已读用量，暂停月底预估。

## 工具扫描与设置保存命令（第 148 轮）

补齐 `provider_scan_tools`：按 CODEX_HOME（或显式目录）下的 `config.toml` 是否存在报告 Codex 安装状态，路径原样返回；不猜配置内容。

`save_settings` 与 `patch_settings` 走同一份设置校验，保存后广播 `settings://changed`。

## 会话跳转命令（第 147 轮）

`open_agent_session` 现在走会话目录：按工具筛出可跳转项，`expectedUrl` 必须命中同一条目，否则报「对应会话已更新」；不带 URL 时选最近修改的会话。事件跳转（横幅里的具体事件）仍缺，明确返回 503 而不是乱跳。

## 档案图标与下限字段对齐（第 146 轮）

Rust 档案夹具补上 `glyph`、`emoji`、`cpu_floor`、`category`，Go 档案表同步扩展并逐字段对拍；采样器改用档案的图标与下限，工作判定不再只有全局阈值。

## 实时进程采样与引擎状态（第 145 轮）

新增 `go-desktop/internal/engine` 与进程采样器：列出运行进程、读取 CPU 时间与常驻内存，按档案进程名匹配，按「档案下限抬高、设置阈值判定」的方向给出工作/空闲；状态含快照、总量与通知占位，每 2 秒通过 `engine://tick` 推送。

`get_engine_state` 在非演示模式下返回真实采样；`get_report` 在引擎可用但无用量时按 Rust 语义返回 `null`，不再报 503。

测试覆盖阈值方向与状态聚合，并在本机验证能读到进程与内存。

## 引擎演示状态 schema 对齐（第 144 轮）

用 Rust `apply_demo()+state()` 生成合成状态夹具，Go 的 `--demo` 状态按同一 schema 补齐：快照的观测结论、健康、工作统计、来源、内存/动作、待确认事件，以及通知延迟与持久化占位。

新增 schema 对拍测试：递归检查 Rust 夹具的每个键在 Go 合成状态中都存在（值允许因演示数据不同）。这样 UI 读取的字段不会因迁移而缺失。

## 演示状态与动效探针启动（第 143 轮）

`--demo` 与 `--motion-smoke` 现在会返回带明确 `demo:true` 的合成引擎状态与用量报告（两个工具、工作/待确认两档），不再依赖尚未迁移的采样器；未开演示时 `get_engine_state`/`get_report` 明确返回 503。

动效探针启动补上：`--motion-smoke` 强制 island 形态、把 `--motion-edge` 写入隔离设置、放宽预览所需的排期存储参数，以便按原生验收脚本直接启动；`get_boot_args` 的 demo/expand 不再是固定 false。

## 动效探针命令（第 142 轮）

桥接新增 `motion_probe_frame` 与 `motion_probe_finish`：仅当 `--motion-smoke` 显式开启时可用；帧命令返回原生窗口位置与可见性，结束命令按结果退回退出码。

同时补上 `--demo`/`--expand` 启动参数，`get_boot_args` 不再固定回 false；`--motion-smoke` 会同时打开合成演示布局并启动探针调度，60 次内未启动则按失败退出。

Go 测试覆盖未开启拒绝、帧读取、启动标记与结束回调。

## 恢复预览命令（第 141 轮）

`go-core/layout` 补上 `PreviewRecovery`：按历史修订找到记录与槽位，把历史位置绑定到当前同工具的新窗口，检查历史位置是否仍在当前屏幕工作区内；生成一次性的恢复预览，并在应用时把 `recovery_of` 写回历史。

桥接新增 `window_layout_recovery_preview`；Go 测试覆盖工具不一致、历史修订过期、位置超出屏幕，以及恢复应用后新记录带父记录。

## 布局应用与撤销命令接线（第 140 轮）

原生 Handle 补上 `Inspect` 与 `Write`：写入前复核身份与几何，按「只缩不放」的顺序设置尺寸与位置，再双采样读回；AX 设置失败会返回具体原因并尽量读回实际矩形。

桥接新增 `window_layout_apply` 与 `window_layout_undo`：应用会重新读取屏幕、消费预览并把意图写入历史；撤销只接受最近一次操作。测试用假 Handle 走完「候选→预览→应用→撤销」全链路，不触碰真实窗口；原生写入路径尚未在真实窗口上验证（按纪律不写用户状态）。

## 布局规则命令接线（第 139 轮）

桥接新增 `window_layout_resolve_rule` 与 `window_layout_save_rule`：解析时先按规则修订号取规则，再按窗口快照版本选择唯一候选；保存时把选择校验成工具列表与屏幕偏好，写入规则存储并返回新修订。

权限与窗口快照失效的提示沿用 Rust 文案；Go 测试覆盖解析成功、保存新规则与同名拒绝。

## 原生窗口枚举与布局命令（第 138 轮）

新增 `go-desktop/internal/layoutnative`：用 CoreGraphics 读屏幕几何与缩放，用进程表匹配内置代理档案，再用 Accessibility 逐个应用读取窗口的位置、尺寸、标题、可移动/可缩放、最小化与全屏状态；读不到的窗口给出具体警告而不是静默跳过。

桥接新增 `window_layout_candidates` 与 `window_layout_preview`：前者把枚举结果固定成带修订号的快照，后者在辅助功能权限可用时按选择顺序生成 15 秒预览；权限不可用时明确拒绝。本机实测：1 块屏幕、能读到真实窗口标题；当前没有匹配档案的 GUI 工具在运行，所以窗口数为 0（不是枚举失败）。

## 布局应用服务（第 137 轮）

`go-core/layout` 把快照、预览、执行与历史串成一条服务调用：应用前复核预览身份与版本、15 秒有效期、目标屏幕的工作区与缩放，并把意图写入历史；写入失败会结算失败记录（结算也失败则明确报出），成功则回填执行身份，结算失败时返回「窗口已执行…」的警告而保留撤销。

撤销只接受最近一次操作，并过滤掉原位置屏幕已断开的窗口（这些窗口保留撤销入口，提示重新连接后重试）。

Go 测试覆盖：预览只能用一次、过期与屏幕变化拒绝、历史记录落盘、撤销恢复与断开屏幕。

## 窗口历史记录补全（第 136 轮）

`go-core/layoutstore` 补上窗口历史的 `Begin` 与 `Finish`：开始记录会生成带工具与目标位的待核对记录，完成时按执行结果写回实际位置与结果，执行身份、范围与重复都核对后才发布；外部改动导致修订变化时拒绝覆盖，原件保留。

同时把默认修订从哈希改为 Rust 约定的 `absent`，并补齐校验：工作空间身份与版本、槽位身份唯一、工具属于已知档案、结果与阶段一致。发现桌面测试里的历史夹具本身不符合 Rust 规则（finished 无执行身份、槽位无结果），已修正夹具。

## 布局执行编排（第 135 轮）

`go-core/layout` 增加执行编排：任何写入前先逐个复核窗口身份、限制与几何；计划失败即整体不写。写入后按实际矩形判定成功、部分成功或失败，部分成功也保留撤销记录；有临时缩移时，一旦失败立即停止。

撤销先检查冲突：窗口被之后改动过要先看到冲突再显式确认；已关闭或换了身份的窗口直接跳过，暂时不可用的窗口保留撤销以便重试；恢复仍走同一套几何与计划。

Go 测试复刻 Rust 的六个 fake-handle 场景（预检漂移、部分失败、用户漂移、窗口关闭、暂时不可用、身份替换）全部一致。

## 代理档案名对齐（第 134 轮）

新增 `go-core/agents` 的完整身份表（26 个档案的 id、名称、bundle id、进程名、命令行提示、路径包含/排除），由 Rust `builtin()` 生成的夹具逐字段校验；同时把导航表里 9 个与 Rust 不一致的名称改齐（DimAgent、Claude、ChatGPT / Codex、Xiaomi MiMo、Trae CN、TraeWork、ima.copilot、Hermes Agent、DeepSeek Harness）。

规则存储的工具校验改为查询这张表：只有带桌面 bundle 的档案才算合法工具；导航名称另有对照测试，漂移即失败。

## 布局规则存储补全（第 133 轮）

`go-core/layoutstore` 补上 `Save` 与 `Get`：保存先按修订号核对，名称去空白后查重，成功后版本加一并原子替换；读取按修订号与身份查找。

校验文案与下限对齐 Rust：版本/容量、身份、名称、工具数量与模板窗口数、间距范围都有各自的提示；工具是否属于已知档案由注入的校验器决定，桌面端尚未接入注册表前不做推断。

测试覆盖修订冲突不写文件、同名拒绝、去空白、间距/窗口数/空工具拒绝、注入校验器与名称长度。

## 布局快照与预览（第 132 轮）

`go-core/layout` 增加服务层：枚举结果替换为带版本号的快照，按窗口矩形与屏幕的重叠面积自动标注所属屏幕；60 秒内可用，刷新会清空旧预览并提升版本。

预览只接受快照里的窗口 id 与屏幕 id，按选择顺序生成 15 秒有效预览；时间溢出不生成。规则解析会按工具查找唯一候选，缺失或多候选、带限制或枚举不完整时不自动选择。

Go 测试复刻 Rust 的五个服务场景（顺序、过期、刷新失效、溢出不生成、重复身份与不完整枚举）。

## 布局写入时序与读回（第 131 轮）

`go-core/layout` 增加 `Adjust` 与 `Settle`。调整先只缩小需要缩的维度，移动到目标位置，再按需放大；每次写入后读回，连续两次匹配才接受，等待上限 600ms、间隔 40ms，超时保留最后读数并报「窗口尚未到达目标位置」。

身份读取失败或返回无效尺寸会立即停止后续写入，不重放写操作。Go 测试复刻 Rust 断言的八个场景（延迟移动、约束边缘、最小尺寸、身份丢失、抽样次数与写次数），全部一致。

## 布局执行顺序（第 130 轮）

`go-core/layout` 增加有界执行计划：先按同一进程域判断窗口是否可安全移动，必要时只对一个窗口做一次临时缩移，再逐个落到目标位；最多 16 个窗口，候选、临时位与障碍矩形都逐点核对，不用重试循环。

`Matches` 保留 1 点读回容差，`Verify` 在每次写入前复核身份、限制与最小尺寸。Rust 生成 12 组夹具（含交换、负坐标、16 窗轮转、障碍、不可移动、重复目标、无效几何与限制），Go 与步骤序列及错误文案一致。

## 布局几何（第 129 轮）

新增 `go-core/layout`：按逻辑点计算窗口摆放（左右并排、主窗与辅窗、网格），保持显式选择顺序，保留负坐标屏幕原点与缩放。校验失败返回与 Rust 相同的文案；不可移动、不可缩放、低于最小尺寸或带原生限制的窗口会标出限制而不清空。

Rust 生成 21 组夹具（含间距边界、重复身份、空屏幕、空间不足与限制场景），Go 逐组比对几何与错误文案。后续候选、预览与执行命令会复用这层。

## 技能清理（第 128 轮）

`skills_package_trash_preview`、`skills_package_trash` 接入 Go：预览只读取记录目录并核对只含 `package` 与 `receipt.json`，确认时把整条记录移入 `~/.Trash`（名字为 `AgentIsland-skill-record-<uuid>`），目标技能与启停配置不变。

清理前复核记录身份、修订与目录链，移出后读回废纸篓条目、身份与修订，来源消失才算成功；链接的废纸篓、额外条目、超大收据与非规范 id 都会保留原件。Rust 真实清理夹具对拍预览与回执，另有拒绝与重放测试。

至此技能页的 14 条命令全部由 Go 实现。

## 技能目录选择（第 127 轮）

`skills_package_choose` 接入 Go：页面调用时由桌面层打开只选目录、不创建目录的原生面板，取消返回 `null`，选中后立即走预览（5 分钟有效、不落盘）。选择器通过接口注入，测试用假实现覆盖取消、选中、面板失败与目标工具不支持。

面板挂在常驻窗口上；未接入选择器或技能包存储时返回 503，不推断空路径。

## 技能正文编辑（第 126 轮）

`skills_package_edit_read`、`skills_package_edit_preview`、`skills_package_edit_close` 接入 Go。读取时固定目录身份、树版本、frontmatter 与展示正文，票据 30 分钟有效、最多 16 个；保存预览只替换正文，元数据与资源保留，正文超过 4 MiB 或含已识别凭据会被拒绝。

确认时复用安装路径：先核对来源目录与树版本，再暂存、写收据、发布并读回；旧包保留，可从记录恢复。Rust 真实读取、预览与保存生成的夹具与 Go 的正文、预览、回执一致；frontmatter、资源文件与漂移拒绝另有测试。

## Skills 启停

`skills_preview` 与 `skills_apply` 共用计划，复核配置版本、技能文件元数据与计划身份。已有条目按解析所得字节位置修改 `enabled` 值，首次关闭时追加 `[[skills.config]]` 条目。事务暂存并同步原始配置，再以独占链接发布备份。替换配置前重新核对版本，写后读回并返回验证结果。

Rust 测试生成双条目夹具。Go 对拍备份、配置字节和回执，校验选中条目的注释、空格与高级字段。HTTP 桥接测试覆盖首次关闭、计划不符、过期重放和技能文件内容核对。技能包安装、恢复和移除仍待迁移。

