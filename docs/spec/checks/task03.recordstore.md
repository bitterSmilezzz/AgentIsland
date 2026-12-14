# task03.recordstore：运行记录落盘与启动恢复

> `record_store.go` + `recovery_startup.go`

RecordStore 原子写/三态 Lookup；ApplyRecovery 只写 reclaimed；RecoverOnStartup 扫租约→PlanRecovery→落笔→清残留租约（unknown 租约保留）。

监督循环写记录与 daemon 调 RecoverOnStartup 未接线。
