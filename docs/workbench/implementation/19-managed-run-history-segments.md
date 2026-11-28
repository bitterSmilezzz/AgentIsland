# 19 · 受管理运行密文段与聚合索引事务

日期：2026-11-18。领域决定见 [ADR 0045](../../adr/0045-managed-history-segment-index-transaction.md)；逻辑事件与物理段的边界见 [ADR 0042](../../adr/0042-managed-run-event-segments.md)；项目密钥、容量、删除与备份口径见 [ADR 0041](../../adr/0041-managed-history-data-policy.md)。对应执行记录 `.scratch/task03-managed-run-history/issues/02-segment-index-transaction.md`。

本文记录存储层判据、失败矩阵与合成测量数据。它不表示产品已能写入执行历史。

## 当前实现

`app/src-tauri/src/managed_run_history_segments.rs` 提供隔离的段存储；`app/src-tauri/src/main.rs` 只增加一行 `mod managed_run_history_segments;`。模块声明 `#![allow(dead_code)]`，因为当前没有生产调用方：没有 Tauri 命令、没有产品正文写入口、没有界面。

### 段封套

- 魔数 `AIHS` + 格式版本 1 + 12 字节随机 nonce + 密文 + 16 字节 GCM tag；AES-256-GCM，密钥复用 TASK-05 已有的 `managed_history_crypto::DataKey`（内部 `Zeroizing<[u8; 32]>`）。
- AAD 以 u32 长度前缀逐字段绑定：格式版本、项目 ID、运行 ID、段 ID、幂等 ID、首事件序号、末事件序号、授权版本、历史策略版本。长度前缀避免字段拼接歧义。
- 明文帧 `AIHF` 自己再带一层魔数与版本，逐事件写入事件 ID、产物 ID、内容版本、分片序号/分片总数与载荷；解码时严格校验边界与计数字段。
- 段与内容用不同魔数，任一解封函数都打不开对方的密文。

### 存储布局

`<root>/runs/<project>/<run>/{index.json, segments/<segment_id>.seg, journal/<segment_id>.json, quarantine/, lock}`。项目 ID 必须是规范小写 UUID，运行 ID 限 `[A-Za-z0-9_-]{1,128}`；段 ID 是 16 字节随机数的 32 位小写十六进制。锁文件以 `O_NOFOLLOW`、0600 打开并要求常规文件，进程内再加一把 `Mutex`。

### 索引

索引是唯一提交权威，字段包括格式版本、revision、项目/运行、固定的授权与策略版本、`next_event_seq`、段/事件/逻辑字节/密文字节计数，以及每段的 `segment_id`、`idempotency_id`、序号区间、事件数、明文摘要、密文摘要与版本。加载时自检：格式版本、项目/运行匹配、版本非零、段首末序号严格连续、跨度等于事件数、`next_event_seq` 衔接、计数与记录一致；任一项不符即索引损坏。

### 写入事务

1. 进程锁 + 运行目录文件锁；校验事件连续性、载荷上限、幂等 ID。
2. 载入并自检索引；已存在则要求授权版本与策略版本等于索引固定值，否则 `AuthorizationRevoked` / `PolicyChanged`。
3. 编码明文帧、算明文摘要；同幂等 ID 命中时比较摘要与序号区间：一致即重放成功，不一致即冲突。
4. 首序号必须等于索引的 `next_event_seq`，否则 `SequenceConflict`。
5. 用 AAD 身份封段；按项目累计已提交密文字节做容量检查，超限即 `CapacityExceeded`，不驱逐任何既有段。
6. 原子写意图 `journal/<segment_id>.json`。
7. `atomic_create_validated` 发布不可覆盖的段：校验函数重读暂存文件、比对密文摘要、解密并比对明文摘要；目标已存在时逐字节比对，不同即 `SegmentCollision`。
8. 原子替换索引，校验函数重新解析并自检新索引。
9. 删除意图，返回回执（段 ID、序号区间、事件数、密文字节、累计字节、revision、是否重放）。

在索引替换成功之前中断，都不会让未提交段变成可读正文；在索引替换成功之后中断，只留下可结算的残留意图。

### 读取与版本

