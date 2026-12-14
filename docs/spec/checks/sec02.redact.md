# sec02.redact 的判据与取舍

2026-11-29 新建（SEC-02/S1）：可逆假名化引擎。

## 三类校验位

身份证 GB 11643、统一社会信用代码 GB 32100、银行卡 Luhn —— **不过就不动**，降误伤。数字边界防订单号误伤；SSE 流式安全（缓冲到事件边界、UTF-8 不截半）；AES-GCM 加密映射（错密钥/篡改失败关闭）；姓名上下文门控默认关。

12 条测试含负例与变异面：关掉校验位、放开数字边界、映射被篡改均变红。

S2 接入 serve 出站/入站后补：JSON 协议感知、合成语料召回基线。

## 2026-11-30 修正

还原作用域收紧到当前请求，归档不作授权；`PolicyOff` 维持原文出站语义；`Restore` 不再解析占位符形状，改按 token 表精确匹配（支持自定义 `Format`）。

## 两条"断言对本实现恒真"的诚实记录

**失败路径（2026-12-03 复核）**：`TestEarlierMappingSurvivesAFailedWrite` 用只读父目录制造失败，而只读父目录会让 `os.CreateTemp` 先失败、根本走不到 `Rename`，所以「失败后旧映射不变」这条断言对本实现恒真 —— 把 `Rename` 改成「失败时删除 s.path」的变异**仍然通过**。

原因是结构性的：`redactstore` 发布是暂存→Sync→Close→Rename，`Rename` 是最后一步且原子替换，失败即原文件未动，实现里不存在能毁原件的动作；而「原件留在 s.path」与「s.path 不可被替换」本身互斥，无法构造真正命中该断言的失败。

结论：这条用例保留（它同时验证旧映射仍可恢复），但它对「发布失败毁原件」这一类缺陷**不具判别力**，不得据此声称该保证已被门禁覆盖。

## 映射目录权限（2026-12-07，变异扫描发现）

脱敏映射虽然加密落盘，但**目录权限决定谁能读、复制或替换那个文件**。把 `os.MkdirAll(dir, 0o700)` 改成 `0o755` 后整个 `redactstore` 包仍全绿 —— 现有六条用例覆盖了加密、无明文、错钥、幂等、指纹与写失败保留，没有一条看权限位。

新增 `TestMappingDirectoryIsPrivateToTheUser`：断言目录与封存文件都不得对 group/other 可读（Windows 跳过位判断，因为那边不承载这两组权限位）。

变异命中该断言，报 `the mapping directory must not be readable by group or other: -rwxr-xr-x`。

## 封存体积上限（2026-12-07，同轮变异扫描）

`saveLocked` 里的 `len(sealed) > MaxBytes` 也零覆盖 —— 去掉后整个包仍全绿。

它不属隐私控制（封存本身已不可读），而是**防止失控映射写出一个后续进程读不回来的文件**。

新增 `TestOversizedSealedMappingIsRefused`：条目封存后超过 `MaxBytes` 时必须拒绝，且不得留下半写文件（否则下个进程会把半份当全份读）。变异命中，报 `a sealed mapping over MaxBytes must be refused, not written`。

## 原生回执

47701159813（894919a3）与 47701325895（40971e3c）：两次三平台 job 均 success，`macos-ci-evidence` 的 ci 均 203/203、package 3/3，`failed_or_blocked` 为空，本项在两轮均逐项 passed（第二轮覆盖权限与体积两处新断言）。
