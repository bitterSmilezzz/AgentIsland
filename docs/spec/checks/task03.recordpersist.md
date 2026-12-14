# task03.recordpersist：监督层写运行记录 + daemon 启动恢复

> `record_persist.go`；`StartSupervisedRun(..., lease, record)`；`RecoverOnStartupAt`；`daemon.go` 在 schedule 同目录下 `managed-run/` 恢复。

变异见隔离副本 2/2（record flush、runID）。