读取只遍历索引引用的段：先比对密文摘要，再用索引记录派生的 AAD 身份解密，再比对明文摘要，最后解码帧并核对事件数与首末序号。缺文件即 `MissingSegment`，摘要或认证不符即失败关闭。索引版本与调用方期望不符直接拒绝。`rotate_versions` 只允许单调前进且至少一项严格递增，轮换后旧版本读者失败关闭但物理段保留。

### 恢复

恢复以索引为权威且可重复执行，输出 `RecoveryReport`：残留意图、前滚条目、隔离条目、问题清单、已提交段数与 revision。判定表：

| 现场 | 动作 | 结果 |
| --- | --- | --- |
| 意图 + 索引已引用 | 删意图 | `stale_intents_removed`，不重复计数 |
| 意图 + 段存在且摘要/认证/序号衔接 | 前滚补入索引 | `rolled_forward` |
| 意图 + 段认证失败或序号不衔接 | 移入 `quarantine/` 并清意图 | `quarantined`（reason `authentication_failed` / `sequence_conflict`） |
| 意图 + 段不存在 | 删意图 | `stale_intents_removed` |
| 无意图 + 未被索引引用的孤儿段 | 移入 `quarantine/` | `quarantined`（reason `unreferenced_orphan`） |
| 索引引用但段缺失/非普通文件 | 记入问题清单 | 保留索引与既有字节，读取仍失败关闭 |

隔离目录里从不静默删除任何段字节：无法结算的一律隔离并报告。

### 删除预览与备份清单

`plan_delete` 与 `execute_delete` 共用 `scan_delete`：解密每段后按目标（产物或具体事件）判定覆盖，整段被完全覆盖才可删，部分覆盖的段列入 `retained_segments`（物理段不可变，只能整段重写）。`plan_delete` 的 `executed` 恒为 `false`，不动任何字节。

`execute_delete` 的提交顺序是**先写墓碑、后删文件**：

1. 把待删段从 `segments` 移到 `deleted_segments`（只留逻辑身份与摘要），扣减存活计数、累加 `deleted_event_count` / `deleted_cipher_bytes`，revision +1；
2. 原子发布索引——**这就是提交点**；
3. 逐个 `remove_file`。文件已不存在视为成功；删除失败返回 `DeleteIncomplete`，绝不报成功。

顺序不能反。反过来会出现「文件没了、索引还引用」：读取必然 `MissingSegment`，且索引自检无法解释序号缺口。提交点之后中断则只剩「墓碑已落地、文件还在」，`recover` 会把这类残留识别为**删除清理未完成**并补删（`delete_cleanup_completed`），既不隔离也不误判为孤儿。

索引自检也据此加强：存活段与墓碑一起必须连续覆盖 `1..next_event_seq`。因此手工抹掉墓碑会让索引立刻 `IndexCorrupt`，而不是把删除伪装成丢失。没有整段可删时 `execute_delete` 不写索引（部分覆盖只能保留，报成功等于骗调用方）。`backup_manifest` 只列索引已提交段，给出逻辑身份、序号区间、授权/策略版本、摘要与索引摘要；未提交段不入清单。

### 整包导出与导入

`export_package` 取清单 + 全部已提交密文段 + 索引原文，导出前逐段核对摘要，不符即拒绝（绝不把已损坏的段封进备份）。导出只读：不移动、不改写任何段。墓碑不占段字节，随索引原文一起走，因此导入后的索引仍能自检通过。

`import_package` 分两阶段，这是 ADR 0041 第 7 条「导入先完整校验整包，之后才原子发布；损坏、错误口令、未知格式或项目 ID 冲突导致零写入」的直接实现：

1. 只校验、不碰盘：索引摘要 → 索引自检 → revision 一致 → 段数与清单一致 → 逐段长度与摘要。任一不符立即返回，磁盘一字未动。
2. 写入、失败即整体回滚：目标运行目录已存在就拒绝（导入不是合并）；否则建目录、逐段 `atomic_create_validated`、最后原子发布索引；任一步失败则 `remove_dir_all` 掉本次新建的整个运行目录。

索引最后写是因为它是提交权威：段必须全部就位之后才允许索引出现。

### 并发序号分配协议

