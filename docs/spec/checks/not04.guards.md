# not04.guards：手机推送的设备注册、配对与撤销判据（库层首片）

> 实现：`go-core/pushguard/guard.go`；用例：`go-core/pushguard/guard_test.go`（6 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/push_guard.rs 的纯判据部分

## 渠道推送 ≠ 设备管理

`PushKind.Channel` 走设备入口 → `channel_misrouted`；只有 `NativeApp` 由设备表管理（`DeviceManaged()`）。类型层就分开，不把第三方中转的通道当作自有设备。

## 配对码

`IssuePairingCode(code, now, ttl)` 一次性、有时效（ttl < 1s 抬到 1s）；`PairingCode.Valid(now)` 为 `now < expiresAt`（恰好到期即无效）。`RegisterWithCode`：错码/过期码拒；成功后**立刻消耗**；同一设备 id 重复注册**幂等**（更新 token 与 lastSeen、清 revoked，不产生第二个实例，`PairedAt` 保留首次配对时间）。

## 撤销即失效

`Revoke(deviceID)` 把设备标为 revoked 并**清空其离线队列**；`Precheck(NativeApp, 已撤销)` → `device_revoked`（立即拒，不进网络重试）。未知名设备 → `device_not_found`。

## 离线补偿

`EnqueueOffline`：撤销中的设备不累积；同一 `eventID` 不重复进入；超过 `CompensateCap = 20` 淘汰**最旧**的一条。
`DrainOffline(deviceID, now)`：取出仍在 `<= CompensateWindowMS`（24h，含边界）内的通知并清空队列；超窗的不补发。

## 变异（隔离副本 13/13 被拒）

渠道算设备管理、配对码不消耗、过期码被接受、到期边界变含等、ttl 下限丢失、撤销后仍可推、重新配对不清 revoked、重复注册产生新实例、撤销设备仍累积、撤销不清离线队列、幂等去重去掉、cap 淘汰最新、窗口边界变不含边界。

## 边界（诚实清单）

**没有做**：APNs/FCM 真机推送、自有移动 App、点击通知的深链跳转、设备注册表的持久化——需移动端工程与苹果/谷歌开发者凭据。本项只移植了归档里不依赖真机的纯判据，NOT-04 因此从 `planned` 变为 `partial`。
