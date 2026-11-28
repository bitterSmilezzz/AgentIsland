# 远端地址的解析与脱敏

对应 TASK-07 的「其他 Git 服务 / 自托管仓库」。前几片只认「允许清单里的远端名」，
但真实工作区里**地址本身**就带信息、也带风险。

## 三条判据

| 判据 | 写错的后果 |
| --- | --- |
| 解析结果不含用户信息 | 地址进了日志/报错/提交说明，凭据跟着流出去 |
| 公共托管与自托管分开判 | 同一个 host 在两类里责任不同；不默认成公共托管 |
| 认不出的形态就拒 | 打错的远端名被猜成本地路径，后面按路径去操作 |

## 凭据判据按 scheme 分（这一处被用例纠正过）

最初我把「authority 里有 `@` 且 userinfo 非空」一律当凭据——**标准 ssh 地址直接全不可用**：
`ssh://git@host/team/repo.git` 里的 `git` 是登录名，SSH 的凭据在密钥里，不在 URL 里。

改成按 scheme 分：

- `ssh://` / `git://`：userinfo 是登录名，**只有带冒号（明确写了口令）才算凭据**；
- `http(s)://`：任何 userinfo 都按凭据拒——宁严不宽，https 下没有冒号的 userinfo 几乎只会是令牌。

scp 风格 `git@host:path` 没有 scheme，同样按登录名处理。

## 认得的形态

`https://` `http://` `ssh://` `git://`（含端口）、scp 风格 `user@host:path`、`file://`、
绝对/相对本地路径。裸字符串（如打错的远端名）**不**当路径处理。

## 变异

| 变异 | 结果 |
| --- | --- |
| https 下 userinfo 不算凭据 | 带凭据用例失败 |
| 已知托管都当自托管 | 形态识别用例失败 |
| 认不出时猜成本地路径 | 「被猜出来了」 |
| 脱敏不剥用户信息 | 「脱敏地址里还有 @」 |

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml worktree_origin` → **7 passed / 0 failed**（含真起 git 读远端）；
全量 1724 passed / 0 failed / 17 ignored。