ADR 0042 把「同一运行并发追加的序号分配」列为实施前置项。此前 `AppendRequest` 要求调用方自带 `event_seq`，两个并发调用会算出同一个序号，后到的那个直接被 `SequenceConflict` 拒绝——那不是并发协议，只是失败。

`allocate_and_append` 是新的对外协议：调用方只交内容与幂等身份，**序号由存储层在锁内分配**。分配依据是索引的 `next_event_seq`，因此两个并发调用拿到**不同的连续区间**，而不是第二个撞上冲突。

三条语义：

- **调用方填的 `event_seq` 被忽略并覆盖**。序号是存储层的事实，不是调用方的声明。
- **幂等先判**。同幂等标识 + 同内容 = 重放成功（`idempotent_replay = true`），且**不消耗新序号**、不推进 `next_event_seq`；同标识 + 不同内容 = 冲突失败关闭。重放不应因为序号已被别的调用占用而失败。
- **不覆盖已发布序号**。新分配只能接在已发布内容之后，哪怕调用方自称第 1 号。

为此 `append_inner` 拆成「取锁」与「持锁干活」两半（`append_locked`）：`std::sync::Mutex` 不可重入，分配序号与写入必须是同一把锁里的同一步。

进程级闸门改为**按存储根共享**（`process_gate`）而非按实例：同一根目录下多个 `SegmentStore` 实例必须互斥，否则各读各的 `next_event_seq`，会分配出重叠序号。

### 索引写放大的实测（本轮补）

ADR 0045 写着「索引整体原子替换，写放大与索引大小成正比」，但此前没有数字，
「是否需要分片或增量索引」只能挂着。本轮把 `unmeasured` 里的这一项测了。

新增 `index_write_scaling`：固定 64 KiB 段、每段 16 条事件，只改变段数，统计**累计索引写入量**
（每次追加都重写整份索引）与已存密文之比。

| 段数 | 累计索引写入 | 已存密文 | 放大比 |
| --- | --- | --- | --- |
| 16 | 60,979 B | 1,063,584 B | 0.057 |
| 32 | 226,387 B | 2,127,168 B | 0.106 |
| 64 | 870,555 B | 4,254,336 B | 0.205 |
| 128 | 3,417,323 B | 8,508,672 B | 0.402 |

段数翻倍，放大比也翻倍：因为累计写入量对段数是二次的（第 n 次追加写 n 条记录），
而分母是线性的。按 128 段的斜率外推，放大比达到 1.0 约在 **320 段**——64 KiB 段下约
20 MiB 明文轨迹，1 MiB 段下约 320 MiB。

**结论：现在不做分片或增量索引。** 提交点依赖「索引整体原子替换」，拆开要另写两阶段提交；
而代价在现实规模下仍是小头。触发条件已写进 ADR：单运行段数接近 320 时重新评估，
届时优先增大段尺寸（把分母做大），而不是改索引结构。

记账本身也验过：把 `saturating_add` 换成 `max`，放大比立刻被压在 0.006 上下——
说明数字来自真实累计，不是构造出来的。
### TASK-03 授权接线

此前存储层接收的是裸 authorization_version / history_policy_version——调用方想填什么就填什么，版本号本身不证明任何授权。ADR 0041 与 ADR 0043 之间的那条缝就在这里。

现在有两个入口：

- append / allocate_and_append：内部与测试用，直接给版本号。
- append_under_grant：唯一对外的写入口，项目、运行与两个版本**全部来自凭据**。

凭据是 HistoryWriteGrant：字段全私有、没有公开构造器，只能由 RunAuthorization::grant_history_write 在跑完 RunAction::StoreHistory 判定之后产生。也就是说，要写历史必须先有一条被授权的运行快照、一个当前有效的 runner 代次与 claim 版本、以及打开着的历史采集开关。

凭据冻结的版本仍要与索引里的当前版本核对：同一运行的所有段钉在同一组版本上，中途换版本继续写会被拒。这是**两层各管一段**——凭据管「此刻被授权了吗」，索引管「这段历史属于哪个版本」。

一个诚实的边界，以及本轮的补法：索引只记「这段历史是用哪版写的」，它不会因为用户后来关掉采集而变化。凭据自己也不变。两者都停在签发时刻，于是「签发之后策略前进了」只有**当前策略**知道——旧凭据能一直写下去。

