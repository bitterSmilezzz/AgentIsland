# task03.leasestore：租约目录落盘、扫描与回收分拣

> `lease_store.go` + `lease_store_test.go`（9 用例）；复用 `historystorefs.atomicReplace`.

| 变异 | 用例 |
| 硬编码 TTL=1 | `SweepHonoursTheLeasesPolicyTTL` |
| 扫描不安全文件名 | `ScanSkipsUnsafeFileNames` |
| 读出路名/内容不一致 | `RejectsIdentityMismatchOnRead` |
| Clear 空操作 | `ClearRemovesFinishedRuns` |

缺：启动时接线写入监督循环、与运行记录联合 apply。
