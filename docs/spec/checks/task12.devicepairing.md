# task12.devicepairing：扫码配对、能力差异与跨端写归属（TASK-12 首片）

> 实现：`go-core/devicepairing/devicepairing.go`；用例：`go-core/devicepairing/devicepairing_test.go`（4 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/device_pairing.rs 的纯判据部分

与 NOT-04（推送设备注册）同源但对象不同：NOT-04 管「推送送到哪台设备」，本项管「**谁通过扫码成为可信端**」与「**各端能力差在哪**」。

## 判据

- **配对码一次性、有时效**：`IssueCode(code, now, ttl)`（ttl < 1s 抬到 1s，默认 `PairingCodeTTLMS` = 120s）；`Pair` 用码绑定设备。用过再扫 → `code_invalid`（截图转发＝交出账号，必须一次性）；过期 → `code_expired`（`now >= expiresAt` 即过期，含边界）；未知码 → `code_invalid`；成功即标 `Used=true`。
- **按终端类型的能力差异**：`CapabilitiesFor` 去固定表——桌面 6 项全能力；手机 读任务/读方案/回答/收推送（**不能触发执行、不能管机器**）；Web 读任务/读方案/回答（**无推送**）。`CapabilityDiffFor(kind)` 的 `Unavailable` 必须**显式列出**，不静默隐藏。
- **未配对设备无任何能力**（`DeviceSupports` → false）。
- **跨端写归属唯一**：`Claim(claimID, deviceID)` 首次调用者取得归属；同设备可继续；**另一台设备 → `claim_held_by_other_device`**（两台设备各答一半是最坏的结果）。`ClaimsHeld(deviceID)` 只数该设备持有的。

## 变异（隔离副本 11/11 被拒）

已用码被接受、码不消耗、过期边界 `>=` 变 `>`、ttl 下限丢、手机多出 trigger_run、Web 多出 receive_push、桌面不全、未配对设备有权限、他设备 claim 被放行、claim 不记录、ClaimsHeld 数全部（首轮因未使用变量编译失败 → 改可编译变异后拒）。

## 边界（诚实清单）

**没有做**：二维码生成/渲染、服务端、存储、真正的 Web/移动端 App。本项只是归档里不依赖外部条件下的纯判据首片；TASK-12 仍为 partial（多端子系统不存在，且「收到／已读」等另案）。