所以 append_under_grant 现在要求调用方把**当前**策略一并交进来，写入前跑一次 HistoryWriteGrant::ensure_current：采集还开着吗？两个版本还是签发时的吗？任一条不成立就作废（失败关闭）。

这条用例刻意把缝隙演示出来：关掉采集后，索引里的版本仍与旧凭据一致（断言钉住这一点），但换上新策略就被拒了。去掉 ensure_current 该用例立刻红。


### 跨进程并发

上面那条「8 个并发调用拿到互不重叠区间」是**线程级**用例：线程共享同一个 SegmentStore，进程闸门也是进程内的。真正的对手是另一个进程——它有自己的闸门与内存，只靠运行目录里的 lock 文件与索引协调。

跨进程这条要靠**确定性**用例证明，不能靠「并发跑一遍看序号是否重叠」：

- 概率性写法测不出问题。实测把 acquire_lock 里的 try_lock 整个去掉，8 进程并发那条仍然全绿——单个追加只要亚毫秒，四个进程根本撞不进同一窗口。
- 改成可判定的等待：父进程先用与生产同一套方式占住 lock，子进程报「我马上要抢锁」后必须**完成不了**；父进程放锁后它必须能完成。
- 子进程的就位信号不能省。少了它，父进程分不清「被锁挡住」与「还没启动完」，用例会假绿。

这条用例已被证明有判别力：把父进程的 guard.try_lock() 去掉，它立刻失败并报出「父进程还占着锁，子进程就已经写完了」。
**这不是唯一防线**：运行目录里的 `lock` 文件用 `try_lock` 已提供跨实例互斥，足以让并发追加串行化。共享闸门是第二层，把同根目录下的所有操作（含读取与备份）收进同一把锁，避免「一个实例在写、另一个实例在读中间态」这类只在同进程内才可能发生的窗口。

### 大事件正文分片

ADR 0042 把「大事件的正文分片规则」列为实施前置项。此前 `shard_index` / `shard_count` 只是被写进密文却从不被校验——等于没有约束。

`plan_shards` 给出确定性的切分：按固定片大小（1 MiB）顺序切，最后一片可能更短；不引入内容感知切分（例如按行或 JSON 边界），因为那会让「同一份正文切出同样的片」依赖正文结构，重放时更容易对不上。片数上限 64，超限在**分配之前**就拒绝（`ShardLimitExceeded`），避免「片数 × 片大小」变成能撑爆内存的乘积。

`append_sharded` 是写入口：调用方只交一条逻辑事件，切分在 `append_inner` **锁内**完成，因此片的起始序号必然等于索引的下一序号，不会与并发追加错位。片是独立逻辑事件，各占一个序号位；全部片共享同一个 `event_id` 与 `artifact_id`，靠 `shard_index` / `shard_count` 归位。

`validate_shards` 是读回路径唯一的防线：

- 同一 `event_id` 的片必须**相邻**（不能被别的事件插在中间）；
- `shard_index` 必须恰好覆盖 `0..count`，不能重复也不能跳号；
- 同一分组的 `artifact_id` 与 `content_version` 必须一致；
- 片数不足（尾部缺片）同样拒绝。

缺片是最危险的状态——正文少了一半却看不出来。因此任何一条不满足都按 `EnvelopeCorrupt` 失败关闭：宁可整段不可读，也不能返回「看起来完整、其实缺了一块」的正文。

### 整包文件格式与口令层

`encode_package` / `decode_package` 负责落盘字节结构：`AIHP` + 版本 u32 + 清单长度 u32 + 清单 JSON + 段区。段区按清单顺序紧密排列，每段长度取自清单的 `cipher_bytes`，因此不需要偏移表；解码时若段区之后还有多余字节，按「截断」拒绝。

`seal_package` / `open_package` 把口令层接上：密钥派生与 AEAD 复用 `backup_crypt`（PBKDF2-HMAC-SHA256 + AES-256-GCM，盐与 nonce 随机、只存文件头，口令不落盘）。**错误分类刻意分开**，因为 ADR 0041 要求「未知格式」与「错误口令」给用户不同结论：

