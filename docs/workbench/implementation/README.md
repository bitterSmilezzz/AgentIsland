# 具体实现文档

依据 [26 · 整体方案](../26-product-master-plan.md)拆分。目标契约与当前实施状态分开标注；规格中的目标不能单独证明 API 已可用。当前证据取自 main 工作区，各批验收以源码、回归与原生记录为准。

先读 [08 · 开发前方向与门槛](08-direction-and-readiness.md)，并用 [09 · 功能保留与追溯](09-baseline-and-traceability.md)检查每个批次的范围。

## 阅读与实施顺序

| 文档 | 解决的问题 | 前置 |
| --- | --- | --- |
| [01 · 契约与模块边界](01-contracts-and-modules.md) | 稳定身份、能力、状态、错误和命令分层 | 无 |
| [02 · UI 与导航动效](02-ui-and-navigation.md) | 三形态、组件、草稿、可中断过渡与原生几何 | 01 |
| [03 · 任务与人工关口](03-tasks-and-attention.md) | 普通待办兼容、任务/运行/产出、来源绑定 | 01；显示依赖 02 |
| [13 · Claude 方案只读采集](13-claude-plan-capture.md) | opt-in 采集、事件版本、短期正文、配置安装与鉴权边界 | 03、02 |
| [04 · macOS 窗口布局](04-macos-window-layouts.md) | 枚举、预览、权限、应用/部分失败/撤销 | 01；显示依赖 02 |
| [05 · 模型与连接](05-models-and-connections.md) | 现有档位归位、外部只读连接、配置适配 | 01、02 |
| [15 · 本机工具预算](15-local-tool-budgets.md) | 按工具预算、来源状态、受控保存、草稿和预警 | 02、05 |
| [16 · 自有执行历史容量测量](16-managed-history-measurements.md) | 合成密文/文件测量、当前证据边界与容量数字的定案条件 | TASK-05、ADR 0041 |
| [17 · 受管理运行事件与密文存储边界](17-managed-run-event-storage.md) | 区分来源观测 Run 与受管理运行，定义逻辑事件/密文段的边界与后续压力测量 | TASK-03、TASK-05、ADR 0041 |
| [18 · 受管理运行授权与执行者身份](18-managed-run-authorization.md) | 显式项目确认、本地策略存储、macOS 凭据锚与项目根身份核验；runner/生产接线待完成，Windows/Linux 授权关闭 | TASK-03、TASK-05、ADR 0040/0041/0043/0044 |
| [19 · 受管理运行密文段与聚合索引事务](19-managed-run-history-segments.md) | 段封套与 AAD 身份、意图→段→索引事务、崩溃恢复、容量、删除预览与备份清单；不接产品写入口 | TASK-05、ADR 0041/0042/0045 |
| [20 · 受管理运行 runner 身份握手](20-managed-run-runner-handshake.md) | 一次性口令 + 启动器记录的 pid 双判据；真起子进程的端到端用例；Run now 与停止语义待接 | TASK-03、ADR 0041/0043 |
| [45 · 一次性时间](45-schedule-once-time.md) | 「一次」任务改用用户选的本地时间；缺省/非法/已过去前后端都拒绝 | TASK-08 |
| [44 · 执行器契约](44-schedule-executor.md) | 默认执行器报「没有执行器」；成功/失败/未配置三种处置分开；把谎报改成明确报告 | TASK-08 |
| [43 · 常驻定时器](43-schedule-daemon.md) | 常驻 GUI 单例、保存后唤醒、退出释放运行器锁 | TASK-08 |
| [42 · 定时器运行器](42-schedule-runner.md) | 按点调 tick；修掉基线未持久化与 is_running 未持久化两个真实缺陷 | TASK-08 |
| [41 · 定时任务写入](41-schedule-actions.md) | 先校验再写、读不懂就不写、动作幂等；解析与存储对拍；命令不接受前端路径 | TASK-08 |
| [40 · 定时任务页](40-schedules-page.md) | 只读页；认不出的规格原样显示；坏 store 报「读不出来」不冒充空列表；id/规格转义 | TASK-08 |
| [39 · 调度视图与命令](39-schedule-view-command.md) | 探针/命令共用渲染、只读三层、命令不接受前端路径 | TASK-08 |
| [38 · 布局溢出](38-layout-overflow.md) | 三档窗口无横向滚动、文字不被推出视口或被裁；每档至少检查 20 段文字；反例必须报 | SUP-05 |
| [37 · 焦点可见](37-focus-visibility.md) | 真实 Tab 驱动、:focus-visible 生效、空壳 box-shadow 不算环、焦点须在视口内；反例必须报失败 | SUP-05 |
| [36 · 文字对比度](36-text-contrast.md) | WCAG AA 阈值、computed style、最近不透明祖先背景、禁用文字豁免；反例必须报失败 | SUP-05 |
| [35 · 热区与视觉](35-hit-areas.md) | elementFromPoint 命中测试：中心+四边中点必须命中自身、可点区域互不重叠；采四角会把圆角误报 | SUP-05 |
| [34 · 调度只读探针](34-schedule-probe.md) | --schedule-snapshot 走无头分派；只读、必须显式路径、坏 store 非零退出且不修 | TASK-08 |
| [33 · 调度服务](33-schedule-service.md) | 装配判据/运行时/驱动/存储；读不懂就拒绝启动、有变化才落盘、上层拒绝自己断言自己的状态 | TASK-08 |
| [32 · 调度任务持久化](32-schedule-store.md) | 读不懂就不写（保留原字节）、未知规格不悄悄丢、id 唯一、原子发布并校验可读回 | TASK-08 |
| [31 · 定时器驱动](31-schedule-driver.md) | 睡到最近到点时刻、闲置兜底 60s、时钟可注入、触发报告交给调用方 | TASK-08 |
| [30 · 事件触发器](30-event-trigger.md) | 去重键为 (任务, 来源, 上游 id)、表有界且报淘汰数、不合格的投递不占去重位 | TASK-08 |
| [29 · 调度运行时与离线恢复语义](29-schedule-runtime-offline-recovery.md) | 空隙只补最近一拍、暂停期间不记账、时钟回拨不重放、枚举有上限并标 truncated | TASK-08 |
| [28 · Git 名字判据](28-git-name-rules.md) | 五处各写一份 safe_branch 且规则不同 → 收成三档单点定义；跨模块一致性有用例盯住 | TASK-07 |
| [27 · 合并请求载荷](27-pull-request-payload.md) | head 未推送/本地远端/无改动/正文超限都拒绝而不生成；标题是唯一允许截断的字段 | TASK-07 |
| [26 · 远端地址的解析与脱敏](26-remote-url-parsing.md) | 解析结果不含用户信息、公共托管与自托管分开、认不出就拒；凭据判据按 scheme 分 | TASK-07 |
| [25 · 分支改动摘要](25-branch-change-summary.md) | PR 用的有界差异性描述：超限拒绝不截断、二进制单独计数、顺序确定、base 必须是祖先 | TASK-07 |
| [24 · 任务工作区会话](24-task-workspace-session.md) | 把「建→合→推→清」串成可恢复流程：清理排在交付之后、每步幂等、状态从 git 事实恢复 | TASK-07 |
| [23 · 推送任务分支到远端](23-git-push-to-remote.md) | 只推允许清单内远端、永不 force、推送前工作区干净、推送后读回远端 ref 复核 | TASK-07 |
| [22 · 真实合并与回退](22-git-merge-and-rollback.md) | 合并前试算不碰工作区、冲突 abort 并独立复核、回退只信显式 commit、默认拒绝脏工作区 | TASK-07 |
| [21 · 真实 git worktree 生命周期](21-git-worktree-lifecycle.md) | Rust 侧真实创建/清理 worktree：不覆盖已有路径、源仓库脏拒绝、清理独立复核、脏 worktree 默认不删 | TASK-07 |
| [06 · 平台适配](06-platform-adaptation.md) | Windows、Linux 交付项与 Web/移动边界 | macOS 完整验收后进入实现 |
| [14 · 隔离原生验收](14-native-vm-acceptance.md) | VM 身份、产物一致性、UI/Dock/单实例/CLI门禁及证据边界 | 07、08 |
| [07 · 实施与验收](07-delivery-and-acceptance.md) | 小批次交付、退出条件与验证命令 | 贯穿全部 |
| [11 · 提示词与用户指令](11-prompts-and-instructions.md) | 本地提示词库、Codex/Claude Code 用户指令预览/备份/还原与生效边界 | 02、05 |
| [12 · 本地 Skills 安装与恢复](12-local-skill-packages.md) | macOS 本地目录预览、发布/更新、持久恢复、记录移出与完整目标边界 | 02、05 |
| [10 · 工作空间](10-workspaces.md) | 项目/工具/档位/布局引用组合、核对、分项执行收据与恢复 | 02–05 已接入的内建模块 |

依赖允许先分别调研，不表示并行开发后续平台。macOS 的任务和窗口模块可各自推进，但合入前统一契约与页面生命周期；当前不要求多智能体并行工作。

## 范围约定

已有能力全部保留，详细清单见整体方案 §2。本轮实现规划聚焦体验收敛、本地任务、窗口布局、配置与可选服务。首个任务版本只组织和导航，不接管 Agent 执行或自动批准；内建能力融合优先，外部服务互操作只读，不接管请求，也不能替代功能融合验收（ADR 0023）。

文档描述的是实施规格，不是 issue tracker。开始具体代码批次时按 `docs/agents/issue-tracker.md` 在 `.scratch/<feature>/spec.md` 与独立 `issues/NN-*.md` 建执行记录；这里保留跨批次契约及验收，不记逐版流水。早期 03/04 文档是演进记录，本组与 26/25 是当前实现依据。
