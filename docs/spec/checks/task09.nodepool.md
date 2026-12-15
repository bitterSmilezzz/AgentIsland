# task09.nodepool：多机器节点注册、心跳、派发与租约判据（库层首片）

> 实现：`go-core/nodepool/pool.go`；用例：`go-core/nodepool/pool_test.go`（9 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/machine_node.rs 的纯判据部分

## 注册与心跳

`Register(id, label, caps, maxConcurrency, now)`（`maxConcurrency` 至少 1）→ online；`Heartbeat(id, now)` 续约，并把 offline 节点**带回 online**（未知节点返回 false）；`SweepHeartbeats(now)` 把 **online** 且 `now - last >= HeartbeatTimeoutMS`（60s，含边界）的节点标为 offline。离线/满载节点 `CanAccept()` 为 false。

## 派发

- `DispatchAuto(task, required)`：在**在线且满足全部能力**的节点中选**空闲槽最多**者；**并列时按 id 字典序最小**（确定性，不随 map 迭代序变化）；无候选 → `queue`。
- `DispatchTargeted(task, target, required)`：未知名 → `rejected/machine_not_found`；能力不匹配 → `rejected/capability_mismatch`；离线或满载 → **`queue`（绝不强塞）**；否则 assign。
- **同一任务不重复派发**：已持有租约的任务再派（自动或指定）→ `rejected/task_already_leased`，且不会给任何机器多占槽位。

## 租约（release / preempt / verify）

- `ReleaseSlot(machine, task, version)`：必须带**授予的版本**。无租约 → `no_lease`；非持有者 → `not_holder`；版本过期 → `stale_lease`，**拒绝且不动账**（迟到释放不能踢掉新持有者）。
- `PreemptTo(task, newMachine)`：**先只读校验目标可接**（存在且 `CanAccept`），失败时账完全不动（不先减旧机器）；成功才减旧加新、版本 +1。错误码 `task_not_leased` / `new_machine_not_found` / `new_machine_busy_or_offline`。
- `VerifyLease(task, machine, version)`：只有**当前持有者 + 当前版本**为 true；重连的旧机器拿旧版本必须为 false（防脑裂）。

## 变异（隔离副本 15/15 被拒）

并列取最大 id、选最忙、心跳边界变严格、离线仍可接、去掉容量检查、重复派发自动/指定都允许、release 忽略持有者、release 忽略版本、无租约 release 成功、preempt 到忙节点允许、preempt 先减旧再校验、preempt 不推进版本、verify 忽略版本、心跳不恢复 online、离线目标被强塞。
其中两处是第一轮复查抓到的：`VerifyLease` 忽略版本**首轮存活**（只断言了持有者变了的情形）——补「同持有者、错版本必须 false」后才被拒；`CanAccept` 去掉容量的变异字符串写错未生效，改写后两用例变红。

## 边界（诚实清单）

**没有做**：真实网络、节点注册的持久化、真实任务执行（需 TASK-03 执行体）、云沙箱（需云凭据）。本项只移植了归档里不依赖执行体与网络的纯判据首片，TASK-09 因此从 `planned` 变为 `partial`。