| 现场 | 错误 | 为什么不能合并 |
| --- | --- | --- |
| 外层容器都不是 / 未来版本 | `UnknownPackageFormat` | 让用户去重装或换文件，而不是反复试口令 |
| 口令错或文件被改 | `WrongPassphrase` | 提示重输口令；合并会让用户以为备份坏了 |
| 口令对但内层魔数不对 | `UnknownPackageFormat` | 这不是我们的备份，别猜结构 |
| 结构被截断 / 段区后有多余字节 | `PackageTruncated` | 文件传输不完整，与口令无关 |
| 段字节与清单摘要不符 | `DigestMismatch` | 内容被改，不是格式问题 |

`open_package` 的顺序是先解 AEAD 再解整包：口令错时 AEAD 先失败，因此不会把「口令错」误报成「格式不对」。

## 失败矩阵（定向用例覆盖）

| 场景 | 期望 | 用例 |
| --- | --- | --- |
| 正常追加 | 段落盘 + 索引计数 + 回执 | `appending_events_publishes_an_immutable_segment_and_updates_the_aggregate_index` |
| 同幂等 ID 同内容 | 不新增段、不重复计数、revision 不变 | `replaying_the_same_idempotency_key_does_not_add_a_segment_or_double_count` |
| 同幂等 ID 不同内容 | `IdempotencyConflict` | `the_same_idempotency_key_with_different_content_is_refused` |
| 序号缺口/回退 | `SequenceConflict`，不写任何文件 | `a_gap_or_reordering_in_the_event_sequence_is_refused` |
| 授权/策略版本不符 | 写与读都失败关闭 | `an_authorization_or_policy_version_mismatch_refuses_to_write_and_to_read` |
| 版本轮换 | 单调前进；旧读者拒绝；旧段保留 | `rotation_advances_versions_monotonically_and_old_readers_fail_closed` |
| 段篡改 | `DigestMismatch` 或 `EnvelopeCorrupt`，原字节保留 | `a_tampered_segment_fails_closed_and_keeps_its_bytes` |
| 索引损坏 | `IndexCorrupt`，原字节保留、不回退重建 | `a_corrupt_index_fails_closed_and_keeps_its_bytes` |
| 索引引用但段缺失 | `MissingSegment`；恢复记入问题 | `a_missing_segment_file_fails_closed_and_is_reported_by_recovery` |
| 未提交段 | 读取不返回正文；恢复前滚 | `an_uncommitted_segment_is_never_returned_as_content_then_rolls_forward` |
| 残留意图 | 删意图、不发布 | `recovery_removes_a_stale_intent_without_publishing_anything` |
| 已提交但意图残留 | 结算不重复计数 | `recovery_settles_a_committed_write_without_double_counting` |
| 恢复重入 | 第二次报告稳定 | `recovery_is_idempotent_and_reports_a_stable_state` |
| 多个待结算意图 | 按起始序号排序后依次前滚，结算完可继续追加 | `recovery_rolls_forward_contiguous_intents_in_sequence_order` |
| 孤儿段 | 隔离并报告 | `an_unreferenced_orphan_segment_is_quarantined_and_reported` |
| 容量耗尽 | `CapacityExceeded`，不驱逐 | `capacity_rejects_new_writes_without_evicting_published_segments` |
| 删除预览 | 只预览、不删除 | `delete_plan_previews_whole_segment_coverage_without_deleting` |
| 删除执行 | 只删整段覆盖的段，密文文件真的消失，墓碑落地 | `executing_delete_removes_only_fully_covered_segments_and_leaves_tombstones` |
| 部分覆盖 | 整段保留、不写索引、不报删除 | `partially_covered_segments_are_retained_and_nothing_is_reported_deleted` |
| 删除提交后中断 | 恢复补删文件，不隔离、不误判孤儿 | `recovery_finishes_a_committed_delete_whose_file_removal_was_interrupted` |
| 删除提交前中断 | 索引一字未动、密文还在、读取完整 | `an_interrupted_delete_never_leaves_the_index_pointing_at_deleted_ciphertext` |
| 删除后继续追加 | 序号不复用、索引仍连续 | `appending_after_a_delete_keeps_the_sequence_and_index_consistent` |
| 抹掉墓碑 | 索引损坏（缺口无法解释） | `a_dangling_index_without_a_tombstone_is_still_reported_as_corrupt` |
| 预览与执行一致 | 可删/保留集合逐项相同 | `delete_plan_and_execute_agree_on_what_is_removable` |
| 全删 | 空但合法的运行，容量归零 | `deleting_everything_leaves_an_empty_but_valid_run` |
| 密文被放回 | 已删段不被当成正文 | `a_deleted_segment_cannot_be_read_even_if_its_bytes_are_restored` |
| 备份清单 | 只含已提交段 | `backup_manifest_lists_only_committed_segments` |
| 整包往返 | 导入到另一存储后逐事件相同 | `a_backup_package_round_trips_into_a_fresh_store` |
| 导入不覆盖 | 目标已有该运行 ⇒ `TargetExists` | `importing_never_overwrites_an_existing_run` |
| 密文被改 | 写盘前 `DigestMismatch` | `a_tampered_package_is_rejected_before_anything_is_written` |
| 缺段 | `BackupIncomplete` | `a_package_missing_a_segment_is_rejected_as_incomplete` |
| 索引原文被改 | `DigestMismatch` | `a_package_whose_index_bytes_were_edited_is_rejected` |
| 索引自检失败 | 摘要对得上也拒（`IndexCorrupt`） | `a_package_whose_index_fails_self_check_is_rejected` |
| 带墓碑导出 | 墓碑不入段列表，导入后仍自检通过 | `export_carries_deleted_tombstones_so_the_imported_index_still_self_checks` |
| 导出时缺段文件 | `MissingSegment`，不产出残包 | `export_refuses_when_a_referenced_segment_file_is_missing` |
| 写入中途失败 | 整个运行目录被回滚，重试可成功 | `a_write_failure_mid_import_rolls_everything_back` |
| 整包编解码往返 | 解出的包与原包相同且能真的导入 | `package_bytes_round_trip_through_encode_and_decode` |
| 超大事件分片 | 切成有序多片，逐字节拼回原文 | `an_oversized_event_is_split_into_ordered_shards_that_reassemble_exactly` |
| 分配忽略调用方序号 | 调用方填 999/1000，落盘仍是 1/2 | `allocated_sequences_are_contiguous_and_ignore_the_callers_event_seq` |
| 跨进程互斥 | 父进程持锁期间子进程必须完成不了，放锁后必须完成 | `a_second_process_cannot_enter_the_run_while_the_lock_is_held` |
| 凭据按版本写入 | 项目/运行/两版本全部来自凭据，中途换版本被拒 | `writing_under_a_grant_uses_the_grant_versions_and_keeps_them_consistent` |
| 关掉采集后停写 | 索引仍与旧凭据一致，但当前策略拒绝 | `turning_history_capture_off_stops_writes_even_though_the_index_still_matches` |
| 采集关闭不发凭据 | 执行权已授也不发 | `a_history_write_grant_is_issued_only_when_capture_is_on_and_the_runner_matches` |
| 旧 runner/claim/目标 | 分别拒绝 | `a_history_write_grant_refuses_a_stale_runner_or_claim_or_target` |
| 撤销后不发凭据 | 撤销 runner 立即失效 | `revoking_the_runner_withdraws_future_history_write_grants` |
| 跨进程并发追加 | 4 个独立进程拿到互不重叠的序号 | `concurrent_appends_from_separate_processes_get_disjoint_ranges` |
| 并发分配 | 8 个并发调用拿到互不重叠的连续区间 | `concurrent_appends_get_disjoint_sequence_ranges` |
| 重放不占序号 | 重放不推进 `next_event_seq` | `a_replayed_allocation_does_not_consume_new_sequence_numbers` |
| 不覆盖已发布序号 | 调用方自称第 1 号也无效 | `allocations_never_overlap_the_sequence_numbers_already_published` |
| 小事件不分片 | 仍占一个序号位 | `a_small_event_is_not_sharded_and_keeps_one_sequence_number` |
| 中间缺片 | 解码失败关闭 | `decoding_a_frame_with_a_missing_shard_fails_closed` |
| 尾部缺片 | 解码失败关闭（走「片数不足」分支） | `a_frame_whose_tail_shard_is_missing_fails_closed` |
| 片序号重复 | 解码失败关闭 | `a_frame_with_a_duplicated_shard_index_fails_closed` |
| 片被打断 | 校验拒绝 | `shards_of_one_event_must_be_adjacent_and_must_agree_on_artifact_and_version` |
| 切分确定 | 同样正文切出同样的计划 | `the_shard_plan_is_deterministic_for_the_same_payload` |
| 太大到不能切 | 分配前拒绝 | `a_payload_too_large_to_shard_is_refused_rather_than_allocating` |
| 外来/未来格式 | `UnknownPackageFormat`（与截断分开） | `a_foreign_or_future_format_is_reported_as_unknown_not_as_a_wrong_passphrase` |
| 段字节被改 | `DigestMismatch`（不是格式错） | `a_package_with_edited_bytes_is_a_digest_mismatch_not_a_format_error` |
| 段区后有多余字节 | `PackageTruncated` | `trailing_bytes_after_the_segment_area_are_rejected` |
| 重复编码同一包 | 逐字节相同 | `package_bytes_stay_stable_for_the_same_package` |
| 口令封包往返 | 解出相同包；错口令报 `WrongPassphrase` | `a_sealed_package_round_trips_and_the_wrong_passphrase_is_named_as_such` |
| 口令对但不是我们的包 | `UnknownPackageFormat` | `a_sealed_package_that_is_not_ours_is_reported_as_unknown_format` |
| 封装文件被改 | 解封阶段就失败，不进入导入 | `a_tampered_sealed_package_fails_before_any_import` |
| 真实落盘往返 | 写文件→读回→解封→导入，正文一致 | `a_sealed_package_imports_into_a_fresh_store_after_being_written_to_disk` |
| 身份互换 | AAD 认证失败 | `segment_identity_fields_are_not_interchangeable` |
| 坏身份/坏帧 | 写入前拒绝 | `invalid_identities_and_frames_are_refused_before_anything_is_written` |
| 并发写者 | 文件锁串行 | `the_store_serializes_writers_through_the_run_lock` |
| Unix 权限 | 0600 且仅常规文件 | `every_published_file_is_private_to_the_user` |

