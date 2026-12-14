# task03.leasepersist：监督层镜像租约到磁盘

> `lease_persist.go` + `supervised.go` 可选 `LeasePersister` 参数。

启动写入、Heartbeat/sync 续写、终态 Clear；落盘失败则启动拒绝并回收进程。

产品守护进程仍未传入 Store。

## 接线点

- `StartSupervisedRun(..., leasePersist, recordPersist)`
- `flushDisk` = 租约 + 记录
- 落盘失败 → `StartRefusedByLease` 并 Abort
- 变异 3/3（record_persist 另有 2/2）
