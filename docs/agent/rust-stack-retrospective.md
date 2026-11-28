# Rust/Tauri 技术栈弊端复盘（迁移 Go 前的证据清单）

编写时点：2026-11-19。对象：AgentIsland 当前主线（Tauri 2 + Rust + 静态 Web UI）。
用途：用户决定迁移到 Go；本文先把「为什么要转」用**本仓可复现的数字**钉死，避免迁移后被记忆美化或遗忘。
每条都给出取证方式，数字可复核；无法证实的写「未测」。

---

## 一、一页数据

| 指标 | 实测值 | 取证 |
| --- | --- | --- |
| 发布产物 `dist/AgentIsland.app` | **29 MB** | `du -sh dist/AgentIsland.app` |
| Rust 编译目录 `app/src-tauri/target` | **24 GB** | `du -sh app/src-tauri/target`（约为产物的 830 倍） |
| Rust 源码 | 182 个 `.rs` / 118,269 行 | `find app/src-tauri/src -name '*.rs'` |
| 前端源码 | 38 个 `.js` / 7,492 行 | `find app/ui -name '*.js'` |
| Cargo 直接依赖 | 48 条 | `Cargo.toml` |
| 测试规模 | 1,840 通过 / 17 忽略 / 0 失败 | `cargo test --locked`（全量 48.70 s） |
| 增量 `cargo check --all-targets`（touch main.rs） | **15.16 s** | `/usr/bin/time -p cargo check ...` |
| 单个定向测试（热缓存） | **7.14 s** | `/usr/bin/time -p cargo test schedule_daemon` |
| ci 门禁（179 项检查） | 约 **10 分钟** | round 65 流水线起止时间 |
| 未提交改动 | **178 个路径**（89 修改 + 89 新增） | `git status --porcelain` |
| 最后一个 tag | `v0.0.437`（2026-11-18） | `git tag --sort=-v:refname \| head -1` |
| 待发版本 | `v0.0.438`，已被卡 **二十余轮** | 每轮 `release.sh` 均在原生预检退出 2 |
| 已知未修 bug | **20 条** | `registry.json → open_bugs` |

一句话：**29 MB 的软件，需要 24 GB 编译缓存、15 秒起步的增量检查、10 分钟的门禁，以及一台和宿主 build 号严格相等的 macOS 虚拟机才能发布。**

---

## 二、六类弊端（按代价排序）

### 1. 发布链路把「能不能发版」绑在了一台 VM 的 build 号上

- 现象：`release.sh` 原生预检要求宿主与来宾 macOS build 完全一致；宿主升到 27.2.1（26B131）后来宾仍是 27.0.1（26A434），**从此外发版全停**。
- 代价：`v0.0.438` 的改动已经积累 178 个未提交路径、二十余轮无法交付；期间只能靠 `.scratch/round64-source.tar.gz` 这类本地快照兜底。
- 关联：BUG-020（build 不一致）、BUG-007（来宾状态不复位）、BUG-013/BUG-014（连跑多轮后超时/无结果）、BUG-018（门禁删共享证据）。
- 归因：一半是**发布策略**（可以改），一半是 **Tauri 桌面验收必须跑真 GUI**（换语言也还在，只是 Go 的单二进制会少掉「构建产物与架构矩阵」这一层）。

### 2. 编译与测试的固定成本高，AI 迭代被拖慢

- 增量 `cargo check --all-targets` **15.16 s**；单个定向测试 **7.14 s**（其中大部分是编译）。
- 全量测试 **48.70 s**（1,840 用例）；ci 门禁约 **10 分钟**。
- 每轮改造的真实节奏是「改 20 行 → 等 15 秒编译 → 跑 7 秒测试」，而一个 AI 轮次往往要重复十几次。
- `target/` 常年在 20 GB 以上（历史上测到 41 GB 并清理过），直接挤压磁盘与备份时间。

### 3. 双语言 + WebView：同一件事写两遍

- 后端 118k 行 Rust + 前端 7.5k 行 JS，类型/契约靠手写 JSON 与字符串对齐（例如排期规格用 Rust `Debug` 输出给前端解析）。
- 该对齐已经出过事故：前端只认 `Debug` 字符串形态，换格式就会静默显示「未知排期」。
- Tauri 的窗口/托盘/通知 API 与 WebView 生命周期又给每类功能加一层「原生侧 + 前端侧」的双份实现与双份测试。

### 4. 平台矩阵成本：Windows 一直是二等公民

- Windows 需要 SDK/CRT 才能做整 crate 类型检查，本机长期 `blocked`（BUG-011）。
- `libc::mktime` 在 Windows 上不存在，时区反解要单独绑 `_mktime64`，并因此出过 BUG-017。
- Windows 专属回归多次偶发红（BUG-004 文件锁/HTTP 取消、BUG-006 临时目录撞名）。
- 结论：**Rust 的跨平台是「编译能过」，不是「行为一致」**；每加一个平台相关功能，测试成本乘二。

### 5. 文本契约极其脆弱，门禁经常「红在格式而不是红在行为」

三次实测（都在最近十轮内）：

1. 对 `main.rs` 跑一次 `rustfmt`，它顺着 `mod` 递归重排了 **89 个文件**，并冲掉了 `headless.rs` 里按原文定位的分派表锚点 → `auto01.headlesslog` 直接红。
2. 同一轮里，邮箱断言被拆成多行后 `nosec` 注释留在了 `);` 行，扫描器按「命中行」判定豁免 → 发布扫描报未备案命中。
3. BUG-003：headless 探针的日志短路靠逐个 ACTIVE 标记登记，新增探针容易漏。