定向回归：`cargo test --locked --manifest-path app/src-tauri/Cargo.toml managed_run_history_segments` → **67 passed / 0 failed**。

## 合成测量

opt-in 测试（`-- --ignored --nocapture`）在隔离临时目录里用合成轨迹跑 8 MiB 明文，三个候选段尺寸各 2048 个事件、每条载荷 4 KiB。debug 构建，具体毫秒数只用于相对比较：

| 段明文尺寸 | 段文件数 | 分配字节 | 索引字节 | 追加中位 ms | 追加总 ms | 读取重组 ms | 备份清单 ms | 峰值 RSS 增量 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 64 KiB（16 事件/段） | 128 | 8,966,144 | 52,915 | 34.9 | ≈4,546 | ≈1,301 | 4.7 | ≈14.1 MB |
| 256 KiB（64 事件/段） | 32 | 8,536,064 | 13,501 | 87.8 | ≈2,819 | ≈1,281 | 1.4 | ≈16.4 MB |
| 1 MiB（256 事件/段） | 8 | 8,523,776 | 3,615 | 413.9 | ≈3,104 | ≈1,958 | 0.8 | ≈19.2 MB |

读法：

- 段越小，文件数与索引条目越多；64 KiB 的分配开销比 1 MiB 高约 45.7 万字节（主要是 120 个额外文件的块对齐）与约 49 KiB 额外索引。
- 段越大，单次追加越贵（每段要封更多事件并整份重写索引），但总追加时间并没有按文件数线性下降——三者都在 2.6–4.5 秒量级，差异主要来自索引重写次数与 GCM 吞吐。
- 读取重组耗时主要由解密与解码的字节量决定，三种尺寸差别不大（1.3–2.0 秒）；1 MiB 略高是因为单段必须整段解密后才能取出事件。
- 峰值 RSS 增量随段尺寸上升（14.1 → 19.2 MB），因为单次封/解要同时持有明文帧与密文封套。

