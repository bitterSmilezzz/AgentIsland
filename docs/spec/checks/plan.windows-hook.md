# plan.windows-hook 的判据与取舍

Claude Code 官方 hooks 文档写明：Windows 上没有 Git Bash 时 shell form 由 PowerShell 执行，而 PowerShell 会把只由引号包裹的 command 打印出来而不执行。原实现生成的正是这一形态，故在无 Git Bash 的环境里跑不起来。

## 形态分流

改为按后缀分流：

- `.exe` / `.com` 走 exec form（command 只放程序、参数放 args，另加 `onFailure=block` 防止失败时放行工具调用）；
- `.ps1` / `.cmd` / `.bat` 走 `shell=powershell` 且在引号路径前加 `&`。

复用旧记录：`entryMatches` 同时接受新条目与旧「单引号命令 + 参数」字符串，升级不会让已安装的 hook 变成无法识别的孤儿。

## 本机模拟验证

以隔离副本把 Windows 分支改到当前平台后实测：三条用例全部执行并通过；把 `.exe` 也强行走 shell form、或删掉 `onFailure`，两处变异各自被对应断言拒绝（报 `command must be the executable alone`）。

## 第一次原生回执抓到的回归

原生回执 47638398731（d9d8586a）抓到该改动的回归：Windows 的「运行 Windows 核心库测试」步骤失败在 `TestConfigStoreEnableDisableWithBackup`（`config_store_test.go:52` 报 `Installed:false`）。

根因：exec form 把 `--claude-plan-hook` 放进了 args，而 `HookInstalled` 判 reserved 只读 command，计数恒为 0 —— 启用后下一次读回报未安装，禁用则被判 ownership 冲突。

修法：新增 `carriesReceiverFlag` 同时读 command 与 args 两半，reserved 计数与 `entryMatches` 共用同一个 `receiverFlag` 常量；POSIX 的 shell form 把 flag 放在 command 里，同一谓词仍然成立。

隔离副本把 Windows 分支改到当前平台后先复现了同一条失败消息，修复后 plan 整包 ok；新增用例 `TestWindowsInstalledHookStaysRecognisableToTheStore` 断言「自己刚写的条目必须能读回为已安装、禁用必须能移除自己的条目」，回退 reserved 判据后该用例变红（报 `a hook this store just wrote must read back as installed: false`）。

运行正则改为 `^TestWindows`：原先的 `^TestWindowsHook` 选不到这条新用例（Go 的 -run 按名字前缀匹配）——加用例而不同步正则，等于新断言从不执行。

## 原生回执与口径限制

原生回执 47640581907（8a9753ff）：Windows job 结论 success，第 8 步「运行 Windows 核心库测试」与第 13 步「运行 Windows 桌面测试」均 success；整份过程中日志 `--- FAIL` 与 `--- SKIP` 各 0 行，plan 包两次运行（整包与 ACL 判定步骤）都打印 ok。BUG-048 由此关闭。

口径限制必须写明：该步骤跑的是 `go -C go-core test ./...`，非 verbose，因此日志里没有 `=== RUN TestWindowsInstalledHookStaysRecognisableToTheStore` 这类行——plan 包回 ok 且 `--- SKIP` 为 0 能证明包内用例通过、没有跳过，**不能**单独证明某一条用例的名字被执行。本项登记命令曾加 `-v`，但旧 Windows workflow 从未调用该命令，逐条回执仍缺。

## profile 归属

`host_os` 只有 windows，而 ci 与 fast 在 macOS 与本机 runner 上跑；`pipeline.py` 的 `missing_external` 遇到 host not in host_os 直接判 blocked（返回码 3）。

首次把它挂进 ci/fast 后，run 47640581907 与 47640753202 的「统一源码、浏览器及框架门禁」都是 failed=0、blocked=1、failed_or_blocked=["plan.windows-hook"]，整轮 outcome=blocked。故本项单独挂 windows profile，不进 fast/ci；GW-11 的 `requirements[].checks` 仍保留它，但映射不等于在该平台执行。

## Windows job 的专项步骤

Windows job 新增必过的专项步骤。`scripts/automation/windows_hook.py` 读取登记的命令，将 `-v` 换成 `-json`，要求四条指定用例逐一产生 run 和 pass。旧记录用例要求读回已安装，禁用后必须移除旧组。

本机隔离副本验证完整选择通过，改回 `^TestWindowsHook` 后 Go 仍返回 0，但执行器点名遗漏 `TestWindowsInstalledHookStaysRecognisableToTheStore` 并返回 1。

原生回执 47668349204（beb2cefe）：Windows 专项步骤成功，专项日志逐条确认四条用例均 RUN/PASS，零失败、零跳过。
