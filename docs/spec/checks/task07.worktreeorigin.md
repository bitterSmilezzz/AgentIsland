# task07.worktreeorigin：远端地址解析与脱敏（TASK-07）

> 实现：`go-core/worktreeorigin/worktreeorigin.go`；用例：`go-core/worktreeorigin/worktreeorigin_test.go`（7 条，含真实临时 git 仓库）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/worktree_origin.rs

TASK-07 的「其他 Git 服务 / 自托管仓库」一片：前几片只认允许清单里的远端**名**；本项处理远端**地址**。

## 判据（`Parse(raw)` / `Read(repo, remote)`）

- **来源形态**：`https://host/owner/repo[.git]`、`http://`、`ssh://[git@]host[:port]/path`、`git://`、scp 风格 `git@host:path`、`file:///…`、裸本地路径（`/`、`./`、`../` 开头）。**认不出的形态说认不出，不猜**（`""`、`origin`、`-x`、`not a url at all`）。
- **嵌入凭据的地址直接拒**：`remote_embedded_credentials`（HTTP(S) 的 userinfo 一律算凭据；`ssh://`/`git://` 中无冒号的 userinfo 是登录名，不算；带冒号才算）。
- **解析结果无 username/password 字段**；`Redacted` 永不含 userinfo（`stripCredentials`），可安全进日志。
- **Hosting 分类**：`github.com` 及 `*.github.com` → github；`gitlab.com` 及子域 → gitlab；其他主机 → self_hosted；本地路径 → local（**永不算 self_hosted**）。`host` 去掉端口。
- **`Read`**：用 `git config --get remote.<name>.url` 而非 `remote get-url`（后者会应用 insteadOf 重写）；remote 名空或 `-` 开头 → `remote_unrecognized`；读不到 → `remote_git_failed`。

## 变异（隔离副本 12/12 被拒）

凭据检查删、ssh 登录名算凭据、ssh 不带冒号不算凭据、脱敏 no-op、github 子域不算、`.git` 后缀不剪、scp 分支禁用、裸本地路径分支禁用、认不出猜成 local、host 不去端口、file 分支禁用、不安全 remote 名不拒。

## 边界（诚实清单）

**没有做**：真正推送 / 「其他 Git 服务」接入（仍需外部服务与凭据）、把远端解析接进产品 UI。本项只移植归档里读本地 git config 的纯判据。
