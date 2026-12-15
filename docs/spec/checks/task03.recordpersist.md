# task03.recordpersist：监督层写运行记录 + daemon 启动恢复

> `record_persist.go`；`StartSupervisedRun(..., lease, record)`；`RecoverOnStartupAt`；
> `cmd/agentisland-core/daemon.go` 在 schedule 存储同目录下 `managed-run/` 恢复。

## 监督层写记录

`RecordPersister` 与租约镜像同路径：启动、心跳、阶段同步、取消都写 `RunRecord`；
终态带 `termination`。写入失败拒绝启动并回收已起进程（`TestStartSupervisedRunRefusesWhenRecordPersistFails`）。

## daemon 启动恢复

`runDaemon` 在打开 schedule 存储之后、进入常驻循环之前：

1. 由存储路径推导状态目录：`filepath.Dir(store)/managed-run`；
2. 调 `managedrun.RecoverOnStartupAt`（`leases/` + `records/`）；
3. 失败即退出码 **1**（不带着半份状态进入循环），成功且有回收则向 stderr 报数量。

三条用例在进入循环前就返回，因此能确定性地钉住这些决定（用例自身带 5s 超时：
若启动接线把恢复目录算错、或跳过恢复，用例会因进入常驻循环而失败，而不是挂住）：

| 用例 | 断言 |
| :--- | :--- |
| `TestRunDaemonRefusesAnEmptyScheduleStore` | 空存储路径 → 退出 2 |
| `TestRunDaemonStopsWhenManagedRunLeasesAreUnreadable` | `managed-run/leases` 不可打开 → 退出 1 |
| `TestRunDaemonStopsWhenManagedRunRecordsAreUnreadable` | `managed-run/records` 不可打开 → 退出 1 |

## 变异（隔离副本 4/4 被拒）

| 变异 | 被拒用例 |
| :--- | :--- |
| 恢复目录改成 cwd | 两条恢复用例（进入循环 → 超时失败） |
| 恢复失败返回 0 | 两条恢复用例 |
| 跳过恢复调用 | 两条恢复用例 |
| 打开存储失败返回 1（与恢复失败混淆） | 空存储路径用例 |

运行变异时若把恢复目录改到 cwd，会在包目录留下空的 `managed-run/`；跑完须确认工作树干净。

## 边界

daemon 仍注入 `schedule.NoExecutor`，到期任务记 `NotConfigured`；真实执行体待待决项第四节拍板。