也就是说：**门禁保护的是源码文本形态，不是行为**；而 AI 改代码时最常动的就是文本形态。

### 6. 时间/时区这类基础能力要自己拿 unsafe FFI 兜

- `localclock.rs` 用 `libc::mktime / localtime_r / gmtime_r`（Windows 另绑 `_mktime64`），加上「读回校验」才能正确处理 DST 的空档与重复时刻。
- 这段是本轮为修「每日/每周排期按 UTC 算」而重写的；正确性靠固定时区子进程夹具（纽约/加德满都/阿德莱德/豪勋爵岛）保证。
- 同类问题在 Go 有标准库 `time.LoadLocation` + `time.Date` 的正常语义可用，不需要 unsafe。

---

## 三、20 条未修 bug 的构成（说明维护面被什么吃掉）

| 类别 | 条数 | 例子 |
| --- | --- | --- |
| 发版/门禁脚本本身 | 6 | BUG-002 断点续跑、BUG-005 干净树不能发版、BUG-009 tag 打错提交、BUG-010 DMG 偶发卡住、BUG-018 删共享证据、BUG-020 VM build |
| VM 原生验收 | 3 | BUG-007、BUG-013、BUG-014 |
| Windows 平台 | 4 | BUG-004、BUG-006、BUG-011、BUG-017 |
| 测试/注册表一致性 | 3 | BUG-001、BUG-003、BUG-012 |
| 产品逻辑 | 4 | BUG-008、BUG-015、BUG-016、BUG-019 |

**20 条里 13 条（65%）是工具链与验收基础设施，不是产品功能。** 这是迁移最硬的理由：维护成本的大头花在「让 Rust 这套能跑起来」，而不是「让产品更好用」。

---

## 四、换 Go 也**不会**自动解决的问题（必须一起改）

诚实清单，避免迁移后重复踩坑：

1. **VM build 严格相等** 是 `release.sh` 的策略，不是 Rust 的。Go 版若保留同样的「必须真 GUI 验收」策略，一样会被 build 号卡住。迁移时应同时决定：验收矩阵怎么分级、哪些层允许标记 unverified。
2. **178 个未提交文件的积压** 是流程问题（发版被卡 → 不敢提交）。迁移前必须先把当前工作区落地成一个可回退的基线，否则迁移会带着一个巨大的未知状态开始。
3. **测试纪律**（假测试、变异验证、锚点检查）与语言无关。Go 里同样要写变异用例，否则只是把「测试很强但功能失效」换个语言重演。
4. **ADR 0040 的子系统授权要求**（凭据、预算、审计、数据生命周期）继续成立，换语言不豁免。
5. 本机**缺 Windows SDK/CRT** 的事实不变；但 Go 的 `GOOS=windows go build` 不需要它，这一条会实质缓解。

---

## 五、迁移前必须先定的验收口径（草案，待调研后细化）

| 维度 | 现状（Rust） | Go 版目标 |
| --- | --- | --- |
| 冷构建 | 未测（全量依赖编译分钟级） | ≤ 60 s（单模块） |
| 增量检查 | 15.16 s | ≤ 2 s（`go build ./...`） |
| 全量测试 | 48.70 s / 1,840 用例 | ≤ 30 s，且 `-race` 通过 |
| 编译缓存占用 | 24 GB | ≤ 1 GB |
| 发布产物 | 29 MB .app + 独立 CLI | 单二进制（CLI 与守护进程同一入口） |
| 跨平台检查 | 需 SDK/CRT，长期 blocked | `GOOS/GOARCH` 交叉编译即通过 |
| 时区/DST | unsafe FFI + 读回校验 | 标准库 `time` + 固定时区夹具 |
| 发版阻塞面 | 一条 `die` 即全停 | 分级门禁，明确列出未验项 |

---

## 六、迁移顺序（与用户指示一致）

1. **本文 + ADR 0046**：把弊端与决定固化（本轮完成）。
2. **Go 框架与「AI 快速开发」调研**（下一轮）：桌面外壳、HTTP/CLI、SQLite、文件锁、测试与发布工具链，逐项给取舍与最小验证。
3. **确定方案后开始迁移**：先迁「无 GUI 的核心」——排期判据/运行时/存储/服务 + CLI 探针，用同一批测试口径对拍；再迁 GUI 外壳。
4. **双跑对拍期**：Go 版与 Rust 版对同一批 fixture 输出逐字节比较，直到一致。
5. **归档 Rust 主线**：按 ADR 0016 的先例，把 `main` 的 Rust 实现归档到分支，不长期双栈并行。

---

## 七、取证命令（复核用）

```sh
du -sh dist/AgentIsland.app app/src-tauri/target
find app/src-tauri/src -name '*.rs' | wc -l
find app/src-tauri/src -name '*.rs' -exec cat {} + | wc -l
cargo test --locked --manifest-path app/src-tauri/Cargo.toml      # 1,840 / 48.70 s
touch app/src-tauri/src/main.rs && /usr/bin/time -p cargo check --locked --manifest-path app/src-tauri/Cargo.toml --all-targets
git tag --sort=-v:refname | head -1
git status --porcelain | wc -l
python3 -c "import json;d=json.load(open('scripts/automation/registry.json'));print(len(d['open_bugs']))"
```
