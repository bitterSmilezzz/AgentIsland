# 调度只读探针

`--schedule-snapshot --schedule-store <path> [--now <ms>]`，走统一的无头分派。

## 为什么要有它

[33 调度服务](33-schedule-service.md) 已经能读任务表并算出下一次到点时刻，但它**只活在进程里**——没有 Tauri 命令，也就没有办法从外面看一眼它读到了什么。

没有观测手段的能力不算接上了：出了问题只能靠猜。

## 三条纪律

| 纪律 | 理由 |
| --- | --- |
| **只读** | 不改文件、不建 WebView、不订阅 hook、不外发。`ScheduleService::open` 本身不落盘（只有 `tick` 才会写） |
| **必须显式给路径** | 没有默认值——猜一个默认值就会去读用户真实的配置，而探针绝不该碰用户真实状态 |
| **读不懂就说读不懂** | store 损坏时打印错误并非零退出，**不**就地修复、**不**当空表 |

## 输出

```json
{"schema":1,"now_ms":0,"next_wake_ms":1800000,"tasks":[{"id":"hourly","spec":"Hourly { minute: 30 }","state":"Active","fire_count":0,"missed_count":0,"next_occurrence_ms":1800000}]}
```

损坏时：

```json
{"schema":1,"error":"task store is corrupt: not valid json"}
```

## 实测（真实二进制，不是只跑用例）

```
valid_exit=0   {"next_wake_ms":1800000,...,"next_occurrence_ms":1800000,...}
corrupt_exit=2 {"error":"task store is corrupt: not valid json","schema":1}
bad.json bytes after: { broken   ← 原文件未被改动
```

## 变异

| 变异 | 结果 |
| --- | --- |
| 探针把 store 写回去 | 「不存在的 store 被建出来了」/「重写了 store」（只读用例单独跑也红） |
| 坏 store 走 0 而不是 2 | 「坏 store 没有按非零退出」 |
| 缺路径时用默认值 | 「usage error」用例见到 `exit=0` 与一份快照 |

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml schedule_probe` → **7 passed**。

仍缺 Tauri 命令与界面接线、LaunchAgent 形态、端到端验收。
