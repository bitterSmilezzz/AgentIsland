# not01.intakelatency

## 判据与证据（自 registry source 迁入）

NOT-01 的需求口径是结构化 hook 进入本机 HTTP 服务到通知入队的那段延迟。此前 not01.queuesoak 的 p95 只量 Queue.Push，起点是队列入口而不是 HTTP 受理；remote.Latency 量的又是外发投递，由 not02.latencyconsistency 覆盖。两段都不是需求要的那条路径。现在在 go-desktop/internal/uiassets/ui.go 的 invoke 入口记录起点，覆盖读取和解码 HTTP 请求体以及等待写入锁。go-desktop/internal/uiassets/notify.go 在 TaskEvents.Push 成功返回后记样本；测量器在 notify_latency.go，生产启动在 cmd/agentisland/main.go 接线。判据：最近 1000 条窗口、nearest-rank p95；样本少于 20 条时明确报未知而不是 0；负时长丢弃（时钟回拨会拉低分位数），零时长保留。本机验证：受控时钟驱动生产 Handler 成功入队 20 条独立通知，其中 19 条读取耗时 1 秒、1 条耗时 2 秒，p95 精确为 1 秒。隔离恢复旧计时后测试失败，因其排除了 HTTP 请求体读取。被拒通知不产生样本。该用例固定测量边界，正常负载的实际性能需独立取证。范围：本进程受理与入队，不含外发投递；Windows 与 Linux 的实际分位数只由原生回执给出。 原生回执（2026-12-05，run 47568272916 / 0998ed75）：macOS 门禁证据包里该检查项 status=passed、returncode=0、耗时 1.671s，ci 与 package 两个 profile 均 outcome=passed、failed_or_blocked=[]；同轮 Windows 与 Linux 核心库 job 均 success，Windows 日志 --- FAIL 与 --- SKIP 均为 0、包级 ok 60 行。此前一轮 47566464474 该用例在 Windows 原生上失败，原话 p95 = 0s over 20 real handler calls：粗时钟把 20 次调用压进同一刻度，真实读数就是 0，而断言当时拒绝零值。已改为只拒负值（负值只可能来自时钟回拨），样本数非零仍照原样断言，随后 Windows 转绿。范围未变：量的是本进程受理与入队，不含外发投递；Windows 与 Linux 的具体分位数仍只由各自原生回执给出。
- 变异 5/5 被拒（2026-12-13 补）：最小样本数 20 改成 1、nearest-rank 改成取最大值（ordered[samples-1]）、放过负样本、去掉 1000 条窗口上限、把窗口改成保留最旧而非最新，各被具体断言拒绝。窗口那两条是本轮发现的真洞：样本切片随应用生命周期增长，去掉上限后没有读数会暴露它（Report 只看最新的若干条），而其余用例观测数都远低于 1000。已补 TestNotifyIntakeLatencyWindowStaysBounded，同时钉住「超限丢最旧」而不是「停止记录」。

## 摘要

NOT-01 入站延迟：结构化 hook 进本机 HTTP 到通知入队，由 invoke 入口记录起点（含请求体读取与写入锁），TaskEvents.Push 成功后记样本；最近 1000 条 nearest-rank p95，样本少于 20 报未知而不是 0，负时长丢弃、零时长保留。受控时钟 20 条（19×1s+1×2s）p95=1s；被拒不记。只量本进程受理与入队，不含外发；Windows/Linux 原生分位只见各自回执。
