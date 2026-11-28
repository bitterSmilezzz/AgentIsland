# 分支改动摘要

对应 TASK-07 的「PR / 其他 Git 服务」。上一片（[23](23-git-push-to-remote.md)）解决把分支**送出去**，
这一片解决「送出去之后要人看什么」：审阅者读的第一样东西就是改动摘要。

摘要有三个常见毛病，都在这里钉住：

| 毛病 | 后果 | 做法 |
| --- | --- | --- |
| 悄悄截断 | 读的人以为那就是全部 | 超限**拒绝**并说清超了，不产出看起来完整的残摘要 |
| 二进制当文本算 | `numstat` 对二进制给「-」，当 0 行会让人以为「这个文件没改」 | 单独计数并标记 `binary` |
| 顺序不稳 | 同一分支两次生成不同摘要，评审记录无法对比 | 按路径排序 |

另两条：base 必须是 head 的祖先（否则会把别人的改动算进来，报 `BaseNotAncestor`）；
空范围拒绝（`NoChanges`）而不是总结成一份零改动的摘要。

上限判断放在**数完之后**：先数清楚再决定拒绝，比边读边截靠谱。

## 一处诚实标注

「去掉排序」这处变异在端到端用例上**看不出差别**——git 的 `diff --numstat` 输出本身就按路径有序。
所以排序逻辑被单独拎成 `order_files`，用直接喂乱序输入的用例验它。
这个函数存在的理由也写进了注释：不是「git 会乱」，而是**排序规则要由我们决定**——
换 diff 参数、换 git 版本、将来合并多段 diff 时，顺序不能跟着底层工具变。

## 变异

| 变异 | 结果 |
| --- | --- |
| 超限只截断不拒绝 | `exceeding_the_limits...` 失败 |
| 二进制当 0 行 | `a_binary_file_is_counted_as_binary...` 失败 |
| 不验祖先关系 | `a_base_that_is_not_an_ancestor_is_refused` 失败 |
| 去掉排序 | 只有 `order_files_puts_paths_in_a_stable_order` 能抓到 |

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml worktree_summary` → **8 passed / 0 failed**（全真起 git）；
全量 1717 passed / 0 failed / 17 ignored。
