# Go 迁移第一段 · 排期快照

[Go 核心模块](../../go-core/go.mod)的首个入口读取 Rust 版 v1 排期文件，输出同一格式的只读快照。开始落地前已在本机保存相对 HEAD 19637c26 的 184 个变更路径，并逐条复核归档内容。

| 对拍范围 | 结果 |
| --- | --- |
| 四类排期、任务状态、旧字段缺省、无存储与闲置兜底 | Rust 和 Go 输出相同 |
| 跨月跨年、夏令时空档与回拨、半小时和四十五分钟偏移 | Rust 和 Go 输出相同 |
| 重复 ID、坏 JSON、未来 schema、非法计数与运行 ID | 退出码为 2，错误 JSON 相同，原文件与目录内容保持原样 |
| Unicode 任务 ID、完整的无符号 64 位计数 | 字节一致，包括分隔符与反斜杠字面量 |

暂停、取消和结束的任务仍显示下一拍预览。唤醒只考虑启用与额度耗尽的任务。回拨重复的墙钟分钟选较早的一拍，空档跳过。26 个夹具经真实 Rust 与 Go 命令对拍通过。

## 复跑

```sh
mkdir -p .scratch
cargo build --locked --manifest-path app/src-tauri/Cargo.toml --bin agentisland
go -C go-core vet ./...
go -C go-core build -o ../.scratch/go-schedule-reader ./cmd/agentisland-core
python3 scripts/test-go-schedule-parity.py --rust app/src-tauri/target/debug/agentisland --go .scratch/go-schedule-reader
```

Go 1.27.4 在本机对一次源码改动执行构建耗时 0.20 秒。该测量限于首个无桌面依赖的命令。Windows amd64 交叉编译通过，原生执行待验。生产调度仍由 Rust 提供。Go 的写入、运行身份与恢复验证见[下一段迁移](go-schedule-write.md)。[验证脚本](../../scripts/test-go-schedule-parity.py)