这些数字不支持现在就定产品配额：

1. 未测父目录 fsync 与硬断电持久性；`atomic_replace_validated` 只保证文件级 sync 与原子重命名。
2. 未接真实 TASK-03 授权签发与 runner 身份握手，轨迹是合成字节而非真实事件分布。
3. 未测整应用 RSS，也未测每次追加的索引写放大在长运行下的累计成本。
4. 未做备份归档副本与加密备份发布。

因此本切片只登记测量结果与相对趋势，不据此宣布段大小、容量上限或保留期；容量上限仍是调用方传入的参数。

## 变异验证

在隔离副本上改两处判定，确认门禁真的会红，然后按原字节恢复（恢复后模块 SHA-256 与改动前一致 `94233cab…02e6`）：

| 变异 | 改法 | 结果 |
| --- | --- | --- |
| 序号缺口放行 | `if first_event_seq != index.next_event_seq` 改为 `<` | `a_gap_or_reordering_in_the_event_sequence_is_refused` 失败（实际返回 `Io` 而不是 `SequenceConflict`） |
| 孤儿段静默删除 | 恢复扫描里把 `quarantine(...)` 换成 `fs::remove_file(...)` | `an_unreferenced_orphan_segment_is_quarantined_and_reported` 失败（隔离目录里没有该段） |
| 恢复不排序 | 删掉 `intents.sort_by_key(...)` | `recovery_rolls_forward_contiguous_intents_in_sequence_order` 失败（只前滚了一段，另一段被判成序号冲突） |
| 不写墓碑 | 删掉 `index.deleted_segments.push(tombstone)` | 7 条删除相关用例同时失败（删除后读取、追加、恢复、全删、预览一致、墓碑缺失检测） |
| 删除顺序反转 | 先删文件、后提交墓碑 | `an_interrupted_delete_never_leaves_the_index_pointing_at_deleted_ciphertext` 失败（`assertion failed: path.exists()`：提交点之前密文已经没了） |
| 导入不校验段摘要 | 去掉 `sha256_hex(&entry.envelope) != record.cipher_digest` | `a_tampered_package_is_rejected_before_anything_is_written` 失败（篡改包被放行） |
| 导入不回滚 | 去掉失败后的 `remove_dir_all` | `a_write_failure_mid_import_rolls_everything_back` 失败（半成品运行目录留在盘上） |
| 魔数不符报成截断 | 把 `UnknownPackageFormat` 换成 `PackageTruncated` | `a_foreign_or_future_format_is_reported_as_unknown_not_as_a_wrong_passphrase` 失败 |
| 放过尾部多余字节 | 去掉 `offset != bytes.len()` 检查 | `trailing_bytes_after_the_segment_area_are_rejected` 失败 |
| 口令错报成格式错 | 把 `WrongPassphrase` 换成 `UnknownPackageFormat` | 两条封装用例同时失败 |
| 放行缺片 | 去掉「片数不足」的检查 | `a_frame_whose_tail_shard_is_missing_fails_closed` 失败（尾部缺片被当成完整正文） |
| 放行重复片号 | 去掉 `shard_index != expected` | `a_frame_with_a_duplicated_shard_index_fails_closed` 失败（两片都自称第 0 片） |
| 分配无视索引 | 把 `index.next_event_seq` 换成固定值 | 三条分配用例同时失败（序号重叠或越界） |
| 去掉跨进程锁 | 把 `acquire_lock` 里的 `try_lock` 换成恒成功 | 确定性互斥用例失败（「父进程还占着锁，子进程就已经写完了」）；注意**只**这条会红，概率性并发用例仍绿 |

| 凭据不看授权 | 把 `grant_history_write` 里的 `authorize_action` 换成空实现 | 三条凭据用例同时失败 |
| 不复查当前策略 | 去掉 `ensure_current` | `turning_history_capture_off_stops_writes_even_though_the_index_still_matches` 失败（旧凭据继续写） |

两处都只改被隔离测试覆盖的判据，生产分支与文档未受影响；变异后立即从备份恢复，未提交变异代码。

## 边界与下一步

- 没有 Tauri 命令、没有 UI、没有产品写入口；TASK-05 继续 partial。
- 大事件分片规则、同一运行并发序号分配的对外协议仍未定案；本切片只保证单进程 + 文件锁下的串行追加。
- 精确删除执行、整包加密备份、导入校验与恢复演练留后续切片。
- TASK-03 授权链、runner 身份握手与平台原生验收完成后，才评估把该存储接为真实写路径。
