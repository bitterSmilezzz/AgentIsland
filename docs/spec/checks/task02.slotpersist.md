# task02.slotpersist：槽位租约落盘

> `go-core/managedrun/slots_store.go`

`SlotRegistry.Save(root)` 原子写 `slot-registry.json`；`LoadSlotRegistry(root)` 读回并校验。

- 版本计数器随租约持久化：重启后新租约版本仍高于旧版本，迟到释放不会踢掉新持有者。
- `used != len(leases)`、`version == 0`、`version > version_counter`、负上限 → `SlotStoreCorruptErr`，不静默归零。
- 读失败/超 1MiB → `SlotStoreReadableErr`。
- 缺失文件 → 空注册表（全新安装）。
- 下调上限后已持有租约保留（`used` 仍计、新占用被拒）。

边界：存储层只有单元测试；任务派发/跨进程锁未接入，需要执行体决策（第四节）。
