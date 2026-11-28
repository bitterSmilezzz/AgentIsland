//! TASK-05 · 受管理运行自有执行历史：密文段发布与聚合索引事务。
//!
//! 本模块只提供隔离的存储层判据：不接 Tauri 命令、不打开产品正文写入口，
//! 也不读写用户的任务或来源历史。TASK-03 的真实授权签发、runner 身份握手
//! 与 macOS 钥匙串原生验收完成前，任何调用方都不得把它当作可写产品路径。
//!
//! 事务边界：聚合索引是唯一的提交权威。段文件先以不可覆盖方式发布并回读校验，
//! 索引原子替换成功之后这次写才算确认；未被索引引用的段永远不返回正文。
//! 段封装与内容封装刻意分开（段用 `AIHS`，内容用 `AIHM`），
//! 两者都无法被对方的解封函数打开。

#![allow(dead_code)]

use crate::atomicfile::{atomic_create_validated, atomic_replace_validated};
use crate::managed_history_crypto::DataKey;
use ring::aead::{Aad, LessSafeKey, Nonce, UnboundKey, AES_256_GCM, NONCE_LEN};
use ring::rand::{SecureRandom, SystemRandom};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::fs::{self, File, OpenOptions};
use std::io;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, OnceLock};
use std::thread;
use std::time::{Duration, Instant};
use zeroize::Zeroizing;

/// 段封装魔数（与内容封装的 `AIHM` 区分开，两者不可互换）。
const SEGMENT_MAGIC: &[u8; 4] = b"AIHS";
const SEGMENT_FORMAT_VERSION: u8 = 1;
/// 段明文里的事件帧魔数：内容封装即便被误塞进段也解不开。
const FRAME_MAGIC: &[u8; 4] = b"AIHF";
const FRAME_FORMAT_VERSION: u8 = 1;

/// 段头 = 魔数 + 版本 + 12 字节随机 nonce。
const SEGMENT_HEADER_LEN: usize = SEGMENT_MAGIC.len() + 1 + NONCE_LEN;
const SEGMENT_TAG_LEN: usize = 16;

const MAX_ID_BYTES: usize = 1024;
const MAX_EVENTS_PER_SEGMENT: usize = 10_000;
const MAX_PAYLOAD_BYTES: usize = 16 * 1024 * 1024;
const MAX_FRAME_BYTES: usize = 64 * 1024 * 1024;
const MAX_INDEX_BYTES: u64 = 8 * 1024 * 1024;
const MAX_SEGMENT_BYTES: u64 =
    MAX_FRAME_BYTES as u64 + SEGMENT_HEADER_LEN as u64 + SEGMENT_TAG_LEN as u64;

const INDEX_FORMAT_VERSION: u32 = 1;
const INTENT_FORMAT_VERSION: u32 = 1;

const LOCK_WAIT: Duration = Duration::from_secs(5);
const LOCK_RETRY: Duration = Duration::from_millis(20);

/// 存储层错误。每个变体都对应一种「必须失败关闭」的可定位状态。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum SegmentError {
    /// 项目、运行、段或幂等标识不合法。
    InvalidIdentity,
    /// 事件序号不是从索引的下一序号开始的连续区间。
    SequenceConflict,
    /// 同一幂等标识被用于不同内容。
    IdempotencyConflict,
    /// 授权版本与索引固定值不一致（撤销或回退）。
    AuthorizationRevoked,
    /// 历史策略版本与索引固定值不一致。
    PolicyChanged,
    /// 版本轮换必须严格单调递增。
    VersionNotAdvanced,
    /// 大事件超出可分片的片数上限（片数 × 片大小会撑爆内存）。
    ShardLimitExceeded,
    /// 容量已满：拒绝新写，绝不驱逐既有段。
    CapacityExceeded,
    /// 段封装损坏、魔数/版本不符或认证失败。
    EnvelopeCorrupt,
    /// 摘要与索引记录不一致。
    DigestMismatch,
    /// 聚合索引不可解析或自检失败。
    IndexCorrupt,
    /// 意图日志不可解析或与索引矛盾。
    JournalCorrupt,
    /// 索引引用的段文件不存在。
    MissingSegment,
    /// 段文件已存在且内容不同：物理段不可覆盖。
    SegmentCollision,
    /// 删除已提交（墓碑落地）但密文文件没删掉；交给恢复重试，不报成功。
    DeleteIncomplete,
    /// 口令不对：AEAD 校验失败。与「未知格式」分开报，避免误导用户重装或换文件。
    WrongPassphrase,
    /// 口令封装/解封失败（随机数或派生失败）。
    PackageSealFailed,
    /// 备份包字节被截断（结构不完整）。
    PackageTruncated,
    /// 不是本应用的整包格式，或是尚未支持的未来版本。
    UnknownPackageFormat,
    /// 备份包缺段，或段数与清单不符。
    BackupIncomplete,
    /// 导入目标已存在；导入不是合并。
    TargetExists,
    /// 目标不存在。
    NotFound,
    /// 测试注入的崩溃点；生产路径永远不返回。
    Interrupted,
    /// 其他 IO 或加密原语失败。
    Io,
    Internal,
}

impl SegmentError {
    pub(crate) fn code(self) -> &'static str {
        match self {
            Self::InvalidIdentity => "invalid_managed_history_identity",
            Self::SequenceConflict => "managed_history_sequence_conflict",
            Self::IdempotencyConflict => "managed_history_idempotency_conflict",
            Self::AuthorizationRevoked => "managed_history_authorization_revoked",
            Self::PolicyChanged => "managed_history_policy_changed",
            Self::VersionNotAdvanced => "managed_history_version_not_advanced",
            Self::CapacityExceeded => "managed_history_capacity_exceeded",
            Self::ShardLimitExceeded => "managed_history_shard_limit_exceeded",
            Self::EnvelopeCorrupt => "managed_history_envelope_corrupt",
            Self::DigestMismatch => "managed_history_digest_mismatch",
            Self::IndexCorrupt => "managed_history_index_corrupt",
            Self::JournalCorrupt => "managed_history_journal_corrupt",
            Self::MissingSegment => "managed_history_segment_missing",
            Self::SegmentCollision => "managed_history_segment_collision",
            Self::DeleteIncomplete => "managed_history_delete_incomplete",
            Self::WrongPassphrase => "managed_history_wrong_passphrase",
            Self::PackageSealFailed => "managed_history_package_seal_failed",
            Self::PackageTruncated => "managed_history_package_truncated",
            Self::UnknownPackageFormat => "managed_history_package_unknown_format",
            Self::BackupIncomplete => "managed_history_backup_incomplete",
            Self::TargetExists => "managed_history_target_exists",
            Self::NotFound => "managed_history_not_found",
            Self::Interrupted => "managed_history_write_interrupted",
            Self::Io => "managed_history_segment_store_failed",
            Self::Internal => "managed_history_segment_crypto_failed",
        }
    }
}

impl std::fmt::Display for SegmentError {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let text = match self {
            Self::InvalidIdentity => "执行历史身份无效",
            Self::SequenceConflict => "事件序号不连续或已回退",
            Self::IdempotencyConflict => "同一幂等标识被用于不同内容",
            Self::AuthorizationRevoked => "执行授权已撤销或版本不匹配",
            Self::PolicyChanged => "历史策略已变更或版本不匹配",
            Self::VersionNotAdvanced => "版本轮换必须严格递增",
            Self::CapacityExceeded => "执行历史容量已满，拒绝新写",
            Self::ShardLimitExceeded => "执行历史事件分片数超限",
            Self::EnvelopeCorrupt => "执行历史密文段损坏或认证失败",
            Self::DigestMismatch => "执行历史段摘要不匹配",
            Self::IndexCorrupt => "执行历史聚合索引损坏",
            Self::JournalCorrupt => "执行历史意图日志损坏",
            Self::MissingSegment => "执行历史密文段缺失",
            Self::SegmentCollision => "执行历史密文段已存在且内容不同",
            Self::DeleteIncomplete => "执行历史删除已提交但文件清理未完成",
            Self::WrongPassphrase => "口令不对，或备份文件已被改动",
            Self::PackageSealFailed => "备份包口令封装失败",
            Self::PackageTruncated => "执行历史备份包不完整（结构被截断）",
            Self::UnknownPackageFormat => "不是受支持的执行历史备份包格式",
            Self::BackupIncomplete => "执行历史备份包不完整",
            Self::TargetExists => "导入目标已存在，不覆盖",
            Self::NotFound => "执行历史目标不存在",
            Self::Interrupted => "执行历史写入被中断",
            Self::Io => "执行历史存储操作失败",
            Self::Internal => "执行历史加密操作失败",
        };
        formatter.write_str(text)
    }
}

impl std::error::Error for SegmentError {}

fn io_error() -> SegmentError {
    SegmentError::Io
}

/// 一个大事件的正文被切成若干片后的结果。
///
/// ADR 0042 第 20 行把「大事件的正文分片规则」列为实施前置项。
/// 切片必须**确定性**：同一份正文与同一片大小必须切出同样的片，
/// 否则重放与恢复都会得到不同的字节，幂等对账就失去意义。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct ShardPlan {
    /// 切出的片数；1 表示原文未超过单片上限，未被切分。
    pub(crate) shard_count: u32,
    /// 每片的字节数上限（最后一片可能更短）。
    pub(crate) shard_bytes: usize,
    /// 每片对应的全局事件序号：分片是**独立逻辑事件**，各有各的序号。
    pub(crate) first_event_seq: u64,
}

/// 单片正文上限。超过就切片，避免一个段里塞进超大事件把索引与内存都拖垮。
const MAX_SHARD_BYTES: usize = 1024 * 1024;

/// 单个逻辑事件允许的最大片数。1_000_000 片 × 1 MiB 远超任何合理事件，
/// 设上限是为了让「片数 × 片大小」不会变成一个能撑爆内存的乘积。
const MAX_SHARDS_PER_EVENT: u32 = 64;
/// 一条逻辑执行事件。序号在运行内单调连续；事件 ID 稳定可重放。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct HistoryEvent {
    pub(crate) event_seq: u64,
    pub(crate) event_id: String,
    pub(crate) artifact_id: String,
    pub(crate) content_version: u64,
    pub(crate) shard_index: u32,
    pub(crate) shard_count: u32,
    pub(crate) payload: Vec<u8>,
}

/// 段身份：全部字段进 AAD，互换任何一个都会认证失败。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct SegmentIdentity {
    pub(crate) project_id: String,
    pub(crate) run_id: String,
    pub(crate) segment_id: String,
    pub(crate) first_event_seq: u64,
    pub(crate) last_event_seq: u64,
    pub(crate) authorization_version: u64,
    pub(crate) history_policy_version: u64,
    pub(crate) idempotency_id: String,
}

#[derive(Debug, Clone)]
pub(crate) struct AppendRequest<'a> {
    pub(crate) project_id: &'a str,
    pub(crate) run_id: &'a str,
    pub(crate) authorization_version: u64,
    pub(crate) history_policy_version: u64,
    pub(crate) idempotency_id: &'a str,
    pub(crate) events: &'a [HistoryEvent],
}

/// 序号分配请求：调用方**不自带**事件序号，由存储层分配。
///
/// ADR 0042 把「同一运行并发追加的序号分配」列为实施前置项。
/// 之前 `AppendRequest` 要求调用方填 `event_seq`，两个并发调用会算出同一个序号，
/// 后到的那个直接被 `SequenceConflict` 拒绝——这不是并发协议，只是失败。
/// 真正的协议是：**序号由存储层在锁内分配**，调用方只管内容与幂等身份。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct AllocateRequest<'a> {
    pub(crate) project_id: &'a str,
    pub(crate) run_id: &'a str,
    pub(crate) authorization_version: u64,
    pub(crate) history_policy_version: u64,
    pub(crate) idempotency_id: &'a str,
    /// 待追加的事件。`event_seq` 字段会被**忽略并覆盖**。
    pub(crate) events: &'a [HistoryEvent],
}

/// 序号分配回执。分配到的序号区间由存储层保证与已有内容**连续且不重叠**。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct AllocateReceipt {
    pub(crate) segment_id: String,
    /// 第一条事件的序号。
    pub(crate) first_event_seq: u64,
    /// 最后一条事件的序号（含分片时是最后一片的序号）。
    pub(crate) last_event_seq: u64,
    /// 实际写入的事件条数（分片后可能多于请求条数）。
    pub(crate) event_count: u32,
    /// 写完之后索引里的下一序号。
    pub(crate) next_event_seq: u64,
    pub(crate) index_revision: u64,
    pub(crate) idempotent_replay: bool,
}
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct AppendReceipt {
    pub(crate) segment_id: String,
    pub(crate) first_event_seq: u64,
    pub(crate) last_event_seq: u64,
    pub(crate) event_count: u32,
    pub(crate) cipher_bytes: u64,
    pub(crate) total_cipher_bytes: u64,
    pub(crate) index_revision: u64,
    /// 同幂等标识 + 同内容的重放：没有新增段，也没有重复计数。
    pub(crate) idempotent_replay: bool,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct RunContent {
    pub(crate) events: Vec<HistoryEvent>,
    pub(crate) index_revision: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct QuarantineEntry {
    pub(crate) segment_id: String,
    pub(crate) bytes: u64,
    pub(crate) reason: &'static str,
}

#[derive(Debug, Clone, Default)]
pub(crate) struct RecoveryReport {
    /// 索引已引用、本次只清掉残留意图的段。
    pub(crate) stale_intents_removed: Vec<String>,
    /// 段已发布但索引没提交，本次前滚补进索引的段。
    pub(crate) rolled_forward: Vec<String>,
    /// 未提交且不可认证的段，移到隔离目录（不删除字节）。
    pub(crate) quarantined: Vec<QuarantineEntry>,
    /// 删除已提交但文件残留，本次补删完成的段。
    pub(crate) delete_cleanup_completed: Vec<String>,
    /// 索引引用但文件缺失/损坏等必须人工介入的问题。
    pub(crate) problems: Vec<String>,
    pub(crate) committed_segments: usize,
    pub(crate) index_revision: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct BackupEntry {
    pub(crate) segment_id: String,
    pub(crate) first_event_seq: u64,
    pub(crate) last_event_seq: u64,
    pub(crate) authorization_version: u64,
    pub(crate) history_policy_version: u64,
    pub(crate) cipher_bytes: u64,
    pub(crate) cipher_digest: String,
    pub(crate) content_digest: String,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct BackupManifest {
    pub(crate) project_id: String,
    pub(crate) run_id: String,
    pub(crate) index_revision: u64,
    pub(crate) index_digest: String,
    pub(crate) entries: Vec<BackupEntry>,
    pub(crate) total_cipher_bytes: u64,
}

/// 整包备份文件的外层容器说明：本层负责「这个文件里装的是什么、能不能安全解析」。
/// 口令 → 密钥 → AEAD 仍由 `backup_crypt` 负责。两层分开是因为 ADR 0041 要求
/// **未知格式**与**错误口令**给出不同结论：格式不认识就不该去试口令。
const PACKAGE_MAGIC: &[u8; 4] = b"AIHP";
const PACKAGE_FORMAT_VERSION: u32 = 1;

/// 整包里的一份清单：只描述结构，不含明文。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct PackageManifest {
    format_version: u32,
    project_id: String,
    run_id: String,
    index_revision: u64,
    index_digest: String,
    index_bytes: Vec<u8>,
    segments: Vec<PackageSegmentEntry>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct PackageSegmentEntry {
    segment_id: String,
    cipher_bytes: u64,
    cipher_digest: String,
}
/// 整包备份里的一个密文段：只有段 ID 与封套字节，不含明文。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct BackupSegment {
    pub(crate) segment_id: String,
    pub(crate) envelope: Vec<u8>,
}

/// 一次导出的整包内容。清单/摘要来自索引，段字节来自文件；导入时会再对一次。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct BackupPackage {
    pub(crate) project_id: String,
    pub(crate) run_id: String,
    pub(crate) index_revision: u64,
    pub(crate) index_digest: String,
    pub(crate) index_bytes: Vec<u8>,
    pub(crate) segments: Vec<BackupSegment>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct ImportReceipt {
    pub(crate) project_id: String,
    pub(crate) run_id: String,
    pub(crate) index_revision: u64,
    pub(crate) segment_count: usize,
    pub(crate) event_count: u64,
    pub(crate) deleted_segment_count: usize,
    pub(crate) cipher_bytes: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum DeleteTarget {
    Artifact(String),
    Event(String),
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct SegmentCoverage {
    pub(crate) segment_id: String,
    pub(crate) event_count: u32,
    pub(crate) matched_events: u32,
    pub(crate) cipher_bytes: u64,
}

/// 一次删除的结果。`deleted_segments` 是真正从索引移除并删掉文件的段；
/// `retained_segments` 是被目标部分覆盖、因此必须整段保留的段。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct DeleteReceipt {
    pub(crate) project_id: String,
    pub(crate) run_id: String,
    pub(crate) deleted_segments: Vec<SegmentCoverage>,
    pub(crate) retained_segments: Vec<SegmentCoverage>,
    pub(crate) deleted_events: u64,
    pub(crate) retained_events: u64,
    pub(crate) reclaimed_cipher_bytes: u64,
    pub(crate) index_revision: u64,
}

/// 删除预览。`executed` 恒为 false —— 预览永远不动任何字节。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct DeletePlan {
    pub(crate) project_id: String,
    pub(crate) run_id: String,
    pub(crate) removable_segments: Vec<SegmentCoverage>,
    pub(crate) retained_segments: Vec<SegmentCoverage>,
    pub(crate) removable_events: u64,
    pub(crate) retained_events: u64,
    pub(crate) removable_cipher_bytes: u64,
    pub(crate) executed: bool,
}

/// 聚合索引里的一条段记录。全部字段都参与索引自检。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct SegmentRecord {
    segment_id: String,
    idempotency_id: String,
    first_event_seq: u64,
    last_event_seq: u64,
    event_count: u32,
    logical_bytes: u64,
    cipher_bytes: u64,
    content_digest: String,
    cipher_digest: String,
    authorization_version: u64,
    history_policy_version: u64,
}

/// 一个运行的聚合索引：唯一的提交权威。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct RunIndex {
    format_version: u32,
    revision: u64,
    project_id: String,
    run_id: String,
    authorization_version: u64,
    history_policy_version: u64,
    next_event_seq: u64,
    segment_count: u32,
    event_count: u64,
    total_logical_bytes: u64,
    total_cipher_bytes: u64,
    segments: Vec<SegmentRecord>,
    /// 已删除段的墓碑：只保留逻辑身份与摘要，密文文件已不可用。
    /// 保留它才能证明「这段序号是删掉的，不是丢的」，读取与校验都不必猜。
    #[serde(default)]
    deleted_segments: Vec<SegmentRecord>,
    #[serde(default)]
    deleted_event_count: u64,
    #[serde(default)]
    deleted_cipher_bytes: u64,
}

impl RunIndex {
    fn new(
        project_id: &str,
        run_id: &str,
        authorization_version: u64,
        history_policy_version: u64,
    ) -> Self {
        Self {
            format_version: INDEX_FORMAT_VERSION,
            revision: 0,
            project_id: project_id.to_owned(),
            run_id: run_id.to_owned(),
            authorization_version,
            history_policy_version,
            next_event_seq: 1,
            segment_count: 0,
            event_count: 0,
            total_logical_bytes: 0,
            total_cipher_bytes: 0,
            segments: Vec::new(),
            deleted_segments: Vec::new(),
            deleted_event_count: 0,
            deleted_cipher_bytes: 0,
        }
    }

    fn validate(&self, project_id: &str, run_id: &str) -> Result<(), SegmentError> {
        if self.format_version != INDEX_FORMAT_VERSION
            || self.project_id != project_id
            || self.run_id != run_id
            || self.authorization_version == 0
            || self.history_policy_version == 0
            || self.next_event_seq == 0
        {
            return Err(SegmentError::IndexCorrupt);
        }
        // 存活段与墓碑一起必须**连续覆盖** 1..next_event_seq。删除只在墓碑上留痕，
        // 因此序号缺口永远只有两种可能：墓碑解释得了（真删过），或索引损坏。
        // 这样「删掉中间一段」不会把索引变成看起来像丢失的稀疏表。
        for record in self.segments.iter().chain(self.deleted_segments.iter()) {
            if record.segment_id.len() != 32
                || !record
                    .segment_id
                    .bytes()
                    .all(|byte| byte.is_ascii_hexdigit())
                || record.last_event_seq < record.first_event_seq
                || record.cipher_bytes == 0
                || record.content_digest.len() != 64
                || record.cipher_digest.len() != 64
                || record.authorization_version == 0
                || record.history_policy_version == 0
                || record.event_count == 0
            {
                return Err(SegmentError::IndexCorrupt);
            }
            let span = record
                .last_event_seq
                .saturating_sub(record.first_event_seq)
                .saturating_add(1);
            if span != u64::from(record.event_count) {
                return Err(SegmentError::IndexCorrupt);
            }
        }
        let mut spans = self
            .segments
            .iter()
            .map(|record| (record.first_event_seq, record.last_event_seq, true))
            .chain(
                self.deleted_segments
                    .iter()
                    .map(|record| (record.first_event_seq, record.last_event_seq, false)),
            )
            .collect::<Vec<_>>();
        spans.sort_by_key(|(first, _, _)| *first);

        let mut expected_seq = 1u64;
        let mut cipher_bytes = 0u64;
        let mut logical_bytes = 0u64;
        let mut events = 0u64;
        let mut deleted_events = 0u64;
        let mut deleted_cipher_bytes = 0u64;
        for (first, last, live) in spans {
            if first != expected_seq {
                return Err(SegmentError::IndexCorrupt);
            }
            expected_seq = last.checked_add(1).ok_or(SegmentError::IndexCorrupt)?;
            let record = if live {
                self.segments
                    .iter()
                    .find(|record| record.first_event_seq == first)
            } else {
                self.deleted_segments
                    .iter()
                    .find(|record| record.first_event_seq == first)
            }
            .ok_or(SegmentError::IndexCorrupt)?;
            if live {
                cipher_bytes = cipher_bytes
                    .checked_add(record.cipher_bytes)
                    .ok_or(SegmentError::IndexCorrupt)?;
                logical_bytes = logical_bytes
                    .checked_add(record.logical_bytes)
                    .ok_or(SegmentError::IndexCorrupt)?;
                events = events
                    .checked_add(u64::from(record.event_count))
                    .ok_or(SegmentError::IndexCorrupt)?;
            } else {
                deleted_cipher_bytes = deleted_cipher_bytes
                    .checked_add(record.cipher_bytes)
                    .ok_or(SegmentError::IndexCorrupt)?;
                deleted_events = deleted_events
                    .checked_add(u64::from(record.event_count))
                    .ok_or(SegmentError::IndexCorrupt)?;
            }
        }
        if self.next_event_seq != expected_seq
            || self.segment_count as usize != self.segments.len()
            || self.event_count != events
            || self.deleted_event_count != deleted_events
            || self.total_cipher_bytes != cipher_bytes
            || self.deleted_cipher_bytes != deleted_cipher_bytes
            || self.total_logical_bytes != logical_bytes
        {
            return Err(SegmentError::IndexCorrupt);
        }
        Ok(())
    }

    fn record(&self, segment_id: &str) -> Option<&SegmentRecord> {
        self.segments
            .iter()
            .find(|record| record.segment_id == segment_id)
    }

    fn is_deleted(&self, segment_id: &str) -> bool {
        self.deleted_segments
            .iter()
            .any(|record| record.segment_id == segment_id)
    }

    fn push(&mut self, record: SegmentRecord) {
        self.next_event_seq = record.last_event_seq.saturating_add(1);
        self.segment_count = self.segment_count.saturating_add(1);
        self.event_count = self
            .event_count
            .saturating_add(u64::from(record.event_count));
        self.total_logical_bytes = self
            .total_logical_bytes
            .saturating_add(record.logical_bytes);
        self.total_cipher_bytes = self.total_cipher_bytes.saturating_add(record.cipher_bytes);
        self.revision = self.revision.saturating_add(1);
        self.segments.push(record);
    }
}

/// 意图日志：写段之前落盘的「准备做什么」，恢复据此前滚或回滚。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct JournalIntent {
    format_version: u32,
    project_id: String,
    run_id: String,
    segment_id: String,
    idempotency_id: String,
    first_event_seq: u64,
    last_event_seq: u64,
    event_count: u32,
    logical_bytes: u64,
    cipher_bytes: u64,
    content_digest: String,
    cipher_digest: String,
    authorization_version: u64,
    history_policy_version: u64,
}

impl JournalIntent {
    fn identity(&self) -> SegmentIdentity {
        SegmentIdentity {
            project_id: self.project_id.clone(),
            run_id: self.run_id.clone(),
            segment_id: self.segment_id.clone(),
            first_event_seq: self.first_event_seq,
            last_event_seq: self.last_event_seq,
            authorization_version: self.authorization_version,
            history_policy_version: self.history_policy_version,
            idempotency_id: self.idempotency_id.clone(),
        }
    }

    fn record(&self) -> SegmentRecord {
        SegmentRecord {
            segment_id: self.segment_id.clone(),
            idempotency_id: self.idempotency_id.clone(),
            first_event_seq: self.first_event_seq,
            last_event_seq: self.last_event_seq,
            event_count: self.event_count,
            logical_bytes: self.logical_bytes,
            cipher_bytes: self.cipher_bytes,
            content_digest: self.content_digest.clone(),
            cipher_digest: self.cipher_digest.clone(),
            authorization_version: self.authorization_version,
            history_policy_version: self.history_policy_version,
        }
    }
}

/// 测试注入的崩溃点：在某个副作用之后立刻「断电」。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Failpoint {
    AfterIntent,
    AfterSegment,
    AfterIndex,
    /// 删除的提交点之前（索引尚未发布）。正确顺序下此刻密文文件都还在。
    BeforeDeleteCommit,
}

/// 一个隔离根目录下的段存储。容量按项目统计。
pub(crate) struct SegmentStore {
    root: PathBuf,
    capacity_bytes: u64,
    /// 进程级闸门。**按根目录共享**，不是按实例：
    /// 同一存储根下的多个实例必须互斥，否则两个实例会各自读到同一个
    /// next_event_seq，分配出重叠的序号。
    gate: Arc<Mutex<()>>,
}

impl SegmentStore {
    pub(crate) fn at_path(root: PathBuf, capacity_bytes: u64) -> Result<Self, SegmentError> {
        fs::create_dir_all(root.join("runs")).map_err(|_| io_error())?;
        Ok(Self {
            root: root.clone(),
            capacity_bytes,
            gate: process_gate(&root)?,
        })
    }

    pub(crate) fn root(&self) -> &Path {
        &self.root
    }

    fn run_dir(&self, project_id: &str, run_id: &str) -> Result<PathBuf, SegmentError> {
        if !valid_project_id(project_id) || !valid_run_id(run_id) {
            return Err(SegmentError::InvalidIdentity);
        }
        Ok(self.root.join("runs").join(project_id).join(run_id))
    }

    fn ensure_run_dirs(&self, run_dir: &Path) -> Result<(), SegmentError> {
        for sub in ["segments", "journal", "quarantine"] {
            fs::create_dir_all(run_dir.join(sub)).map_err(|_| io_error())?;
        }
        Ok(())
    }

    fn index_path(run_dir: &Path) -> PathBuf {
        run_dir.join("index.json")
    }

    fn segment_path(run_dir: &Path, segment_id: &str) -> PathBuf {
        run_dir.join("segments").join(format!("{segment_id}.seg"))
    }

    fn journal_path(run_dir: &Path, segment_id: &str) -> PathBuf {
        run_dir.join("journal").join(format!("{segment_id}.json"))
    }

    fn acquire_lock(&self, run_dir: &Path) -> Result<File, SegmentError> {
        let lock_path = run_dir.join("lock");
        let mut options = OpenOptions::new();
        options.read(true).write(true).create(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600).custom_flags(libc::O_NOFOLLOW);
        }
        #[cfg(windows)]
        {
            use std::os::windows::fs::OpenOptionsExt;
            options.custom_flags(
                windows_sys::Win32::Storage::FileSystem::FILE_FLAG_OPEN_REPARSE_POINT,
            );
        }
        let file = options.open(&lock_path).map_err(|_| io_error())?;
        ensure_private_regular_file(&file)?;
        let started = Instant::now();
        loop {
            match file.try_lock() {
                Ok(()) => return Ok(file),
                Err(std::fs::TryLockError::WouldBlock) if started.elapsed() < LOCK_WAIT => {
                    thread::sleep(LOCK_RETRY);
                }
                Err(_) => return Err(io_error()),
            }
        }
    }

    fn load_index(
        &self,
        run_dir: &Path,
        project_id: &str,
        run_id: &str,
    ) -> Result<Option<RunIndex>, SegmentError> {
        let path = Self::index_path(run_dir);
        let bytes = match fs::read(&path) {
            Ok(bytes) => bytes,
            Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(None),
            Err(_) => return Err(io_error()),
        };
        if bytes.len() as u64 > MAX_INDEX_BYTES {
            return Err(SegmentError::IndexCorrupt);
        }
        let index: RunIndex =
            serde_json::from_slice(&bytes).map_err(|_| SegmentError::IndexCorrupt)?;
        index.validate(project_id, run_id)?;
        Ok(Some(index))
    }

    fn publish_index(&self, run_dir: &Path, index: &RunIndex) -> Result<(), SegmentError> {
        let bytes = serde_json::to_vec(index).map_err(|_| SegmentError::Internal)?;
        let expected = index.clone();
        let project_id = index.project_id.clone();
        let run_id = index.run_id.clone();
        atomic_replace_validated(&Self::index_path(run_dir), &bytes, move |staged| {
            let staged_bytes = fs::read(staged)?;
            let parsed: RunIndex = serde_json::from_slice(&staged_bytes)
                .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "index unreadable"))?;
            if parsed != expected {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidData,
                    "index re-read mismatch",
                ));
            }
            parsed
                .validate(&project_id, &run_id)
                .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "index self-check"))
        })
        .map_err(|_| io_error())
    }

    fn write_intent(&self, run_dir: &Path, intent: &JournalIntent) -> Result<(), SegmentError> {
        let bytes = serde_json::to_vec(intent).map_err(|_| SegmentError::Internal)?;
        let expected = intent.clone();
        atomic_replace_validated(
            &Self::journal_path(run_dir, &intent.segment_id),
            &bytes,
            move |staged| {
                let staged_bytes = fs::read(staged)?;
                let parsed: JournalIntent = serde_json::from_slice(&staged_bytes)
                    .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "intent unreadable"))?;
                if parsed != expected {
                    return Err(io::Error::new(
                        io::ErrorKind::InvalidData,
                        "intent re-read mismatch",
                    ));
                }
                Ok(())
            },
        )
        .map_err(|_| io_error())
    }

    /// 容量按项目累计：只统计已提交段，绝不驱逐。
    fn project_used_bytes(&self, project_id: &str) -> Result<u64, SegmentError> {
        let project_dir = self.root.join("runs").join(project_id);
        let entries = match fs::read_dir(&project_dir) {
            Ok(entries) => entries,
            Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(0),
            Err(_) => return Err(io_error()),
        };
        let mut total = 0u64;
        for entry in entries {
            let entry = entry.map_err(|_| io_error())?;
            let path = entry.path();
            if !path.is_dir() {
                continue;
            }
            let index_path = path.join("index.json");
            let bytes = match fs::read(&index_path) {
                Ok(bytes) => bytes,
                Err(error) if error.kind() == io::ErrorKind::NotFound => continue,
                Err(_) => return Err(io_error()),
            };
            let index: RunIndex =
                serde_json::from_slice(&bytes).map_err(|_| SegmentError::IndexCorrupt)?;
            total = total.saturating_add(index.total_cipher_bytes);
        }
        Ok(total)
    }

    pub(crate) fn append(
        &self,
        key: &DataKey,
        request: &AppendRequest<'_>,
    ) -> Result<AppendReceipt, SegmentError> {
        self.append_inner(key, request, None, false)
    }

    /// 按**授权凭据**写入：项目、运行与两个版本号全部来自凭据。
    ///
    /// 这是 ADR 0041 与 ADR 0043 的接线点。没有这条路径时，存储层只能相信
    /// 调用方自称的 `authorization_version` / `history_policy_version`——
    /// 而版本号本身不证明任何授权。有了它，写入方必须先拿到
    /// `RunAuthorization::grant_history_write` 发出的凭据。
    ///
    /// 凭据里冻结的版本仍要和索引里的当前版本核对：
    /// 授权在两次写入之间被撤销或策略被改，索引会拒绝旧版本（失败关闭）。
    ///
    /// 调用方还必须把**当前**策略一并交进来：索引只会说「这段历史是用哪版写的」，
    /// 不会因为用户后来关掉采集而变化。签发之后策略前进了，只有当前策略知道。
    pub(crate) fn append_under_grant(
        &self,
        key: &DataKey,
        grant: &crate::managed_run_authorization::HistoryWriteGrant,
        current: &crate::managed_run_authorization::ProjectAuthorization,
        idempotency_id: &str,
        events: &[HistoryEvent],
    ) -> Result<AppendReceipt, SegmentError> {
        grant
            .ensure_current(current)
            .map_err(|refusal| match refusal {
                crate::managed_run_authorization::Refusal::HistoryCaptureDisabledOrChanged => {
                    SegmentError::PolicyChanged
                }
                crate::managed_run_authorization::Refusal::AuthorizationChanged => {
                    SegmentError::AuthorizationRevoked
                }
                crate::managed_run_authorization::Refusal::TargetMismatch => {
                    SegmentError::InvalidIdentity
                }
                _ => SegmentError::PolicyChanged,
            })?;
        self.append(
            key,
            &AppendRequest {
                project_id: grant.project_id(),
                run_id: grant.run_id(),
                authorization_version: grant.authorization_version(),
                history_policy_version: grant.history_policy_version(),
                idempotency_id,
                events,
            },
        )
    }
    /// 按**存储层分配的序号**追加事件。
    ///
    /// 这是并发追加的对外协议：调用方只交内容与幂等身份，不交序号。
    /// 序号在锁内由索引的 `next_event_seq` 决定，因此两个并发调用会拿到
    /// **不同的连续区间**，而不是第二个直接撞上 `SequenceConflict`。
    ///
    /// 幂等语义不变：同幂等标识 + 同内容 = 重放成功（不新增段、不重复计数）；
    /// 同标识 + 不同内容 = 冲突失败关闭。
    pub(crate) fn allocate_and_append(
        &self,
        key: &DataKey,
        request: &AllocateRequest<'_>,
    ) -> Result<AllocateReceipt, SegmentError> {
        if request.events.is_empty() {
            return Err(SegmentError::InvalidIdentity);
        }
        validate_idempotency(request.idempotency_id)?;
        if request.authorization_version == 0 || request.history_policy_version == 0 {
            return Err(SegmentError::InvalidIdentity);
        }
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(request.project_id, request.run_id)?;
        self.ensure_run_dirs(&run_dir)?;
        let _file_guard = self.acquire_lock(&run_dir)?;

        let existing = self.load_index(&run_dir, request.project_id, request.run_id)?;
        let index = match existing {
            Some(index) => {
                if index.authorization_version != request.authorization_version {
                    return Err(SegmentError::AuthorizationRevoked);
                }
                if index.history_policy_version != request.history_policy_version {
                    return Err(SegmentError::PolicyChanged);
                }
                index
            }
            None => RunIndex::new(
                request.project_id,
                request.run_id,
                request.authorization_version,
                request.history_policy_version,
            ),
        };

        // 幂等先判：重放不应消耗新序号，也不该因为序号已被别的调用占用而失败。
        if index
            .segments
            .iter()
            .any(|record| record.idempotency_id == request.idempotency_id)
        {
            let receipt = self.append_locked(
                key,
                &run_dir,
                &AppendRequest {
                    project_id: request.project_id,
                    run_id: request.run_id,
                    authorization_version: request.authorization_version,
                    history_policy_version: request.history_policy_version,
                    idempotency_id: request.idempotency_id,
                    events: request.events,
                },
                None,
            )?;
            return Ok(AllocateReceipt {
                segment_id: receipt.segment_id,
                first_event_seq: receipt.first_event_seq,
                last_event_seq: receipt.last_event_seq,
                event_count: receipt.event_count,
                next_event_seq: receipt.last_event_seq.saturating_add(1),
                index_revision: receipt.index_revision,
                idempotent_replay: true,
            });
        }

        // 序号在这里分配：锁内读取索引的 next_event_seq，两个并发调用拿到不同区间。
        let mut next_seq = index.next_event_seq;
        let mut allocated: Vec<HistoryEvent> = Vec::with_capacity(request.events.len());
        for event in request.events {
            let piece = split_event(event, next_seq)?;
            next_seq = piece[piece.len() - 1].event_seq.saturating_add(1);
            allocated.extend(piece);
        }

        let receipt = self.append_locked(
            key,
            &run_dir,
            &AppendRequest {
                project_id: request.project_id,
                run_id: request.run_id,
                authorization_version: request.authorization_version,
                history_policy_version: request.history_policy_version,
                idempotency_id: request.idempotency_id,
                events: &allocated,
            },
            None,
        )?;
        Ok(AllocateReceipt {
            segment_id: receipt.segment_id,
            first_event_seq: receipt.first_event_seq,
            last_event_seq: receipt.last_event_seq,
            event_count: receipt.event_count,
            next_event_seq: receipt.last_event_seq.saturating_add(1),
            index_revision: receipt.index_revision,
            idempotent_replay: false,
        })
    }
    /// 追加一条**可能超大**的事件：超限时按 `plan_shards` 切成多片写入。
    ///
    /// 这是 ADR 0042 第 20 行「大事件的正文分片规则」的实施入口。
    /// 调用方只交一条逻辑事件；切分在 `append_inner` **锁内**完成，
    /// 因此片的起始序号必然等于索引的下一序号，不会与并发追加错位。
    ///
    /// 片占用独立的全局序号，所以一次追加可能推进多个序号位；
    /// 回执里的 `first_event_seq` / `last_event_seq` 覆盖全部片。
    pub(crate) fn append_sharded(
        &self,
        key: &DataKey,
        request: &AppendRequest<'_>,
    ) -> Result<AppendReceipt, SegmentError> {
        if request.events.len() != 1 {
            return Err(SegmentError::InvalidIdentity);
        }
        self.append_inner(key, request, None, true)
    }

    fn append_inner(
        &self,
        key: &DataKey,
        request: &AppendRequest<'_>,
        failpoint: Option<Failpoint>,
        shard_large_events: bool,
    ) -> Result<AppendReceipt, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(request.project_id, request.run_id)?;
        self.ensure_run_dirs(&run_dir)?;
        let _file_guard = self.acquire_lock(&run_dir)?;

        // 超大事件在**锁内**切分：片的起始序号必须等于索引的下一序号，
        // 否则并发追加会让片与序号错位。
        let events: Vec<HistoryEvent> = if shard_large_events {
            let existing_for_seq = self.load_index(&run_dir, request.project_id, request.run_id)?;
            let mut next_seq = existing_for_seq
                .as_ref()
                .map(|index| index.next_event_seq)
                .unwrap_or(request.events[0].event_seq);
            let mut shards = Vec::new();
            for event in request.events {
                let piece = split_event(event, next_seq)?;
                next_seq = piece[piece.len() - 1].event_seq.saturating_add(1);
                shards.extend(piece);
            }
            shards
        } else {
            request.events.to_vec()
        };
        self.append_locked(
            key,
            &run_dir,
            &AppendRequest {
                project_id: request.project_id,
                run_id: request.run_id,
                authorization_version: request.authorization_version,
                history_policy_version: request.history_policy_version,
                idempotency_id: request.idempotency_id,
                events: &events,
            },
            failpoint,
        )
    }

    /// **已持锁**的追加实现：调用方必须已经拿到进程锁与运行目录锁。
    ///
    /// 拆成两半是因为 `std::sync::Mutex` 不可重入：`allocate_and_append`
    /// 需要在锁内读索引来分配序号、再在锁内写入，两步必须是同一把锁。
    fn append_locked(
        &self,
        key: &DataKey,
        run_dir: &Path,
        request: &AppendRequest<'_>,
        failpoint: Option<Failpoint>,
    ) -> Result<AppendReceipt, SegmentError> {
        let events = request.events;
        validate_events(&events)?;
        validate_idempotency(request.idempotency_id)?;
        if request.authorization_version == 0 || request.history_policy_version == 0 {
            return Err(SegmentError::InvalidIdentity);
        }

        let existing = self.load_index(&run_dir, request.project_id, request.run_id)?;
        let mut index = match existing {
            Some(index) => {
                if index.authorization_version != request.authorization_version {
                    return Err(SegmentError::AuthorizationRevoked);
                }
                if index.history_policy_version != request.history_policy_version {
                    return Err(SegmentError::PolicyChanged);
                }
                index
            }
            None => RunIndex::new(
                request.project_id,
                request.run_id,
                request.authorization_version,
                request.history_policy_version,
            ),
        };

        let plaintext = encode_events(&events)?;
        let content_digest = sha256_hex(&plaintext);

        // 幂等：同标识同内容 = 重放成功；同标识不同内容 = 冲突失败关闭。
        if let Some(record) = index
            .segments
            .iter()
            .find(|record| record.idempotency_id == request.idempotency_id)
        {
            if record.content_digest != content_digest {
                return Err(SegmentError::IdempotencyConflict);
            }
            if record.first_event_seq != events[0].event_seq
                || record.last_event_seq != events[events.len() - 1].event_seq
            {
                return Err(SegmentError::IdempotencyConflict);
            }
            return Ok(AppendReceipt {
                segment_id: record.segment_id.clone(),
                first_event_seq: record.first_event_seq,
                last_event_seq: record.last_event_seq,
                event_count: record.event_count,
                cipher_bytes: record.cipher_bytes,
                total_cipher_bytes: index.total_cipher_bytes,
                index_revision: index.revision,
                idempotent_replay: true,
            });
        }

        let first_event_seq = events[0].event_seq;
        let last_event_seq = events[events.len() - 1].event_seq;
        if first_event_seq != index.next_event_seq {
            return Err(SegmentError::SequenceConflict);
        }

        let segment_id = random_segment_id()?;
        let identity = SegmentIdentity {
            project_id: request.project_id.to_owned(),
            run_id: request.run_id.to_owned(),
            segment_id: segment_id.clone(),
            first_event_seq,
            last_event_seq,
            authorization_version: index.authorization_version,
            history_policy_version: index.history_policy_version,
            idempotency_id: request.idempotency_id.to_owned(),
        };
        let envelope = seal_segment(key, &identity, &plaintext)?;
        let cipher_digest = sha256_hex(&envelope);
        let cipher_bytes = envelope.len() as u64;
        let logical_bytes = plaintext.len() as u64;
        let event_count = events.len() as u32;

        let used = self.project_used_bytes(request.project_id)?;
        if used.saturating_add(cipher_bytes) > self.capacity_bytes {
            return Err(SegmentError::CapacityExceeded);
        }

        let intent = JournalIntent {
            format_version: INTENT_FORMAT_VERSION,
            project_id: request.project_id.to_owned(),
            run_id: request.run_id.to_owned(),
            segment_id: segment_id.clone(),
            idempotency_id: request.idempotency_id.to_owned(),
            first_event_seq,
            last_event_seq,
            event_count,
            logical_bytes,
            cipher_bytes,
            content_digest: content_digest.clone(),
            cipher_digest: cipher_digest.clone(),
            authorization_version: index.authorization_version,
            history_policy_version: index.history_policy_version,
        };
        self.write_intent(&run_dir, &intent)?;
        if failpoint == Some(Failpoint::AfterIntent) {
            return Err(SegmentError::Interrupted);
        }

        let segment_path = Self::segment_path(&run_dir, &segment_id);
        let validate_identity = identity.clone();
        let expected_cipher = cipher_digest.clone();
        let expected_content = content_digest.clone();
        let segment_key =
            DataKey::from_slice(key.as_bytes()).map_err(|_| SegmentError::Internal)?;
        let publish = atomic_create_validated(&segment_path, &envelope, move |staged| {
            let staged_bytes = fs::read(staged)?;
            if sha256_hex(&staged_bytes) != expected_cipher {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidData,
                    "segment digest mismatch",
                ));
            }
            let opened = open_segment(&segment_key, &validate_identity, &staged_bytes)
                .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "segment unsealable"))?;
            if sha256_hex(&opened) != expected_content {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidData,
                    "segment content digest mismatch",
                ));
            }
            Ok(())
        });
        match publish {
            Ok(()) => {}
            Err(error) if error.kind() == io::ErrorKind::AlreadyExists => {
                // 物理段不可覆盖：已存在就必须逐字节等价，否则失败关闭。
                let existing_bytes = fs::read(&segment_path).map_err(|_| io_error())?;
                if sha256_hex(&existing_bytes) != cipher_digest {
                    return Err(SegmentError::SegmentCollision);
                }
            }
            Err(_) => return Err(io_error()),
        }
        if failpoint == Some(Failpoint::AfterSegment) {
            return Err(SegmentError::Interrupted);
        }

        index.push(intent.record());
        self.publish_index(&run_dir, &index)?;
        if failpoint == Some(Failpoint::AfterIndex) {
            return Err(SegmentError::Interrupted);
        }

        let _ = fs::remove_file(Self::journal_path(&run_dir, &segment_id));
        Ok(AppendReceipt {
            segment_id,
            first_event_seq,
            last_event_seq,
            event_count,
            cipher_bytes,
            total_cipher_bytes: index.total_cipher_bytes,
            index_revision: index.revision,
            idempotent_replay: false,
        })
    }

    pub(crate) fn read_run(
        &self,
        key: &DataKey,
        project_id: &str,
        run_id: &str,
        expected_authorization_version: u64,
        expected_history_policy_version: u64,
    ) -> Result<RunContent, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        if !run_dir.exists() {
            return Err(SegmentError::NotFound);
        }
        let _file_guard = self.acquire_lock(&run_dir)?;
        let index = match self.load_index(&run_dir, project_id, run_id)? {
            Some(index) => index,
            None => {
                return Ok(RunContent {
                    events: Vec::new(),
                    index_revision: 0,
                })
            }
        };
        if index.authorization_version != expected_authorization_version {
            return Err(SegmentError::AuthorizationRevoked);
        }
        if index.history_policy_version != expected_history_policy_version {
            return Err(SegmentError::PolicyChanged);
        }
        let mut events = Vec::new();
        for record in &index.segments {
            let path = Self::segment_path(&run_dir, &record.segment_id);
            let envelope = match fs::read(&path) {
                Ok(bytes) => bytes,
                Err(error) if error.kind() == io::ErrorKind::NotFound => {
                    return Err(SegmentError::MissingSegment)
                }
                Err(_) => return Err(io_error()),
            };
            if envelope.len() as u64 > MAX_SEGMENT_BYTES {
                return Err(SegmentError::EnvelopeCorrupt);
            }
            if sha256_hex(&envelope) != record.cipher_digest {
                return Err(SegmentError::DigestMismatch);
            }
            let identity = SegmentIdentity {
                project_id: project_id.to_owned(),
                run_id: run_id.to_owned(),
                segment_id: record.segment_id.clone(),
                first_event_seq: record.first_event_seq,
                last_event_seq: record.last_event_seq,
                authorization_version: record.authorization_version,
                history_policy_version: record.history_policy_version,
                idempotency_id: record.idempotency_id.clone(),
            };
            let opened = open_segment(key, &identity, &envelope)?;
            if sha256_hex(&opened) != record.content_digest {
                return Err(SegmentError::DigestMismatch);
            }
            let decoded = decode_events(&opened)?;
            if decoded.len() as u32 != record.event_count
                || decoded.first().map(|event| event.event_seq) != Some(record.first_event_seq)
                || decoded.last().map(|event| event.event_seq) != Some(record.last_event_seq)
            {
                return Err(SegmentError::DigestMismatch);
            }
            events.extend(decoded);
        }
        Ok(RunContent {
            events,
            index_revision: index.revision,
        })
    }

    pub(crate) fn rotate_versions(
        &self,
        project_id: &str,
        run_id: &str,
        authorization_version: u64,
        history_policy_version: u64,
    ) -> Result<u64, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        self.ensure_run_dirs(&run_dir)?;
        let _file_guard = self.acquire_lock(&run_dir)?;
        let mut index = self
            .load_index(&run_dir, project_id, run_id)?
            .ok_or(SegmentError::NotFound)?;
        if authorization_version <= index.authorization_version
            && history_policy_version <= index.history_policy_version
        {
            return Err(SegmentError::VersionNotAdvanced);
        }
        if authorization_version < index.authorization_version
            || history_policy_version < index.history_policy_version
        {
            return Err(SegmentError::VersionNotAdvanced);
        }
        index.authorization_version = authorization_version;
        index.history_policy_version = history_policy_version;
        index.revision = index.revision.saturating_add(1);
        self.publish_index(&run_dir, &index)?;
        Ok(index.revision)
    }

    pub(crate) fn recover(
        &self,
        key: &DataKey,
        project_id: &str,
        run_id: &str,
    ) -> Result<RecoveryReport, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        if !run_dir.exists() {
            return Err(SegmentError::NotFound);
        }
        let _file_guard = self.acquire_lock(&run_dir)?;
        let mut report = RecoveryReport::default();
        let mut index = match self.load_index(&run_dir, project_id, run_id)? {
            Some(index) => index,
            None => RunIndex::new(project_id, run_id, 1, 1),
        };
        let mut index_dirty = false;
        let mut quarantined = Vec::new();
        let journal_dir = run_dir.join("journal");
        let mut intents = Vec::new();
        if let Ok(entries) = fs::read_dir(&journal_dir) {
            for entry in entries {
                let entry = entry.map_err(|_| io_error())?;
                let path = entry.path();
                if path.extension().and_then(|value| value.to_str()) != Some("json") {
                    continue;
                }
                let bytes = fs::read(&path).map_err(|_| io_error())?;
                let intent: JournalIntent =
                    serde_json::from_slice(&bytes).map_err(|_| SegmentError::JournalCorrupt)?;
                if intent.format_version != INTENT_FORMAT_VERSION
                    || intent.project_id != project_id
                    || intent.run_id != run_id
                    || intent.segment_id.len() != 32
                    || intent.first_event_seq == 0
                    || intent.last_event_seq < intent.first_event_seq
                {
                    return Err(SegmentError::JournalCorrupt);
                }
                intents.push((path, intent));
            }
        }

        // 目录遍历顺序不确定：按起始序号排序后再结算，否则相邻的两段可能被误判成序号缺口。
        intents.sort_by_key(|(_, intent)| intent.first_event_seq);
        for (path, intent) in intents {
            if let Some(record) = index.record(&intent.segment_id) {
                // 索引已提交：残留意图只是没删掉，清掉即可，不重复计数。
                if record.cipher_digest != intent.cipher_digest
                    || record.content_digest != intent.content_digest
                    || record.first_event_seq != intent.first_event_seq
                    || record.last_event_seq != intent.last_event_seq
                {
                    return Err(SegmentError::JournalCorrupt);
                }
                fs::remove_file(&path).map_err(|_| io_error())?;
                report.stale_intents_removed.push(intent.segment_id);
                continue;
            }
            let segment_path = Self::segment_path(&run_dir, &intent.segment_id);
            match fs::read(&segment_path) {
                Ok(envelope) => {
                    let authentic = sha256_hex(&envelope) == intent.cipher_digest
                        && open_segment(key, &intent.identity(), &envelope)
                            .map(|opened| sha256_hex(&opened) == intent.content_digest)
                            .unwrap_or(false);
                    if authentic && intent.first_event_seq == index.next_event_seq {
                        if index.segments.is_empty() && index.revision == 0 {
                            index.authorization_version = intent.authorization_version;
                            index.history_policy_version = intent.history_policy_version;
                        }
                        index.push(intent.record());
                        index_dirty = true;
                        fs::remove_file(&path).map_err(|_| io_error())?;
                        report.rolled_forward.push(intent.segment_id);
                    } else {
                        let bytes = envelope.len() as u64;
                        self.quarantine(&run_dir, &intent.segment_id, &segment_path)?;
                        quarantined.push(QuarantineEntry {
                            segment_id: intent.segment_id.clone(),
                            bytes,
                            reason: if authentic {
                                "sequence_conflict"
                            } else {
                                "authentication_failed"
                            },
                        });
                        fs::remove_file(&path).map_err(|_| io_error())?;
                    }
                }
                Err(error) if error.kind() == io::ErrorKind::NotFound => {
                    // 意图之后什么都没发布：回滚就是删掉这条意图。
                    fs::remove_file(&path).map_err(|_| io_error())?;
                    report.stale_intents_removed.push(intent.segment_id);
                }
                Err(_) => return Err(io_error()),
            }
        }

        if index_dirty {
            self.publish_index(&run_dir, &index)?;
        }

        // 扫未引用段。三种来源必须分开处理，不能一律隔离：
        //   1. 墓碑已落地、文件还在（删除提交后清理中断）→ 删文件，这是**完成**删除，不是隔离；
        //   2. 真的没有归属的孤儿（例如写段后索引提交前被打断且意图也丢了）→ 隔离并报告；
        //   3. 索引还在引用 → 跳过，交给下面的问题清单核对。
        let segments_dir = run_dir.join("segments");
        if let Ok(entries) = fs::read_dir(&segments_dir) {
            for entry in entries {
                let entry = entry.map_err(|_| io_error())?;
                let path = entry.path();
                if path.extension().and_then(|value| value.to_str()) != Some("seg") {
                    continue;
                }
                let segment_id = path
                    .file_stem()
                    .and_then(|value| value.to_str())
                    .ok_or(SegmentError::InvalidIdentity)?
                    .to_owned();
                if index.record(&segment_id).is_some() {
                    continue;
                }
                let bytes = fs::metadata(&path).map(|meta| meta.len()).unwrap_or(0);
                if index.is_deleted(&segment_id) {
                    fs::remove_file(&path).map_err(|_| io_error())?;
                    report.delete_cleanup_completed.push(segment_id);
                    continue;
                }
                self.quarantine(&run_dir, &segment_id, &path)?;
                quarantined.push(QuarantineEntry {
                    segment_id,
                    bytes,
                    reason: "unreferenced_orphan",
                });
            }
        }

        for record in &index.segments {
            let path = Self::segment_path(&run_dir, &record.segment_id);
            match fs::metadata(&path) {
                Ok(metadata) if metadata.is_file() => {}
                Ok(_) => report.problems.push(format!(
                    "segment {} is not a regular file",
                    record.segment_id
                )),
                Err(error) if error.kind() == io::ErrorKind::NotFound => {
                    report.problems.push(format!(
                        "segment {} is referenced by the index but missing",
                        record.segment_id
                    ));
                }
                Err(_) => report
                    .problems
                    .push(format!("segment {} cannot be inspected", record.segment_id)),
            }
        }

        report.quarantined = quarantined;
        report.committed_segments = index.segments.len();
        report.index_revision = index.revision;
        Ok(report)
    }

    fn quarantine(
        &self,
        run_dir: &Path,
        segment_id: &str,
        source: &Path,
    ) -> Result<PathBuf, SegmentError> {
        let quarantine_dir = run_dir.join("quarantine");
        fs::create_dir_all(&quarantine_dir).map_err(|_| io_error())?;
        for attempt in 0..32u32 {
            let name = if attempt == 0 {
                format!("{segment_id}.seg")
            } else {
                format!("{segment_id}-{attempt}.seg")
            };
            let target = quarantine_dir.join(name);
            if target.exists() {
                continue;
            }
            match fs::rename(source, &target) {
                Ok(()) => return Ok(target),
                Err(_) if target.exists() => continue,
                Err(_) => return Err(io_error()),
            }
        }
        Err(io_error())
    }

    pub(crate) fn backup_manifest(
        &self,
        project_id: &str,
        run_id: &str,
    ) -> Result<BackupManifest, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        let _file_guard = self.acquire_lock(&run_dir)?;
        let index = self
            .load_index(&run_dir, project_id, run_id)?
            .ok_or(SegmentError::NotFound)?;
        let index_bytes = fs::read(Self::index_path(&run_dir)).map_err(|_| io_error())?;
        let entries = index
            .segments
            .iter()
            .map(|record| BackupEntry {
                segment_id: record.segment_id.clone(),
                first_event_seq: record.first_event_seq,
                last_event_seq: record.last_event_seq,
                authorization_version: record.authorization_version,
                history_policy_version: record.history_policy_version,
                cipher_bytes: record.cipher_bytes,
                cipher_digest: record.cipher_digest.clone(),
                content_digest: record.content_digest.clone(),
            })
            .collect();
        Ok(BackupManifest {
            project_id: project_id.to_owned(),
            run_id: run_id.to_owned(),
            index_revision: index.revision,
            index_digest: sha256_hex(&index_bytes),
            entries,
            total_cipher_bytes: index.total_cipher_bytes,
        })
    }

    /// 解密每段并按目标统计覆盖。预览与执行共用同一套判据，避免「预览说能删、执行删了别的」。
    fn scan_delete(
        &self,
        key: &DataKey,
        run_dir: &Path,
        project_id: &str,
        run_id: &str,
        index: &RunIndex,
        targets: &[DeleteTarget],
    ) -> Result<(Vec<SegmentCoverage>, Vec<SegmentCoverage>), SegmentError> {
        let mut removable = Vec::new();
        let mut retained = Vec::new();
        for record in &index.segments {
            let path = Self::segment_path(run_dir, &record.segment_id);
            let envelope = fs::read(&path).map_err(|_| io_error())?;
            if sha256_hex(&envelope) != record.cipher_digest {
                return Err(SegmentError::DigestMismatch);
            }
            let identity = SegmentIdentity {
                project_id: project_id.to_owned(),
                run_id: run_id.to_owned(),
                segment_id: record.segment_id.clone(),
                first_event_seq: record.first_event_seq,
                last_event_seq: record.last_event_seq,
                authorization_version: record.authorization_version,
                history_policy_version: record.history_policy_version,
                idempotency_id: record.idempotency_id.clone(),
            };
            let opened = open_segment(key, &identity, &envelope)?;
            let decoded = decode_events(&opened)?;
            let matched = decoded
                .iter()
                .filter(|event| {
                    targets.iter().any(|target| match target {
                        DeleteTarget::Artifact(artifact) => &event.artifact_id == artifact,
                        DeleteTarget::Event(event_id) => &event.event_id == event_id,
                    })
                })
                .count() as u32;
            if matched == 0 {
                continue;
            }
            let coverage = SegmentCoverage {
                segment_id: record.segment_id.clone(),
                event_count: record.event_count,
                matched_events: matched,
                cipher_bytes: record.cipher_bytes,
            };
            if matched == record.event_count {
                removable.push(coverage);
            } else {
                // 物理段不可变：部分覆盖只能整段保留，绝不重写已有密文。
                retained.push(coverage);
            }
        }
        Ok((removable, retained))
    }

    pub(crate) fn plan_delete(
        &self,
        key: &DataKey,
        project_id: &str,
        run_id: &str,
        targets: &[DeleteTarget],
    ) -> Result<DeletePlan, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        let _file_guard = self.acquire_lock(&run_dir)?;
        let index = self
            .load_index(&run_dir, project_id, run_id)?
            .ok_or(SegmentError::NotFound)?;
        if targets.is_empty() {
            return Err(SegmentError::InvalidIdentity);
        }
        let (removable, retained) =
            self.scan_delete(key, &run_dir, project_id, run_id, &index, targets)?;
        let removable_events = removable
            .iter()
            .map(|coverage| u64::from(coverage.matched_events))
            .sum();
        let retained_events = retained
            .iter()
            .map(|coverage| u64::from(coverage.matched_events))
            .sum();
        let removable_bytes = removable.iter().map(|coverage| coverage.cipher_bytes).sum();
        Ok(DeletePlan {
            project_id: project_id.to_owned(),
            run_id: run_id.to_owned(),
            removable_segments: removable,
            retained_segments: retained,
            removable_events,
            retained_events,
            removable_cipher_bytes: removable_bytes,
            executed: false,
        })
    }

    /// 执行精确删除：索引写墓碑是**提交点**，删文件是可重试的清理。
    ///
    /// 顺序刻意如此：先把段从 `segments` 移到 `deleted_segments` 并原子发布索引，
    /// 再删密文文件。这样任何时点崩溃都只有两种结局——墓碑没落地（什么都没删），
    /// 或墓碑已落地而文件还在（`recover` 会把它清掉）。绝不会出现「文件没了、
    /// 索引还说它在」这种读取必然失败的状态，也绝不会把删除报成成功却没删。
    pub(crate) fn execute_delete(
        &self,
        key: &DataKey,
        project_id: &str,
        run_id: &str,
        targets: &[DeleteTarget],
    ) -> Result<DeleteReceipt, SegmentError> {
        self.execute_delete_inner(key, project_id, run_id, targets, None)
    }

    fn execute_delete_inner(
        &self,
        key: &DataKey,
        project_id: &str,
        run_id: &str,
        targets: &[DeleteTarget],
        failpoint: Option<Failpoint>,
    ) -> Result<DeleteReceipt, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        let _file_guard = self.acquire_lock(&run_dir)?;
        let mut index = self
            .load_index(&run_dir, project_id, run_id)?
            .ok_or(SegmentError::NotFound)?;
        if targets.is_empty() {
            return Err(SegmentError::InvalidIdentity);
        }
        let (removable, retained) =
            self.scan_delete(key, &run_dir, project_id, run_id, &index, targets)?;
        let deleted_events = removable
            .iter()
            .map(|coverage| u64::from(coverage.matched_events))
            .sum();
        let retained_events = retained
            .iter()
            .map(|coverage| u64::from(coverage.matched_events))
            .sum();
        let reclaimed_cipher_bytes = removable.iter().map(|coverage| coverage.cipher_bytes).sum();

        if removable.is_empty() {
            // 没有整段可删时不写索引：部分覆盖的段只能保留，报成功等于骗调用方。
            return Ok(DeleteReceipt {
                project_id: project_id.to_owned(),
                run_id: run_id.to_owned(),
                deleted_segments: Vec::new(),
                retained_segments: retained,
                deleted_events: 0,
                retained_events,
                reclaimed_cipher_bytes: 0,
                index_revision: index.revision,
            });
        }

        let mut tombstones = Vec::new();
        for coverage in &removable {
            let record = index
                .record(&coverage.segment_id)
                .cloned()
                .ok_or(SegmentError::IndexCorrupt)?;
            tombstones.push(record);
        }
        index.segments.retain(|record| {
            !tombstones
                .iter()
                .any(|tombstone| tombstone.segment_id == record.segment_id)
        });
        for tombstone in tombstones {
            index.event_count = index
                .event_count
                .saturating_sub(u64::from(tombstone.event_count));
            index.deleted_event_count = index
                .deleted_event_count
                .saturating_add(u64::from(tombstone.event_count));
            index.total_logical_bytes = index
                .total_logical_bytes
                .saturating_sub(tombstone.logical_bytes);
            index.total_cipher_bytes = index
                .total_cipher_bytes
                .saturating_sub(tombstone.cipher_bytes);
            index.deleted_cipher_bytes = index
                .deleted_cipher_bytes
                .saturating_add(tombstone.cipher_bytes);
            index.deleted_segments.push(tombstone);
        }
        index
            .deleted_segments
            .sort_by_key(|record| record.first_event_seq);
        index.segment_count = index.segments.len() as u32;
        index.revision = index.revision.saturating_add(1);

        // 提交点：墓碑原子落地。此后即使删文件失败，状态也是可恢复的。
        // 崩溃点刻意放在提交点**之前**：正确顺序下此刻密文文件都还在，
        // 因此中断后读取仍然完整；若有人把删文件挪到提交之前，这里就会
        // 抓到「文件已删、索引还引用」的不可恢复状态。
        if failpoint == Some(Failpoint::BeforeDeleteCommit) {
            return Err(SegmentError::Interrupted);
        }
        self.publish_index(&run_dir, &index)?;

        let mut deleted = Vec::new();
        for coverage in removable {
            let path = Self::segment_path(&run_dir, &coverage.segment_id);
            match fs::remove_file(&path) {
                Ok(()) => deleted.push(coverage),
                Err(error) if error.kind() == io::ErrorKind::NotFound => deleted.push(coverage),
                Err(_) => {
                    // 墓碑已提交但文件没删掉：不能报成功，交给 recover 重试。
                    return Err(SegmentError::DeleteIncomplete);
                }
            }
        }
        Ok(DeleteReceipt {
            project_id: project_id.to_owned(),
            run_id: run_id.to_owned(),
            deleted_segments: deleted,
            retained_segments: retained,
            deleted_events,
            retained_events,
            reclaimed_cipher_bytes,
            index_revision: index.revision,
        })
    }

    /// 导出一份**整包**加密备份：清单 + 全部已提交密文段 + 索引原文。
    ///
    /// 与 `backup_manifest` 的区别：清单只说「有哪些段」，这里把字节也取出来，
    /// 供上层用当次口令封装成一个文件。导出**只读**：不移动、不改写任何段。
    pub(crate) fn export_package(
        &self,
        project_id: &str,
        run_id: &str,
    ) -> Result<BackupPackage, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        let run_dir = self.run_dir(project_id, run_id)?;
        let _file_guard = self.acquire_lock(&run_dir)?;
        let index = self
            .load_index(&run_dir, project_id, run_id)?
            .ok_or(SegmentError::NotFound)?;
        let index_bytes = fs::read(Self::index_path(&run_dir)).map_err(|_| io_error())?;
        let mut segments = Vec::with_capacity(index.segments.len());
        for record in &index.segments {
            let path = Self::segment_path(&run_dir, &record.segment_id);
            let envelope = match fs::read(&path) {
                Ok(bytes) => bytes,
                Err(error) if error.kind() == io::ErrorKind::NotFound => {
                    return Err(SegmentError::MissingSegment)
                }
                Err(_) => return Err(io_error()),
            };
            // 导出前先自证：摘要不符就拒绝，绝不把已经损坏的段封进备份。
            if sha256_hex(&envelope) != record.cipher_digest {
                return Err(SegmentError::DigestMismatch);
            }
            segments.push(BackupSegment {
                segment_id: record.segment_id.clone(),
                envelope,
            });
        }
        Ok(BackupPackage {
            project_id: project_id.to_owned(),
            run_id: run_id.to_owned(),
            index_revision: index.revision,
            index_digest: sha256_hex(&index_bytes),
            index_bytes,
            segments,
        })
    }

    /// 把整包导入到一个**新的**运行目录。
    ///
    /// 三条硬规矩（ADR 0041 第 7 条）：
    /// 1. **先全量校验、后写入**：清单/摘要/索引自检全部通过才动磁盘；
    /// 2. **全有或全无**：写入阶段任一步失败，把本次新建的文件全部删掉；
    /// 3. **不覆盖已有运行**：目标已存在就拒绝，导入不是合并。
    pub(crate) fn import_package(
        &self,
        package: &BackupPackage,
    ) -> Result<ImportReceipt, SegmentError> {
        self.import_package_inner(package, None)
    }

    fn import_package_inner(
        &self,
        package: &BackupPackage,
        fail_after: Option<usize>,
    ) -> Result<ImportReceipt, SegmentError> {
        let _process_guard = self.gate.lock().map_err(|_| io_error())?;
        if !valid_project_id(&package.project_id) || !valid_run_id(&package.run_id) {
            return Err(SegmentError::InvalidIdentity);
        }
        // ---- 阶段一：全量校验，不碰磁盘 ----
        if sha256_hex(&package.index_bytes) != package.index_digest {
            return Err(SegmentError::DigestMismatch);
        }
        let index: RunIndex =
            serde_json::from_slice(&package.index_bytes).map_err(|_| SegmentError::IndexCorrupt)?;
        index.validate(&package.project_id, &package.run_id)?;
        if index.revision != package.index_revision {
            return Err(SegmentError::IndexCorrupt);
        }
        if index.segments.len() != package.segments.len() {
            return Err(SegmentError::BackupIncomplete);
        }
        for record in &index.segments {
            let entry = package
                .segments
                .iter()
                .find(|entry| entry.segment_id == record.segment_id)
                .ok_or(SegmentError::BackupIncomplete)?;
            if entry.envelope.len() as u64 != record.cipher_bytes
                || sha256_hex(&entry.envelope) != record.cipher_digest
            {
                return Err(SegmentError::DigestMismatch);
            }
        }

        // ---- 阶段二：写入，失败即整体回滚 ----
        let run_dir = self.run_dir(&package.project_id, &package.run_id)?;
        if run_dir.exists() {
            // 导入不是合并：已有运行目录一律拒绝，避免把两段历史搅在一起。
            return Err(SegmentError::TargetExists);
        }
        self.ensure_run_dirs(&run_dir)?;
        let result = self.write_package_inner(&run_dir, &index, package, fail_after);
        if result.is_err() {
            // 全有或全无：清掉本次新建的整个运行目录。
            let _ = fs::remove_dir_all(&run_dir);
            return result.map(|_| unreachable!());
        }
        Ok(ImportReceipt {
            project_id: package.project_id.clone(),
            run_id: package.run_id.clone(),
            index_revision: index.revision,
            segment_count: index.segments.len(),
            event_count: index.event_count,
            deleted_segment_count: index.deleted_segments.len(),
            cipher_bytes: index.total_cipher_bytes,
        })
    }

    fn write_package(
        &self,
        run_dir: &Path,
        index: &RunIndex,
        package: &BackupPackage,
    ) -> Result<(), SegmentError> {
        self.write_package_inner(run_dir, index, package, None)
    }

    /// 把整包序列化成可落盘字节（**尚未加密**）。
    ///
    /// 布局：`AIHP` + 版本 u32 + 清单长度 u32 + 清单 JSON + 段区。段区按清单顺序紧密排列，
    /// 每段长度取自清单的 `cipher_bytes`，因此不需要额外的偏移表。
    pub(crate) fn encode_package(package: &BackupPackage) -> Result<Vec<u8>, SegmentError> {
        let manifest = PackageManifest {
            format_version: PACKAGE_FORMAT_VERSION,
            project_id: package.project_id.clone(),
            run_id: package.run_id.clone(),
            index_revision: package.index_revision,
            index_digest: package.index_digest.clone(),
            index_bytes: package.index_bytes.clone(),
            segments: package
                .segments
                .iter()
                .map(|entry| PackageSegmentEntry {
                    segment_id: entry.segment_id.clone(),
                    cipher_bytes: entry.envelope.len() as u64,
                    cipher_digest: sha256_hex(&entry.envelope),
                })
                .collect(),
        };
        let manifest_bytes = serde_json::to_vec(&manifest).map_err(|_| SegmentError::Internal)?;
        let mut out = Vec::with_capacity(
            4 + 4
                + 4
                + manifest_bytes.len()
                + package
                    .segments
                    .iter()
                    .map(|entry| entry.envelope.len())
                    .sum::<usize>(),
        );
        out.extend_from_slice(PACKAGE_MAGIC);
        out.extend_from_slice(&PACKAGE_FORMAT_VERSION.to_be_bytes());
        out.extend_from_slice(&(manifest_bytes.len() as u32).to_be_bytes());
        out.extend_from_slice(&manifest_bytes);
        for entry in &package.segments {
            out.extend_from_slice(&entry.envelope);
        }
        Ok(out)
    }

    /// 把落盘字节解析回整包。**只解析结构，不做信任判断**：
    /// 摘要与自检留给 `import_package`，这样「格式不对」与「内容被改」能分开报。
    pub(crate) fn decode_package(bytes: &[u8]) -> Result<BackupPackage, SegmentError> {
        if bytes.len() < 12 {
            return Err(SegmentError::PackageTruncated);
        }
        if &bytes[..4] != PACKAGE_MAGIC {
            return Err(SegmentError::UnknownPackageFormat);
        }
        let version = u32::from_be_bytes(
            bytes[4..8]
                .try_into()
                .map_err(|_| SegmentError::PackageTruncated)?,
        );
        if version != PACKAGE_FORMAT_VERSION {
            // 未来版本一律拒绝：不认识的结构不能猜着读。
            return Err(SegmentError::UnknownPackageFormat);
        }
        let manifest_len = u32::from_be_bytes(
            bytes[8..12]
                .try_into()
                .map_err(|_| SegmentError::PackageTruncated)?,
        ) as usize;
        let manifest_end = 12usize
            .checked_add(manifest_len)
            .ok_or(SegmentError::PackageTruncated)?;
        if manifest_end > bytes.len() {
            return Err(SegmentError::PackageTruncated);
        }
        let manifest: PackageManifest = serde_json::from_slice(&bytes[12..manifest_end])
            .map_err(|_| SegmentError::UnknownPackageFormat)?;
        if manifest.format_version != PACKAGE_FORMAT_VERSION {
            return Err(SegmentError::UnknownPackageFormat);
        }
        let mut offset = manifest_end;
        let mut segments = Vec::with_capacity(manifest.segments.len());
        for entry in &manifest.segments {
            let len =
                usize::try_from(entry.cipher_bytes).map_err(|_| SegmentError::PackageTruncated)?;
            let end = offset
                .checked_add(len)
                .ok_or(SegmentError::PackageTruncated)?;
            if end > bytes.len() {
                return Err(SegmentError::PackageTruncated);
            }
            let envelope = bytes[offset..end].to_vec();
            if sha256_hex(&envelope) != entry.cipher_digest {
                // 结构能解析但字节对不上：这是「被改过」，不是「格式不对」。
                return Err(SegmentError::DigestMismatch);
            }
            segments.push(BackupSegment {
                segment_id: entry.segment_id.clone(),
                envelope,
            });
            offset = end;
        }
        if offset != bytes.len() {
            // 段区之后还有多余字节：要么是拼接了别的文件，要么是被截断后补了尾巴。
            return Err(SegmentError::PackageTruncated);
        }
        Ok(BackupPackage {
            project_id: manifest.project_id,
            run_id: manifest.run_id,
            index_revision: manifest.index_revision,
            index_digest: manifest.index_digest,
            index_bytes: manifest.index_bytes,
            segments,
        })
    }
    /// 用当次口令把整包封成可落盘文件：`backup_crypt` 负责口令→密钥→AEAD，
    /// 本层负责「先有合法整包字节」。口令不落盘、不进日志。
    pub(crate) fn seal_package(
        package: &BackupPackage,
        passphrase: &str,
    ) -> Result<Vec<u8>, SegmentError> {
        if passphrase.is_empty() {
            return Err(SegmentError::InvalidIdentity);
        }
        let bytes = Self::encode_package(package)?;
        crate::backup_crypt::encrypt(&bytes, passphrase)
            .map_err(|_| SegmentError::PackageSealFailed)
    }

    /// 解开口令封装的整包。**顺序刻意如此**：先解 AEAD，再解整包格式。
    ///
    /// 这样「口令错」与「格式不对」不会互相冒充——但反过来也要注意：
    /// 口令错时 AEAD 先失败，所以**外层口令错**不会走到格式判断。
    /// 真正的「未知格式」只会在口令正确但内容不是本应用整包时出现。
    pub(crate) fn open_package(
        container: &[u8],
        passphrase: &str,
    ) -> Result<BackupPackage, SegmentError> {
        let bytes =
            crate::backup_crypt::decrypt(container, passphrase).map_err(|error| match error {
                crate::backup_crypt::BackupError::NotABackup
                | crate::backup_crypt::BackupError::Truncated => SegmentError::UnknownPackageFormat,
                crate::backup_crypt::BackupError::DecryptFailed => SegmentError::WrongPassphrase,
                crate::backup_crypt::BackupError::Internal => SegmentError::Internal,
            })?;
        Self::decode_package(&bytes)
    }
    fn write_package_inner(
        &self,
        run_dir: &Path,
        index: &RunIndex,
        package: &BackupPackage,
        fail_after: Option<usize>,
    ) -> Result<(), SegmentError> {
        let _file_guard = self.acquire_lock(run_dir)?;
        for (position, entry) in package.segments.iter().enumerate() {
            // 测试注入：模拟「写到一半磁盘/进程出问题」，用来证明回滚真的清干净。
            if fail_after == Some(position) {
                return Err(SegmentError::Io);
            }
            let path = Self::segment_path(run_dir, &entry.segment_id);
            atomic_create_validated(&path, &entry.envelope, |staged| {
                let staged_bytes = fs::read(staged)?;
                if staged_bytes != entry.envelope {
                    return Err(io::Error::new(
                        io::ErrorKind::InvalidData,
                        "segment re-read mismatch",
                    ));
                }
                Ok(())
            })
            .map_err(|_| io_error())?;
        }
        // 索引最后落地：它是提交权威，所以段必须全部就位之后才写它。
        let expected = index.clone();
        let project_id = index.project_id.clone();
        let run_id = index.run_id.clone();
        atomic_create_validated(
            &Self::index_path(run_dir),
            &package.index_bytes,
            move |staged| {
                let staged_bytes = fs::read(staged)?;
                let parsed: RunIndex = serde_json::from_slice(&staged_bytes)
                    .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "index unreadable"))?;
                if parsed != expected {
                    return Err(io::Error::new(
                        io::ErrorKind::InvalidData,
                        "index re-read mismatch",
                    ));
                }
                parsed
                    .validate(&project_id, &run_id)
                    .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "index self-check"))
            },
        )
        .map_err(|_| io_error())?;
        Ok(())
    }
}

/// 进程级闸门表：同一根目录共用一把锁。
///
/// 同一存储根可能被多个 `SegmentStore` 实例打开（不同组件、不同生命周期）。
/// 实例级锁会让两个实例各读各的 `next_event_seq`，分配出**重叠**的序号。
///
/// 注意：这不是唯一防线——运行目录里的 `lock` 文件用 `try_lock` 提供跨实例互斥，
/// 已足够让并发追加串行化。共享闸门是**第二层**：它把同一根目录下的所有操作
/// （含读取与备份）收进同一把锁，避免出现「一个实例在写、另一个实例在读中间态」
/// 这类只在同进程内才可能发生的窗口。去掉它不会让并发追加失败，
/// 但会让同进程的读写交错更难推理。
///
/// 键用根目录的绝对路径字符串，避免同一目录的不同写法拿到不同的锁。
fn process_gate(root: &Path) -> Result<Arc<Mutex<()>>, SegmentError> {
    static GATES: OnceLock<Mutex<HashMap<String, Arc<Mutex<()>>>>> = OnceLock::new();
    let table = GATES.get_or_init(|| Mutex::new(HashMap::new()));
    let key = fs::canonicalize(root)
        .unwrap_or_else(|_| root.to_path_buf())
        .to_string_lossy()
        .into_owned();
    let mut table = table.lock().map_err(|_| io_error())?;
    if let Some(gate) = table.get(&key) {
        return Ok(gate.clone());
    }
    let gate = Arc::new(Mutex::new(()));
    table.insert(key, gate.clone());
    Ok(gate)
}
fn valid_project_id(project_id: &str) -> bool {
    uuid::Uuid::parse_str(project_id).is_ok_and(|uuid| uuid.to_string() == project_id)
}

fn valid_run_id(run_id: &str) -> bool {
    !run_id.is_empty()
        && run_id.len() <= 128
        && run_id
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-' || byte == b'_')
}

fn validate_idempotency(idempotency_id: &str) -> Result<(), SegmentError> {
    if idempotency_id.is_empty()
        || idempotency_id.len() > MAX_ID_BYTES
        || idempotency_id.bytes().any(|byte| byte == 0)
    {
        return Err(SegmentError::InvalidIdentity);
    }
    Ok(())
}

/// 把可能超大的事件正文切成若干片。
///
/// 规则刻意简单且**确定**：按固定片大小顺序切，最后一片可能更短。
/// 不引入内容感知的切分（例如按行或按 JSON 边界），因为那会让「同一份正文
/// 切出同样的片」这件事依赖正文结构，重放时更容易对不上。
///
/// 片不是独立事件：它们共享同一个 `event_id` 与 `artifact_id`，
/// 用 `shard_index` / `shard_count` 标记自己在这次切分里的位置。
pub(crate) fn plan_shards(payload_len: usize) -> Result<ShardPlan, SegmentError> {
    if payload_len == 0 {
        return Err(SegmentError::InvalidIdentity);
    }
    let shard_bytes = payload_len.min(MAX_SHARD_BYTES);
    let shard_count = payload_len.div_ceil(shard_bytes) as u32;
    if shard_count == 0 || shard_count > MAX_SHARDS_PER_EVENT {
        // 片数超限是**容量问题**，不是身份问题：调用方需要知道是太大了。
        return Err(SegmentError::ShardLimitExceeded);
    }
    Ok(ShardPlan {
        shard_count,
        shard_bytes,
        first_event_seq: 0,
    })
}

/// 把一条大事件拆成若干片事件。
///
/// `first_event_seq` 是**第一片的全局序号**；后续片的序号依次递增，
/// 因为分片是独立事件，各占一个序号位（ADR 0042：序号在运行内单调连续）。
/// 全部片共享同一个 `event_id` 与 `artifact_id`，靠 `shard_index` /
/// `shard_count` 归位。
pub(crate) fn split_event(
    event: &HistoryEvent,
    first_event_seq: u64,
) -> Result<Vec<HistoryEvent>, SegmentError> {
    let plan = plan_shards(event.payload.len())?;
    if plan.shard_count == 1 {
        // 未超限：原样保留，但把分片标记归一为 (0, 1)。
        let mut only = event.clone();
        only.shard_index = 0;
        only.shard_count = 1;
        only.event_seq = first_event_seq;
        return Ok(vec![only]);
    }
    let mut shards = Vec::with_capacity(plan.shard_count as usize);
    for index in 0..plan.shard_count {
        let start = index as usize * plan.shard_bytes;
        let end = (start + plan.shard_bytes).min(event.payload.len());
        shards.push(HistoryEvent {
            event_seq: first_event_seq
                .checked_add(u64::from(index))
                .ok_or(SegmentError::SequenceConflict)?,
            event_id: event.event_id.clone(),
            artifact_id: event.artifact_id.clone(),
            content_version: event.content_version,
            shard_index: index,
            shard_count: plan.shard_count,
            payload: event.payload[start..end].to_vec(),
        });
    }
    Ok(shards)
}

/// 校验一段里的分片是**完整**的：同一 `event_id` 的所有片必须齐全。
///
/// 缺片是最危险的状态——正文被截掉一半却看不出来。因此这里要求：
/// 1. 每个 `(event_id, shard_count)` 分组里，`shard_index` 必须恰好覆盖 `0..count`；
/// 2. 同一分组的片必须**相邻**（不能被别的事件插在中间）；
/// 3. 同一分组的 `artifact_id` 与 `content_version` 必须一致。
///
/// 任何一条不满足都按 `EnvelopeCorrupt` 失败关闭——宁可整段不可读，
/// 也不能返回一段「看起来完整、其实少了一半」的正文。
fn validate_shards(events: &[HistoryEvent]) -> Result<(), SegmentError> {
    let mut index = 0usize;
    while index < events.len() {
        let head = &events[index];
        let count = head.shard_count;
        let mut cursor = index;
        let mut expected = 0u32;
        while cursor < events.len() {
            let event = &events[cursor];
            if event.event_id != head.event_id {
                break;
            }
            if event.shard_count != count
                || event.shard_index != expected
                || event.artifact_id != head.artifact_id
                || event.content_version != head.content_version
            {
                return Err(SegmentError::EnvelopeCorrupt);
            }
            expected += 1;
            cursor += 1;
        }
        if expected != count {
            // 片数不足：正文被截掉了一部分。
            return Err(SegmentError::EnvelopeCorrupt);
        }
        index = cursor;
    }
    Ok(())
}
fn validate_events(events: &[HistoryEvent]) -> Result<(), SegmentError> {
    if events.is_empty() || events.len() > MAX_EVENTS_PER_SEGMENT {
        return Err(SegmentError::InvalidIdentity);
    }
    for (position, event) in events.iter().enumerate() {
        if event.event_seq == 0
            || event.event_id.is_empty()
            || event.event_id.len() > MAX_ID_BYTES
            || event.artifact_id.is_empty()
            || event.artifact_id.len() > MAX_ID_BYTES
            || event.content_version == 0
            || event.payload.len() > MAX_PAYLOAD_BYTES
            || event.shard_count == 0
            || event.shard_index >= event.shard_count
        {
            return Err(SegmentError::InvalidIdentity);
        }
        if position > 0 && events[position - 1].event_seq.saturating_add(1) != event.event_seq {
            return Err(SegmentError::SequenceConflict);
        }
    }
    // 分片完整性放在**最后**：先判单条字段的合法性（身份问题），
    // 再判分组是否齐全（内容问题）。两类错误的含义不同，调用方需要区分。
    validate_shards(events)?;
    Ok(())
}

fn random_segment_id() -> Result<String, SegmentError> {
    let mut bytes = [0u8; 16];
    SystemRandom::new()
        .fill(&mut bytes)
        .map_err(|_| SegmentError::Internal)?;
    let mut id = String::with_capacity(32);
    for byte in bytes {
        id.push_str(&format!("{byte:02x}"));
    }
    Ok(id)
}

fn sha256_hex(bytes: &[u8]) -> String {
    let digest = Sha256::digest(bytes);
    let mut hex = String::with_capacity(64);
    for byte in digest {
        hex.push_str(&format!("{byte:02x}"));
    }
    hex
}

fn segment_aad(identity: &SegmentIdentity) -> Result<Vec<u8>, SegmentError> {
    let fields = [
        identity.project_id.as_bytes(),
        identity.run_id.as_bytes(),
        identity.segment_id.as_bytes(),
        identity.idempotency_id.as_bytes(),
    ];
    if fields
        .iter()
        .any(|field| field.is_empty() || field.len() > MAX_ID_BYTES)
        || identity.first_event_seq == 0
        || identity.last_event_seq < identity.first_event_seq
        || identity.authorization_version == 0
        || identity.history_policy_version == 0
    {
        return Err(SegmentError::InvalidIdentity);
    }
    let mut aad = Vec::with_capacity(64);
    aad.extend_from_slice(SEGMENT_MAGIC);
    aad.push(SEGMENT_FORMAT_VERSION);
    for field in fields {
        aad.extend_from_slice(&(field.len() as u32).to_be_bytes());
        aad.extend_from_slice(field);
    }
    aad.extend_from_slice(&identity.first_event_seq.to_be_bytes());
    aad.extend_from_slice(&identity.last_event_seq.to_be_bytes());
    aad.extend_from_slice(&identity.authorization_version.to_be_bytes());
    aad.extend_from_slice(&identity.history_policy_version.to_be_bytes());
    Ok(aad)
}

fn seal_segment(
    key: &DataKey,
    identity: &SegmentIdentity,
    plaintext: &[u8],
) -> Result<Vec<u8>, SegmentError> {
    let aad = segment_aad(identity)?;
    let mut nonce_bytes = [0u8; NONCE_LEN];
    SystemRandom::new()
        .fill(&mut nonce_bytes)
        .map_err(|_| SegmentError::Internal)?;
    let unbound =
        UnboundKey::new(&AES_256_GCM, key.as_bytes()).map_err(|_| SegmentError::Internal)?;
    let sealing = LessSafeKey::new(unbound);
    let nonce = Nonce::assume_unique_for_key(nonce_bytes);
    let mut envelope = Vec::with_capacity(SEGMENT_HEADER_LEN + plaintext.len() + SEGMENT_TAG_LEN);
    envelope.extend_from_slice(SEGMENT_MAGIC);
    envelope.push(SEGMENT_FORMAT_VERSION);
    envelope.extend_from_slice(&nonce_bytes);
    envelope.extend_from_slice(plaintext);
    let tag = sealing
        .seal_in_place_separate_tag(
            nonce,
            Aad::from(aad.as_slice()),
            &mut envelope[SEGMENT_HEADER_LEN..],
        )
        .map_err(|_| SegmentError::Internal)?;
    envelope.extend_from_slice(tag.as_ref());
    Ok(envelope)
}

fn open_segment(
    key: &DataKey,
    identity: &SegmentIdentity,
    envelope: &[u8],
) -> Result<Zeroizing<Vec<u8>>, SegmentError> {
    if envelope.len() < SEGMENT_MAGIC.len() {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    if &envelope[..SEGMENT_MAGIC.len()] != SEGMENT_MAGIC {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    if envelope.len() < SEGMENT_HEADER_LEN + SEGMENT_TAG_LEN {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    if envelope[SEGMENT_MAGIC.len()] != SEGMENT_FORMAT_VERSION {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    let aad = segment_aad(identity)?;
    let nonce_bytes: [u8; NONCE_LEN] = envelope[SEGMENT_MAGIC.len() + 1..SEGMENT_HEADER_LEN]
        .try_into()
        .map_err(|_| SegmentError::EnvelopeCorrupt)?;
    let unbound =
        UnboundKey::new(&AES_256_GCM, key.as_bytes()).map_err(|_| SegmentError::Internal)?;
    let opening = LessSafeKey::new(unbound);
    let mut buffer = Zeroizing::new(envelope.to_vec());
    let plaintext_len = {
        let plaintext = opening
            .open_in_place(
                Nonce::assume_unique_for_key(nonce_bytes),
                Aad::from(aad.as_slice()),
                &mut buffer[SEGMENT_HEADER_LEN..],
            )
            .map_err(|_| SegmentError::EnvelopeCorrupt)?;
        plaintext.len()
    };
    buffer.drain(..SEGMENT_HEADER_LEN);
    buffer.truncate(plaintext_len);
    Ok(buffer)
}

fn encode_events(events: &[HistoryEvent]) -> Result<Vec<u8>, SegmentError> {
    let mut frame = Vec::new();
    frame.extend_from_slice(FRAME_MAGIC);
    frame.push(FRAME_FORMAT_VERSION);
    frame.extend_from_slice(&(events.len() as u32).to_be_bytes());
    for event in events {
        frame.extend_from_slice(&event.event_seq.to_be_bytes());
        push_field(&mut frame, event.event_id.as_bytes())?;
        push_field(&mut frame, event.artifact_id.as_bytes())?;
        frame.extend_from_slice(&event.content_version.to_be_bytes());
        frame.extend_from_slice(&event.shard_index.to_be_bytes());
        frame.extend_from_slice(&event.shard_count.to_be_bytes());
        push_field(&mut frame, &event.payload)?;
    }
    if frame.len() > MAX_FRAME_BYTES {
        return Err(SegmentError::CapacityExceeded);
    }
    Ok(frame)
}

fn push_field(frame: &mut Vec<u8>, bytes: &[u8]) -> Result<(), SegmentError> {
    if bytes.len() > u32::MAX as usize {
        return Err(SegmentError::InvalidIdentity);
    }
    frame.extend_from_slice(&(bytes.len() as u32).to_be_bytes());
    frame.extend_from_slice(bytes);
    Ok(())
}

fn decode_events(frame: &[u8]) -> Result<Vec<HistoryEvent>, SegmentError> {
    if frame.len() < FRAME_MAGIC.len() + 5 {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    if &frame[..FRAME_MAGIC.len()] != FRAME_MAGIC
        || frame[FRAME_MAGIC.len()] != FRAME_FORMAT_VERSION
    {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    let mut offset = FRAME_MAGIC.len() + 1;
    let count = read_u32(frame, &mut offset)? as usize;
    if count == 0 || count > MAX_EVENTS_PER_SEGMENT {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    let mut events = Vec::with_capacity(count);
    for _ in 0..count {
        let event_seq = read_u64(frame, &mut offset)?;
        let event_id = read_field(frame, &mut offset)?;
        let artifact_id = read_field(frame, &mut offset)?;
        let content_version = read_u64(frame, &mut offset)?;
        let shard_index = read_u32(frame, &mut offset)?;
        let shard_count = read_u32(frame, &mut offset)?;
        let payload = read_field(frame, &mut offset)?;
        events.push(HistoryEvent {
            event_seq,
            event_id: String::from_utf8(event_id).map_err(|_| SegmentError::EnvelopeCorrupt)?,
            artifact_id: String::from_utf8(artifact_id)
                .map_err(|_| SegmentError::EnvelopeCorrupt)?,
            content_version,
            shard_index,
            shard_count,
            payload,
        });
    }
    if offset != frame.len() {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    // 帧结构完整 ≠ 分片齐全：缺片必须在这里失败关闭。
    // 这一步是读回路径唯一的防线——写路径是自己造事件，不会缺片。
    validate_shards(&events)?;
    Ok(events)
}

fn read_u32(bytes: &[u8], offset: &mut usize) -> Result<u32, SegmentError> {
    let slice = take(bytes, offset, 4)?;
    let mut array = [0u8; 4];
    array.copy_from_slice(slice);
    Ok(u32::from_be_bytes(array))
}

fn read_u64(bytes: &[u8], offset: &mut usize) -> Result<u64, SegmentError> {
    let slice = take(bytes, offset, 8)?;
    let mut array = [0u8; 8];
    array.copy_from_slice(slice);
    Ok(u64::from_be_bytes(array))
}

fn read_field(bytes: &[u8], offset: &mut usize) -> Result<Vec<u8>, SegmentError> {
    let len = read_u32(bytes, offset)? as usize;
    if len > MAX_PAYLOAD_BYTES {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    Ok(take(bytes, offset, len)?.to_vec())
}

fn take<'a>(bytes: &'a [u8], offset: &mut usize, len: usize) -> Result<&'a [u8], SegmentError> {
    let end = offset
        .checked_add(len)
        .ok_or(SegmentError::EnvelopeCorrupt)?;
    if end > bytes.len() {
        return Err(SegmentError::EnvelopeCorrupt);
    }
    let slice = &bytes[*offset..end];
    *offset = end;
    Ok(slice)
}

fn ensure_private_regular_file(file: &File) -> Result<(), SegmentError> {
    let metadata = file.metadata().map_err(|_| io_error())?;
    if !metadata.is_file() {
        return Err(io_error());
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        if metadata.permissions().mode() & 0o077 != 0 {
            return Err(io_error());
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};
    use std::time::{SystemTime, UNIX_EPOCH};

    static NEXT_SANDBOX: AtomicU64 = AtomicU64::new(0);

    const PROJECT: &str = "8f14e45f-ceea-467a-9d0b-1a2b3c4d5e6f";
    const RUN: &str = "run-0001";

    struct Sandbox {
        root: PathBuf,
    }

    impl Sandbox {
        fn new() -> Self {
            let stamp = SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap()
                .as_nanos();
            let serial = NEXT_SANDBOX.fetch_add(1, Ordering::Relaxed);
            let root = std::env::temp_dir().join(format!(
                "agentisland-segment-{}-{stamp}-{serial}",
                std::process::id()
            ));
            fs::create_dir_all(&root).unwrap();
            Self { root }
        }

        fn store(&self, capacity_bytes: u64) -> SegmentStore {
            SegmentStore::at_path(self.root.join("store"), capacity_bytes).unwrap()
        }

        /// 另一个隔离根：导入测试必须落在不同的存储上，否则「已有运行」会挡住导入。
        fn other_store(&self, name: &str, capacity_bytes: u64) -> SegmentStore {
            SegmentStore::at_path(self.root.join(name), capacity_bytes).unwrap()
        }
    }

    impl Drop for Sandbox {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    /// 进程是否还在跑：用来证明子进程确实**并发**，而不是被串行化了。
    fn process_alive(pid: u32) -> bool {
        // Unix 下用信号 0 探测：不投递信号，只问「还在吗」。
        #[cfg(unix)]
        {
            // 信号 0 只问「还在吗」，不投递任何信号。ESRCH 表示已退出。
            let raw = unsafe { libc::kill(pid as libc::pid_t, 0) };
            return raw == 0;
        }
        #[cfg(not(unix))]
        {
            let _ = pid;
            false
        }
    }
    fn hex_key(key: &DataKey) -> String {
        key.as_bytes().iter().map(|b| format!("{b:02x}")).collect()
    }

    fn hex_decode(text: &str) -> Vec<u8> {
        (0..text.len())
            .step_by(2)
            .map(|i| u8::from_str_radix(&text[i..i + 2], 16).unwrap())
            .collect()
    }
    fn event(seq: u64, artifact: &str, payload_len: usize) -> HistoryEvent {
        HistoryEvent {
            event_seq: seq,
            event_id: format!("evt-{seq:04}"),
            artifact_id: artifact.to_owned(),
            content_version: 1,
            shard_index: 0,
            shard_count: 1,
            payload: vec![(seq % 251) as u8; payload_len],
        }
    }

    fn batch(start: u64, count: u64, artifact: &str, payload_len: usize) -> Vec<HistoryEvent> {
        (0..count)
            .map(|offset| event(start + offset, artifact, payload_len))
            .collect()
    }

    fn append(
        store: &SegmentStore,
        key: &DataKey,
        idempotency: &str,
        events: &[HistoryEvent],
    ) -> Result<AppendReceipt, SegmentError> {
        store.append(
            key,
            &AppendRequest {
                project_id: PROJECT,
                run_id: RUN,
                authorization_version: 1,
                history_policy_version: 1,
                idempotency_id: idempotency,
                events,
            },
        )
    }

    fn read(store: &SegmentStore, key: &DataKey) -> Result<RunContent, SegmentError> {
        store.read_run(key, PROJECT, RUN, 1, 1)
    }

    fn run_dir(store: &SegmentStore) -> PathBuf {
        store.run_dir(PROJECT, RUN).unwrap()
    }

    fn journal_ids(store: &SegmentStore) -> Vec<String> {
        let mut ids = Vec::new();
        if let Ok(entries) = fs::read_dir(run_dir(store).join("journal")) {
            for entry in entries.flatten() {
                if let Some(stem) = entry.path().file_stem().and_then(|value| value.to_str()) {
                    ids.push(stem.to_owned());
                }
            }
        }
        ids.sort();
        ids
    }

    fn index_bytes(store: &SegmentStore) -> Vec<u8> {
        fs::read(run_dir(store).join("index.json")).unwrap_or_default()
    }

    #[test]
    fn appending_events_publishes_an_immutable_segment_and_updates_the_aggregate_index() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let first = batch(1, 2, "artifact-a", 64);
        let receipt = append(&store, &key, "idem-1", &first).unwrap();
        assert_eq!(receipt.first_event_seq, 1);
        assert_eq!(receipt.last_event_seq, 2);
        assert_eq!(receipt.event_count, 2);
        assert!(!receipt.idempotent_replay);
        assert_eq!(receipt.index_revision, 1);
        assert!(receipt.cipher_bytes > 0);
        // 段头 + 明文 + tag，且没有把正文写在文件外。
        assert_eq!(
            receipt.cipher_bytes,
            (SEGMENT_HEADER_LEN + SEGMENT_TAG_LEN) as u64 + {
                let frame = fs::read(
                    run_dir(&store)
                        .join("segments")
                        .join(format!("{}.seg", receipt.segment_id)),
                )
                .unwrap();
                (frame.len() as u64) - (SEGMENT_HEADER_LEN + SEGMENT_TAG_LEN) as u64
            }
        );
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.segment_count, 1);
        assert_eq!(index.event_count, 2);
        assert_eq!(index.next_event_seq, 3);
        assert_eq!(index.total_cipher_bytes, receipt.cipher_bytes);
        assert_eq!(index.segments[0].cipher_digest.len(), 64);
        assert!(journal_ids(&store).is_empty());

        let content = read(&store, &key).unwrap();
        assert_eq!(content.events, first);
        assert_eq!(content.index_revision, 1);
    }

    #[test]
    fn replaying_the_same_idempotency_key_does_not_add_a_segment_or_double_count() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 2, "artifact-a", 32);
        let first = append(&store, &key, "idem-1", &events).unwrap();
        let before = index_bytes(&store);
        let replay = append(&store, &key, "idem-1", &events).unwrap();
        assert!(replay.idempotent_replay);
        assert_eq!(replay.segment_id, first.segment_id);
        assert_eq!(replay.total_cipher_bytes, first.total_cipher_bytes);
        assert_eq!(index_bytes(&store), before);
        assert_eq!(
            fs::read_dir(run_dir(&store).join("segments"))
                .unwrap()
                .count(),
            1
        );
    }

    #[test]
    fn the_same_idempotency_key_with_different_content_is_refused() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        let refused = append(&store, &key, "idem-1", &batch(3, 1, "artifact-a", 16));
        assert_eq!(refused.unwrap_err(), SegmentError::IdempotencyConflict);
        assert_eq!(read(&store, &key).unwrap().events.len(), 2);
    }

    #[test]
    fn a_gap_or_reordering_in_the_event_sequence_is_refused() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        // 缺口：索引下一序号是 3，却从 4 开始。
        assert_eq!(
            append(&store, &key, "idem-2", &batch(4, 1, "artifact-a", 16)).unwrap_err(),
            SegmentError::SequenceConflict
        );
        // 回退：换了幂等标识再写已提交的序号区间，仍然是序号冲突。
        assert_eq!(
            append(&store, &key, "idem-3", &batch(1, 2, "artifact-a", 16)).unwrap_err(),
            SegmentError::SequenceConflict
        );
        // 同幂等标识 + 同序号 + 不同内容：冲突，不是序号问题。
        assert_eq!(
            append(&store, &key, "idem-1", &batch(1, 2, "artifact-b", 16)).unwrap_err(),
            SegmentError::IdempotencyConflict
        );
        // 批内乱序。
        let mut reversed = batch(3, 2, "artifact-a", 16);
        reversed.reverse();
        assert_eq!(
            append(&store, &key, "idem-4", &reversed).unwrap_err(),
            SegmentError::SequenceConflict
        );
        // 新运行的第一个事件必须从 1 开始。
        let other = store.append(
            &key,
            &AppendRequest {
                project_id: PROJECT,
                run_id: "run-0002",
                authorization_version: 1,
                history_policy_version: 1,
                idempotency_id: "idem-5",
                events: &batch(7, 1, "artifact-a", 16),
            },
        );
        assert_eq!(other.unwrap_err(), SegmentError::SequenceConflict);
    }

    #[test]
    fn an_authorization_or_policy_version_mismatch_refuses_to_write_and_to_read() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let revoked = store.append(
            &key,
            &AppendRequest {
                project_id: PROJECT,
                run_id: RUN,
                authorization_version: 2,
                history_policy_version: 1,
                idempotency_id: "idem-2",
                events: &batch(2, 1, "artifact-a", 16),
            },
        );
        assert_eq!(revoked.unwrap_err(), SegmentError::AuthorizationRevoked);
        let changed = store.append(
            &key,
            &AppendRequest {
                project_id: PROJECT,
                run_id: RUN,
                authorization_version: 1,
                history_policy_version: 2,
                idempotency_id: "idem-3",
                events: &batch(2, 1, "artifact-a", 16),
            },
        );
        assert_eq!(changed.unwrap_err(), SegmentError::PolicyChanged);
        assert_eq!(
            store.read_run(&key, PROJECT, RUN, 2, 1).unwrap_err(),
            SegmentError::AuthorizationRevoked
        );
        assert_eq!(
            store.read_run(&key, PROJECT, RUN, 1, 2).unwrap_err(),
            SegmentError::PolicyChanged
        );
        // 物理段保留：授权变化不会删掉已发布密文。
        assert_eq!(
            fs::read_dir(run_dir(&store).join("segments"))
                .unwrap()
                .count(),
            1
        );
    }

    #[test]
    fn rotation_advances_versions_monotonically_and_old_readers_fail_closed() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        assert_eq!(
            store.rotate_versions(PROJECT, RUN, 1, 1).unwrap_err(),
            SegmentError::VersionNotAdvanced
        );
        assert_eq!(
            store.rotate_versions(PROJECT, RUN, 0, 2).unwrap_err(),
            SegmentError::VersionNotAdvanced
        );
        let revision = store.rotate_versions(PROJECT, RUN, 2, 2).unwrap();
        assert_eq!(revision, 2);
        // 旧读者按旧版本读取必须失败关闭。
        assert_eq!(
            read(&store, &key).unwrap_err(),
            SegmentError::AuthorizationRevoked
        );
        // 新版本可以继续追加密文，也可以读回旧段（段内绑定的是写入时的版本）。
        let receipt = store
            .append(
                &key,
                &AppendRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 2,
                    history_policy_version: 2,
                    idempotency_id: "idem-2",
                    events: &batch(2, 1, "artifact-b", 16),
                },
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 2);
        let content = store.read_run(&key, PROJECT, RUN, 2, 2).unwrap();
        assert_eq!(content.events.len(), 2);
        assert_eq!(content.events[0].event_seq, 1);
        assert_eq!(content.events[1].event_seq, 2);
    }

    #[test]
    fn a_tampered_segment_fails_closed_and_keeps_its_bytes() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let receipt = append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 32)).unwrap();
        let path = run_dir(&store)
            .join("segments")
            .join(format!("{}.seg", receipt.segment_id));
        let mut bytes = fs::read(&path).unwrap();
        let last = bytes.len() - 1;
        bytes[last] ^= 0x01;
        fs::write(&path, &bytes).unwrap();
        let tampered = fs::read(&path).unwrap();
        assert_eq!(
            read(&store, &key).unwrap_err(),
            SegmentError::DigestMismatch
        );
        assert_eq!(fs::read(&path).unwrap(), tampered);
        // 恢复不删改已提交但损坏的段，只把它列为问题。
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert!(report.quarantined.is_empty());
        assert_eq!(report.committed_segments, 1);
    }

    #[test]
    fn a_corrupt_index_fails_closed_and_keeps_its_bytes() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let path = run_dir(&store).join("index.json");
        fs::write(&path, b"{not json").unwrap();
        assert_eq!(read(&store, &key).unwrap_err(), SegmentError::IndexCorrupt);
        assert_eq!(
            append(&store, &key, "idem-2", &batch(2, 1, "artifact-a", 16)).unwrap_err(),
            SegmentError::IndexCorrupt
        );
        assert_eq!(fs::read(&path).unwrap(), b"{not json");
        assert_eq!(
            store.recover(&key, PROJECT, RUN).unwrap_err(),
            SegmentError::IndexCorrupt
        );
    }

    #[test]
    fn a_missing_segment_file_fails_closed_and_is_reported_by_recovery() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let receipt = append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        fs::remove_file(
            run_dir(&store)
                .join("segments")
                .join(format!("{}.seg", receipt.segment_id)),
        )
        .unwrap();
        assert_eq!(
            read(&store, &key).unwrap_err(),
            SegmentError::MissingSegment
        );
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert!(report
            .problems
            .iter()
            .any(|entry| entry.contains(&receipt.segment_id)));
    }

    #[test]
    fn an_uncommitted_segment_is_never_returned_as_content_then_rolls_forward() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 2, "artifact-a", 48);
        let request = AppendRequest {
            project_id: PROJECT,
            run_id: RUN,
            authorization_version: 1,
            history_policy_version: 1,
            idempotency_id: "idem-1",
            events: &events,
        };
        // 段已发布、索引尚未提交：这次写没有确认，读路径不得返回正文。
        assert_eq!(
            store
                .append_inner(&key, &request, Some(Failpoint::AfterSegment), false)
                .unwrap_err(),
            SegmentError::Interrupted
        );
        let pending = journal_ids(&store);
        assert_eq!(pending.len(), 1);
        assert!(read(&store, &key).unwrap().events.is_empty());

        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(report.rolled_forward, vec![pending[0].clone()]);
        assert!(report.quarantined.is_empty());
        assert!(journal_ids(&store).is_empty());
        assert_eq!(read(&store, &key).unwrap().events, events);
        // 已提交写入没有被静默丢失，也没有被重复计数。
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 2);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.segment_count, 1);
        assert_eq!(index.event_count, 2);
    }

    #[test]
    fn recovery_removes_a_stale_intent_without_publishing_anything() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 1, "artifact-a", 16);
        let request = AppendRequest {
            project_id: PROJECT,
            run_id: RUN,
            authorization_version: 1,
            history_policy_version: 1,
            idempotency_id: "idem-1",
            events: &events,
        };
        assert_eq!(
            store
                .append_inner(&key, &request, Some(Failpoint::AfterIntent), false)
                .unwrap_err(),
            SegmentError::Interrupted
        );
        assert_eq!(journal_ids(&store).len(), 1);
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(report.stale_intents_removed.len(), 1);
        assert!(report.rolled_forward.is_empty());
        assert!(report.quarantined.is_empty());
        assert!(journal_ids(&store).is_empty());
        assert_eq!(
            fs::read_dir(run_dir(&store).join("segments"))
                .unwrap()
                .count(),
            0
        );
        // 回滚之后同一幂等标识可以重新写入。
        let receipt = append(&store, &key, "idem-1", &events).unwrap();
        assert!(!receipt.idempotent_replay);
        assert_eq!(read(&store, &key).unwrap().events, events);
    }

    #[test]
    fn recovery_settles_a_committed_write_without_double_counting() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 2, "artifact-a", 24);
        let request = AppendRequest {
            project_id: PROJECT,
            run_id: RUN,
            authorization_version: 1,
            history_policy_version: 1,
            idempotency_id: "idem-1",
            events: &events,
        };
        assert_eq!(
            store
                .append_inner(&key, &request, Some(Failpoint::AfterIndex), false)
                .unwrap_err(),
            SegmentError::Interrupted
        );
        let before = index_bytes(&store);
        assert_eq!(journal_ids(&store).len(), 1);
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(report.stale_intents_removed.len(), 1);
        assert!(report.rolled_forward.is_empty());
        assert_eq!(index_bytes(&store), before);
        assert!(journal_ids(&store).is_empty());
        // 幂等重放不新增段、不重复计数。
        let replay = append(&store, &key, "idem-1", &events).unwrap();
        assert!(replay.idempotent_replay);
        assert_eq!(index_bytes(&store), before);
        assert_eq!(read(&store, &key).unwrap().events, events);
    }

    #[test]
    fn recovery_is_idempotent_and_reports_a_stable_state() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let first = store.recover(&key, PROJECT, RUN).unwrap();
        let bytes_after_first = index_bytes(&store);
        let second = store.recover(&key, PROJECT, RUN).unwrap();
        assert!(first.stale_intents_removed.is_empty());
        assert!(first.rolled_forward.is_empty());
        assert!(first.quarantined.is_empty());
        assert!(second.stale_intents_removed.is_empty());
        assert!(second.rolled_forward.is_empty());
        assert!(second.quarantined.is_empty());
        assert_eq!(first.committed_segments, second.committed_segments);
        assert_eq!(first.index_revision, second.index_revision);
        assert_eq!(index_bytes(&store), bytes_after_first);
        assert_eq!(
            store.recover(&key, PROJECT, "missing-run").unwrap_err(),
            SegmentError::NotFound
        );
    }

    #[test]
    fn an_unreferenced_orphan_segment_is_quarantined_and_reported() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let orphan = run_dir(&store)
            .join("segments")
            .join("0123456789abcdef0123456789abcdef.seg");
        fs::write(&orphan, b"not a real segment").unwrap();
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(report.quarantined.len(), 1);
        assert_eq!(report.quarantined[0].reason, "unreferenced_orphan");
        assert_eq!(
            report.quarantined[0].segment_id,
            "0123456789abcdef0123456789abcdef"
        );
        assert!(!orphan.exists());
        assert!(run_dir(&store)
            .join("quarantine")
            .join("0123456789abcdef0123456789abcdef.seg")
            .exists());
        assert_eq!(read(&store, &key).unwrap().events.len(), 1);
    }

    #[test]
    fn capacity_rejects_new_writes_without_evicting_published_segments() {
        let sandbox = Sandbox::new();
        let key = DataKey::generate().unwrap();
        let first = {
            let store = sandbox.store(64 * 1024 * 1024);
            let receipt = append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 128)).unwrap();
            receipt
        };
        // 新实例把项目容量压到刚好等于已提交字节。
        let tight = sandbox.store(first.total_cipher_bytes);
        let refused = append(&tight, &key, "idem-2", &batch(2, 1, "artifact-a", 128));
        assert_eq!(refused.unwrap_err(), SegmentError::CapacityExceeded);
        assert!(journal_ids(&tight).is_empty());
        let index = tight
            .load_index(&run_dir(&tight), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.segment_count, 1);
        assert_eq!(index.total_cipher_bytes, first.total_cipher_bytes);
        assert_eq!(read(&tight, &key).unwrap().events.len(), 1);
    }

    #[test]
    fn executing_delete_removes_only_fully_covered_segments_and_leaves_tombstones() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 32);
        let beta = batch(3, 1, "artifact-b", 32);
        let first = append(&store, &key, "idem-1", &alpha).unwrap();
        let second = append(&store, &key, "idem-2", &beta).unwrap();

        let receipt = store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        assert_eq!(receipt.deleted_segments.len(), 1);
        assert_eq!(receipt.deleted_segments[0].segment_id, first.segment_id);
        assert_eq!(receipt.deleted_events, 2);
        assert_eq!(receipt.reclaimed_cipher_bytes, first.cipher_bytes);
        assert!(receipt.retained_segments.is_empty());
        // 密文文件真的没了。
        assert!(!SegmentStore::segment_path(&run_dir(&store), &first.segment_id).exists());
        // 未命中的段保持原样。
        assert!(SegmentStore::segment_path(&run_dir(&store), &second.segment_id).exists());

        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.segment_count, 1);
        assert_eq!(index.event_count, 1);
        assert_eq!(index.deleted_event_count, 2);
        assert_eq!(index.deleted_segments.len(), 1);
        assert_eq!(index.deleted_segments[0].first_event_seq, 1);
        assert_eq!(index.revision, receipt.index_revision);

        // 读取只返回存活段，且索引自检仍然连续（墓碑解释了序号缺口）。
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events, beta);
    }

    #[test]
    fn partially_covered_segments_are_retained_and_nothing_is_reported_deleted() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 2, "artifact-a", 32);
        append(&store, &key, "idem-1", &events).unwrap();
        let before = index_bytes(&store);

        let receipt = store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Event(events[0].event_id.clone())],
            )
            .unwrap();
        assert!(receipt.deleted_segments.is_empty());
        assert_eq!(receipt.deleted_events, 0);
        assert_eq!(receipt.retained_segments.len(), 1);
        assert_eq!(receipt.retained_events, 1);
        // 没有整段可删 ⇒ 不写索引：索引字节与 revision 都不变。
        assert_eq!(index_bytes(&store), before);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.revision, 1);
        // 正文照旧可读，因为物理段不可变、只能整段保留。
        assert_eq!(read(&store, &key).unwrap().events, events);
    }

    #[test]
    fn recovery_finishes_a_committed_delete_whose_file_removal_was_interrupted() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 32);
        let first = append(&store, &key, "idem-1", &alpha).unwrap();
        let second = append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 32)).unwrap();
        store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        // 模拟「墓碑已提交、删文件之前断电」：把密文按原字节放回去。
        let path = SegmentStore::segment_path(&run_dir(&store), &first.segment_id);
        fs::write(&path, b"stale ciphertext").unwrap();

        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(
            report.delete_cleanup_completed,
            vec![first.segment_id.clone()]
        );
        assert!(report.quarantined.is_empty());
        assert!(report.problems.is_empty());
        assert!(!path.exists());
        // 未删除的段不受影响。
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 1);
        assert_eq!(content.events[0].event_seq, 3);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.segment_count, 1);
        assert_eq!(index.deleted_segments.len(), 1);
        assert_eq!(index.segments[0].segment_id, second.segment_id);
    }

    #[test]
    fn appending_after_a_delete_keeps_the_sequence_and_index_consistent() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 16)).unwrap();
        store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        // 删除不回收序号：新事件仍然接在 next_event_seq 之后。
        let receipt = append(&store, &key, "idem-3", &batch(4, 1, "artifact-c", 16)).unwrap();
        assert_eq!(receipt.first_event_seq, 4);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.next_event_seq, 5);
        assert_eq!(index.segment_count, 2);
        assert_eq!(index.deleted_segments.len(), 1);
        assert_eq!(index.event_count, 2);
        let content = read(&store, &key).unwrap();
        assert_eq!(
            content
                .events
                .iter()
                .map(|event| event.event_seq)
                .collect::<Vec<_>>(),
            vec![3, 4]
        );
    }

    #[test]
    fn a_dangling_index_without_a_tombstone_is_still_reported_as_corrupt() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 16)).unwrap();
        store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        // 手工抹掉墓碑：序号 1-2 就成了无法解释的缺口，必须报索引损坏。
        let path = run_dir(&store).join("index.json");
        let mut index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        index.deleted_segments.clear();
        index.deleted_event_count = 0;
        index.deleted_cipher_bytes = 0;
        fs::write(&path, serde_json::to_vec(&index).unwrap()).unwrap();
        assert_eq!(read(&store, &key).unwrap_err(), SegmentError::IndexCorrupt);
        assert_eq!(
            store.recover(&key, PROJECT, RUN).unwrap_err(),
            SegmentError::IndexCorrupt
        );
    }

    #[test]
    fn an_interrupted_delete_never_leaves_the_index_pointing_at_deleted_ciphertext() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 32);
        let first = append(&store, &key, "idem-1", &alpha).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 32)).unwrap();
        let before = index_bytes(&store);
        let path = SegmentStore::segment_path(&run_dir(&store), &first.segment_id);

        // 在删除的提交点之前中断。
        assert_eq!(
            store
                .execute_delete_inner(
                    &key,
                    PROJECT,
                    RUN,
                    &[DeleteTarget::Artifact("artifact-a".into())],
                    Some(Failpoint::BeforeDeleteCommit),
                )
                .unwrap_err(),
            SegmentError::Interrupted
        );
        // 提交点之前中断 ⇒ 索引一字未动，密文文件也还在，读取必须完整可用。
        assert_eq!(index_bytes(&store), before);
        assert!(path.exists());
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 3);
        // 恢复不会把它误判成孤儿或损坏。
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert!(report.quarantined.is_empty());
        assert!(report.delete_cleanup_completed.is_empty());
        assert!(report.problems.is_empty());
        assert_eq!(read(&store, &key).unwrap().events.len(), 3);
    }
    #[test]
    fn delete_plan_and_execute_agree_on_what_is_removable() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 24);
        let beta = batch(3, 2, "artifact-b", 24);
        append(&store, &key, "idem-1", &alpha).unwrap();
        append(&store, &key, "idem-2", &beta).unwrap();
        let targets = [
            DeleteTarget::Artifact("artifact-a".into()),
            DeleteTarget::Event(beta[0].event_id.clone()),
        ];
        let plan = store.plan_delete(&key, PROJECT, RUN, &targets).unwrap();
        let receipt = store.execute_delete(&key, PROJECT, RUN, &targets).unwrap();
        assert_eq!(
            plan.removable_segments
                .iter()
                .map(|coverage| coverage.segment_id.clone())
                .collect::<Vec<_>>(),
            receipt
                .deleted_segments
                .iter()
                .map(|coverage| coverage.segment_id.clone())
                .collect::<Vec<_>>()
        );
        assert_eq!(
            plan.retained_segments
                .iter()
                .map(|coverage| coverage.segment_id.clone())
                .collect::<Vec<_>>(),
            receipt
                .retained_segments
                .iter()
                .map(|coverage| coverage.segment_id.clone())
                .collect::<Vec<_>>()
        );
        assert_eq!(plan.removable_cipher_bytes, receipt.reclaimed_cipher_bytes);
    }

    #[test]
    fn deleting_everything_leaves_an_empty_but_valid_run() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 16)).unwrap();
        let receipt = store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[
                    DeleteTarget::Artifact("artifact-a".into()),
                    DeleteTarget::Artifact("artifact-b".into()),
                ],
            )
            .unwrap();
        assert_eq!(receipt.deleted_segments.len(), 2);
        assert_eq!(receipt.deleted_events, 3);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.segment_count, 0);
        assert_eq!(index.event_count, 0);
        assert_eq!(index.total_cipher_bytes, 0);
        assert_eq!(index.deleted_segments.len(), 2);
        assert_eq!(index.next_event_seq, 4);
        // 全删之后读取返回空正文，而不是错误。
        assert!(read(&store, &key).unwrap().events.is_empty());
        // 项目容量按已提交密文计，全删后为 0。
        let tight = sandbox.store(1);
        assert_eq!(tight.project_used_bytes(PROJECT).unwrap(), 0);
    }

    #[test]
    fn a_deleted_segment_cannot_be_read_even_if_its_bytes_are_restored() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 16);
        let first = append(&store, &key, "idem-1", &alpha).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 16)).unwrap();
        let path = SegmentStore::segment_path(&run_dir(&store), &first.segment_id);
        let original = fs::read(&path).unwrap();
        store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        // 把原密文原样放回：索引已不再引用它，因此它不能被当成正文。
        fs::write(&path, &original).unwrap();
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 1);
        assert_eq!(content.events[0].event_seq, 3);
        // 恢复把这份残留当「删除清理未完成」处理，而不是当成孤儿隔离。
        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(
            report.delete_cleanup_completed,
            vec![first.segment_id.clone()]
        );
        assert!(report.quarantined.is_empty());
        assert!(!path.exists());
    }
    #[test]
    fn delete_plan_previews_whole_segment_coverage_without_deleting() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 32);
        let beta = batch(3, 1, "artifact-b", 32);
        let first = append(&store, &key, "idem-1", &alpha).unwrap();
        let second = append(&store, &key, "idem-2", &beta).unwrap();

        let whole = store
            .plan_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        assert!(!whole.executed);
        assert_eq!(whole.removable_segments.len(), 1);
        assert_eq!(whole.removable_segments[0].segment_id, first.segment_id);
        assert_eq!(whole.removable_events, 2);
        assert!(whole.retained_segments.is_empty());

        let partial = store
            .plan_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Event(alpha[0].event_id.clone())],
            )
            .unwrap();
        assert!(partial.removable_segments.is_empty());
        assert_eq!(partial.retained_segments.len(), 1);
        assert_eq!(partial.retained_segments[0].segment_id, first.segment_id);
        assert_eq!(partial.retained_segments[0].matched_events, 1);
        assert_eq!(partial.retained_events, 1);

        let everything = store
            .plan_delete(
                &key,
                PROJECT,
                RUN,
                &[
                    DeleteTarget::Artifact("artifact-a".into()),
                    DeleteTarget::Artifact("artifact-b".into()),
                ],
            )
            .unwrap();
        assert_eq!(everything.removable_segments.len(), 2);
        assert_eq!(
            everything.removable_cipher_bytes,
            first.cipher_bytes + second.cipher_bytes
        );
        // 预览不落盘：段与索引都没有变化。
        assert_eq!(read(&store, &key).unwrap().events.len(), 3);
        assert_eq!(
            store.plan_delete(&key, PROJECT, RUN, &[]).unwrap_err(),
            SegmentError::InvalidIdentity
        );
    }

    #[test]
    fn backup_manifest_lists_only_committed_segments() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let first = append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let second = append(&store, &key, "idem-2", &batch(2, 2, "artifact-b", 16)).unwrap();
        // 放一个未提交孤儿，它不得进入备份清单。
        fs::write(
            run_dir(&store)
                .join("segments")
                .join("ffffffffffffffffffffffffffffffff.seg"),
            b"orphan",
        )
        .unwrap();
        let manifest = store.backup_manifest(PROJECT, RUN).unwrap();
        assert_eq!(manifest.entries.len(), 2);
        assert_eq!(manifest.entries[0].segment_id, first.segment_id);
        assert_eq!(manifest.entries[1].segment_id, second.segment_id);
        assert_eq!(manifest.index_digest.len(), 64);
        assert_eq!(
            manifest.total_cipher_bytes,
            first.cipher_bytes + second.cipher_bytes
        );
        assert!(manifest
            .entries
            .iter()
            .all(|entry| entry.cipher_digest.len() == 64 && entry.content_digest.len() == 64));
    }

    #[test]
    fn a_backup_package_round_trips_into_a_fresh_store() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 32);
        let beta = batch(3, 1, "artifact-b", 32);
        append(&store, &key, "idem-1", &alpha).unwrap();
        append(&store, &key, "idem-2", &beta).unwrap();

        let package = store.export_package(PROJECT, RUN).unwrap();
        assert_eq!(package.segments.len(), 2);
        assert_eq!(package.index_revision, 2);
        for entry in &package.segments {
            assert!(!entry.envelope.windows(10).any(|w| w == b"artifact-a"));
        }

        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        let receipt = target.import_package(&package).unwrap();
        assert_eq!(receipt.segment_count, 2);
        assert_eq!(receipt.event_count, 3);
        assert_eq!(receipt.index_revision, 2);
        let mut expected = alpha.clone();
        expected.extend(beta.clone());
        assert_eq!(read(&target, &key).unwrap().events, expected);
    }

    #[test]
    fn importing_never_overwrites_an_existing_run() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        assert_eq!(
            store.import_package(&package).unwrap_err(),
            SegmentError::TargetExists
        );
        assert_eq!(read(&store, &key).unwrap().events.len(), 1);
    }

    #[test]
    fn a_tampered_package_is_rejected_before_anything_is_written() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        let mut package = store.export_package(PROJECT, RUN).unwrap();
        let last = package.segments[0].envelope.len() - 1;
        package.segments[0].envelope[last] ^= 0x01;
        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        assert_eq!(
            target.import_package(&package).unwrap_err(),
            SegmentError::DigestMismatch
        );
        assert!(!run_dir(&target).exists());
    }

    #[test]
    fn a_package_missing_a_segment_is_rejected_as_incomplete() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        append(&store, &key, "idem-2", &batch(2, 1, "artifact-b", 16)).unwrap();
        let mut package = store.export_package(PROJECT, RUN).unwrap();
        package.segments.pop();
        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        assert_eq!(
            target.import_package(&package).unwrap_err(),
            SegmentError::BackupIncomplete
        );
        assert!(!run_dir(&target).exists());
    }

    #[test]
    fn a_package_whose_index_bytes_were_edited_is_rejected() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let mut package = store.export_package(PROJECT, RUN).unwrap();
        package.index_bytes.push(b' ');
        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        assert_eq!(
            target.import_package(&package).unwrap_err(),
            SegmentError::DigestMismatch
        );
        assert!(!run_dir(&target).exists());
    }

    #[test]
    fn a_package_whose_index_fails_self_check_is_rejected() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        let mut package = store.export_package(PROJECT, RUN).unwrap();
        let mut index: RunIndex = serde_json::from_slice(&package.index_bytes).unwrap();
        index.event_count += 1;
        let bytes = serde_json::to_vec(&index).unwrap();
        package.index_digest = sha256_hex(&bytes);
        package.index_bytes = bytes;
        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        assert_eq!(
            target.import_package(&package).unwrap_err(),
            SegmentError::IndexCorrupt
        );
        assert!(!run_dir(&target).exists());
    }

    #[test]
    fn export_carries_deleted_tombstones_so_the_imported_index_still_self_checks() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 16)).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 16)).unwrap();
        store
            .execute_delete(
                &key,
                PROJECT,
                RUN,
                &[DeleteTarget::Artifact("artifact-a".into())],
            )
            .unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        assert_eq!(package.segments.len(), 1);
        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        let receipt = target.import_package(&package).unwrap();
        assert_eq!(receipt.segment_count, 1);
        assert_eq!(receipt.deleted_segment_count, 1);
        assert_eq!(receipt.event_count, 1);
        let content = read(&target, &key).unwrap();
        assert_eq!(content.events.len(), 1);
        assert_eq!(content.events[0].event_seq, 3);
    }

    #[test]
    fn a_write_failure_mid_import_rolls_everything_back() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        append(&store, &key, "idem-2", &batch(2, 1, "artifact-b", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        assert_eq!(package.segments.len(), 2);

        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        // 写到第二段之前失败：第一段已经落盘，必须被回滚清掉。
        assert_eq!(
            target.import_package_inner(&package, Some(1)).unwrap_err(),
            SegmentError::Io
        );
        // 全有或全无：整个运行目录都不该留下。
        assert!(!run_dir(&target).exists());
        assert_eq!(
            target.read_run(&key, PROJECT, RUN, 1, 1).unwrap_err(),
            SegmentError::NotFound
        );

        // 回滚之后重试必须成功，且内容完整。
        let receipt = target.import_package(&package).unwrap();
        assert_eq!(receipt.segment_count, 2);
        assert_eq!(read(&target, &key).unwrap().events.len(), 2);
    }
    #[test]
    fn export_refuses_when_a_referenced_segment_file_is_missing() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let receipt = append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        fs::remove_file(SegmentStore::segment_path(
            &run_dir(&store),
            &receipt.segment_id,
        ))
        .unwrap();
        assert_eq!(
            store.export_package(PROJECT, RUN).unwrap_err(),
            SegmentError::MissingSegment
        );
    }
    #[test]
    fn package_bytes_round_trip_through_encode_and_decode() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 32)).unwrap();
        append(&store, &key, "idem-2", &batch(3, 1, "artifact-b", 32)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();

        let bytes = SegmentStore::encode_package(&package).unwrap();
        assert_eq!(&bytes[..4], PACKAGE_MAGIC);
        assert!(!bytes.windows(10).any(|w| w == b"artifact-a"));
        let decoded = SegmentStore::decode_package(&bytes).unwrap();
        assert_eq!(decoded, package);

        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        let receipt = target.import_package(&decoded).unwrap();
        assert_eq!(receipt.segment_count, 2);
        assert_eq!(receipt.event_count, 3);
    }

    #[test]
    fn a_foreign_or_future_format_is_reported_as_unknown_not_as_a_wrong_passphrase() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        let bytes = SegmentStore::encode_package(&package).unwrap();

        let mut foreign = bytes.clone();
        foreign[..4].copy_from_slice(b"ZZZZ");
        assert_eq!(
            SegmentStore::decode_package(&foreign).unwrap_err(),
            SegmentError::UnknownPackageFormat
        );
        let mut future = bytes.clone();
        future[4..8].copy_from_slice(&99u32.to_be_bytes());
        assert_eq!(
            SegmentStore::decode_package(&future).unwrap_err(),
            SegmentError::UnknownPackageFormat
        );
        assert_eq!(
            SegmentStore::decode_package(&bytes[..8]).unwrap_err(),
            SegmentError::PackageTruncated
        );
    }

    #[test]
    fn a_package_with_edited_bytes_is_a_digest_mismatch_not_a_format_error() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        let mut bytes = SegmentStore::encode_package(&package).unwrap();
        let last = bytes.len() - 1;
        bytes[last] ^= 0x01;
        assert_eq!(
            SegmentStore::decode_package(&bytes).unwrap_err(),
            SegmentError::DigestMismatch
        );
    }

    #[test]
    fn trailing_bytes_after_the_segment_area_are_rejected() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        let mut bytes = SegmentStore::encode_package(&package).unwrap();
        bytes.extend_from_slice(b"extra");
        assert_eq!(
            SegmentStore::decode_package(&bytes).unwrap_err(),
            SegmentError::PackageTruncated
        );
    }

    #[test]
    fn package_bytes_stay_stable_for_the_same_package() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        assert_eq!(
            SegmentStore::encode_package(&package).unwrap(),
            SegmentStore::encode_package(&package).unwrap()
        );
    }
    #[test]
    fn a_sealed_package_round_trips_and_the_wrong_passphrase_is_named_as_such() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 2, "artifact-a", 32)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();

        let sealed = SegmentStore::seal_package(&package, "correct horse").unwrap();
        // 口令封装之后，连整包魔数都不该以明文出现。
        assert!(!sealed.windows(4).any(|w| w == PACKAGE_MAGIC));
        assert!(!sealed.windows(10).any(|w| w == b"artifact-a"));

        let opened = SegmentStore::open_package(&sealed, "correct horse").unwrap();
        assert_eq!(opened, package);

        // 口令错 ⇒ 明确报「口令不对」，不是「格式不对」。
        assert_eq!(
            SegmentStore::open_package(&sealed, "wrong").unwrap_err(),
            SegmentError::WrongPassphrase
        );
        // 空口令在封包前就被拒。
        assert_eq!(
            SegmentStore::seal_package(&package, "").unwrap_err(),
            SegmentError::InvalidIdentity
        );
    }

    #[test]
    fn a_sealed_package_that_is_not_ours_is_reported_as_unknown_format() {
        // 口令正确但内容不是本应用整包：外层是合法 backup_crypt 容器，内层魔数不对。
        let foreign = crate::backup_crypt::encrypt(b"not an agentisland package", "pw").unwrap();
        assert_eq!(
            SegmentStore::open_package(&foreign, "pw").unwrap_err(),
            SegmentError::UnknownPackageFormat
        );
        // 连外层容器都不是 ⇒ 同样按「未知格式」，不该骗用户「口令错」。
        assert_eq!(
            SegmentStore::open_package(b"definitely not a container", "pw").unwrap_err(),
            SegmentError::UnknownPackageFormat
        );
    }

    #[test]
    fn a_tampered_sealed_package_fails_before_any_import() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 16)).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();
        let mut sealed = SegmentStore::seal_package(&package, "pw").unwrap();
        let last = sealed.len() - 1;
        sealed[last] ^= 0x01;
        assert_eq!(
            SegmentStore::open_package(&sealed, "pw").unwrap_err(),
            SegmentError::WrongPassphrase
        );
    }

    #[test]
    fn a_sealed_package_imports_into_a_fresh_store_after_being_written_to_disk() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let alpha = batch(1, 2, "artifact-a", 32);
        append(&store, &key, "idem-1", &alpha).unwrap();
        let package = store.export_package(PROJECT, RUN).unwrap();

        // 真的落一次盘，再读回来解封导入：这是用户实际的备份/恢复路径。
        let path = sandbox.root.join("backup.aibk");
        fs::write(&path, SegmentStore::seal_package(&package, "pw").unwrap()).unwrap();
        let reopened = SegmentStore::open_package(&fs::read(&path).unwrap(), "pw").unwrap();
        let target = sandbox.other_store("target", 64 * 1024 * 1024);
        let receipt = target.import_package(&reopened).unwrap();
        assert_eq!(receipt.segment_count, 1);
        assert_eq!(read(&target, &key).unwrap().events, alpha);
    }
    #[test]
    fn an_oversized_event_is_split_into_ordered_shards_that_reassemble_exactly() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let payload: Vec<u8> = (0..(MAX_SHARD_BYTES * 2 + 123))
            .map(|i| (i % 251) as u8)
            .collect();
        let big = HistoryEvent {
            event_seq: 1,
            event_id: "event-big".to_owned(),
            artifact_id: "artifact-big".to_owned(),
            content_version: 1,
            shard_index: 0,
            shard_count: 1,
            payload: payload.clone(),
        };
        let receipt = store
            .append_sharded(
                &key,
                &AppendRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 1,
                    history_policy_version: 1,
                    idempotency_id: "idem-big",
                    events: &[big],
                },
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 1);
        assert_eq!(receipt.last_event_seq, 3, "三片各占一个序号位");
        assert_eq!(receipt.event_count, 3);

        // 读回来的三片必须能按序拼回原文。
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 3);
        for (position, event) in content.events.iter().enumerate() {
            assert_eq!(event.shard_index, position as u32);
            assert_eq!(event.shard_count, 3);
            assert_eq!(event.event_id, "event-big");
            assert_eq!(event.event_seq, position as u64 + 1);
        }
        let mut rebuilt = Vec::new();
        for event in &content.events {
            rebuilt.extend_from_slice(&event.payload);
        }
        assert_eq!(rebuilt, payload, "分片必须能逐字节拼回原文");
    }

    #[test]
    fn a_small_event_is_not_sharded_and_keeps_one_sequence_number() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let small = HistoryEvent {
            event_seq: 1,
            event_id: "event-small".to_owned(),
            artifact_id: "artifact-small".to_owned(),
            content_version: 1,
            shard_index: 0,
            shard_count: 1,
            payload: vec![7u8; 32],
        };
        let receipt = store
            .append_sharded(
                &key,
                &AppendRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 1,
                    history_policy_version: 1,
                    idempotency_id: "idem-small",
                    events: &[small],
                },
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 1);
        assert_eq!(receipt.last_event_seq, 1);
        assert_eq!(receipt.event_count, 1);
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 1);
        assert_eq!(content.events[0].shard_count, 1);
    }

    #[test]
    fn decoding_a_frame_with_a_missing_shard_fails_closed() {
        // 读回路径的防线：帧结构可能完全合法（长度对、魔数对、尾字节对），
        // 但同一个事件的片缺了一块。此时必须拒绝，不能返回半截正文。
        // 帧是**手工拼**的：编码器会自检，不允许产出缺片帧。
        let mut frame = Vec::new();
        frame.extend_from_slice(FRAME_MAGIC);
        frame.push(FRAME_FORMAT_VERSION);
        frame.extend_from_slice(&2u32.to_be_bytes());
        for (shard_index, shard_count) in [(0u32, 3u32), (2u32, 3u32)] {
            frame.extend_from_slice(&1u64.to_be_bytes());
            frame.extend_from_slice(&7u32.to_be_bytes());
            frame.extend_from_slice(b"event-x");
            frame.extend_from_slice(&10u32.to_be_bytes());
            frame.extend_from_slice(b"artifact-x");
            frame.extend_from_slice(&1u64.to_be_bytes());
            frame.extend_from_slice(&shard_index.to_be_bytes());
            frame.extend_from_slice(&shard_count.to_be_bytes());
            frame.extend_from_slice(&4u32.to_be_bytes());
            frame.extend_from_slice(&[1u8, 2, 3, 4]);
        }
        assert_eq!(
            decode_events(&frame).unwrap_err(),
            SegmentError::EnvelopeCorrupt,
        );

        // 补齐中间那片后同一帧结构必须能解开——证明拒绝不是因为别的原因。
        let mut complete = Vec::new();
        complete.extend_from_slice(FRAME_MAGIC);
        complete.push(FRAME_FORMAT_VERSION);
        complete.extend_from_slice(&3u32.to_be_bytes());
        for shard_index in 0u32..3 {
            complete.extend_from_slice(&(shard_index as u64 + 1).to_be_bytes());
            complete.extend_from_slice(&7u32.to_be_bytes());
            complete.extend_from_slice(b"event-x");
            complete.extend_from_slice(&10u32.to_be_bytes());
            complete.extend_from_slice(b"artifact-x");
            complete.extend_from_slice(&1u64.to_be_bytes());
            complete.extend_from_slice(&shard_index.to_be_bytes());
            complete.extend_from_slice(&3u32.to_be_bytes());
            complete.extend_from_slice(&4u32.to_be_bytes());
            complete.extend_from_slice(&[1u8, 2, 3, 4]);
        }
        let decoded = decode_events(&complete).unwrap();
        assert_eq!(decoded.len(), 3);
        assert_eq!(decoded[1].shard_index, 1);
    }
    #[test]
    fn a_frame_whose_tail_shard_is_missing_fails_closed() {
        // 尾部缺片与中间缺片走的是**不同分支**：
        // 中间缺片会被「片序号不连续」抓住，尾部缺片只能靠「片数不足」抓住。
        // 两条防线都要在，否则「只丢了最后一片」的帧会被当成完整正文。
        let mut frame = Vec::new();
        frame.extend_from_slice(FRAME_MAGIC);
        frame.push(FRAME_FORMAT_VERSION);
        frame.extend_from_slice(&2u32.to_be_bytes());
        for shard_index in 0u32..2 {
            frame.extend_from_slice(&(shard_index as u64 + 1).to_be_bytes());
            frame.extend_from_slice(&7u32.to_be_bytes());
            frame.extend_from_slice(b"event-x");
            frame.extend_from_slice(&10u32.to_be_bytes());
            frame.extend_from_slice(b"artifact-x");
            frame.extend_from_slice(&1u64.to_be_bytes());
            frame.extend_from_slice(&shard_index.to_be_bytes());
            frame.extend_from_slice(&3u32.to_be_bytes());
            frame.extend_from_slice(&4u32.to_be_bytes());
            frame.extend_from_slice(&[1u8, 2, 3, 4]);
        }
        assert_eq!(
            decode_events(&frame).unwrap_err(),
            SegmentError::EnvelopeCorrupt,
        );
    }
    #[test]
    fn a_frame_with_a_duplicated_shard_index_fails_closed() {
        // 重复的片序号：两片都声称自己是第 0 片。
        // 「片数正好等于 count」这一条会放行它，所以必须有独立的序号连续性检查。
        let mut frame = Vec::new();
        frame.extend_from_slice(FRAME_MAGIC);
        frame.push(FRAME_FORMAT_VERSION);
        frame.extend_from_slice(&2u32.to_be_bytes());
        for (position, shard_index) in [0u32, 0u32].iter().enumerate() {
            frame.extend_from_slice(&(position as u64 + 1).to_be_bytes());
            frame.extend_from_slice(&7u32.to_be_bytes());
            frame.extend_from_slice(b"event-x");
            frame.extend_from_slice(&10u32.to_be_bytes());
            frame.extend_from_slice(b"artifact-x");
            frame.extend_from_slice(&1u64.to_be_bytes());
            frame.extend_from_slice(&shard_index.to_be_bytes());
            frame.extend_from_slice(&2u32.to_be_bytes());
            frame.extend_from_slice(&4u32.to_be_bytes());
            frame.extend_from_slice(&[1u8, 2, 3, 4]);
        }
        assert_eq!(
            decode_events(&frame).unwrap_err(),
            SegmentError::EnvelopeCorrupt,
        );
    }

    #[test]
    fn a_missing_shard_is_refused_instead_of_returning_a_partial_body() {
        // 缺片是最危险的状态：正文少了一半却看不出来。
        let events = vec![
            HistoryEvent {
                event_seq: 1,
                event_id: "event-x".to_owned(),
                artifact_id: "artifact-x".to_owned(),
                content_version: 1,
                shard_index: 0,
                shard_count: 3,
                payload: vec![1u8; 8],
            },
            HistoryEvent {
                event_seq: 2,
                event_id: "event-x".to_owned(),
                artifact_id: "artifact-x".to_owned(),
                content_version: 1,
                shard_index: 2,
                shard_count: 3,
                payload: vec![3u8; 8],
            },
        ];
        assert_eq!(
            validate_events(&events).unwrap_err(),
            SegmentError::EnvelopeCorrupt,
        );
    }

    #[test]
    fn shards_of_one_event_must_be_adjacent_and_must_agree_on_artifact_and_version() {
        // 片 0 与片 2 之间插了别的事件 ⇒ 分组被打断，拒绝。
        let interleaved = vec![
            HistoryEvent {
                event_seq: 1,
                event_id: "event-x".to_owned(),
                artifact_id: "artifact-x".to_owned(),
                content_version: 1,
                shard_index: 0,
                shard_count: 2,
                payload: vec![1u8; 8],
            },
            HistoryEvent {
                event_seq: 2,
                event_id: "event-y".to_owned(),
                artifact_id: "artifact-y".to_owned(),
                content_version: 1,
                shard_index: 0,
                shard_count: 1,
                payload: vec![9u8; 8],
            },
            HistoryEvent {
                event_seq: 3,
                event_id: "event-x".to_owned(),
                artifact_id: "artifact-x".to_owned(),
                content_version: 1,
                shard_index: 1,
                shard_count: 2,
                payload: vec![2u8; 8],
            },
        ];
        assert_eq!(
            validate_events(&interleaved).unwrap_err(),
            SegmentError::EnvelopeCorrupt,
        );

        // 同一 event_id 却声称不同的产物/版本 ⇒ 拒绝。
        let mismatched = vec![
            HistoryEvent {
                event_seq: 1,
                event_id: "event-x".to_owned(),
                artifact_id: "artifact-x".to_owned(),
                content_version: 1,
                shard_index: 0,
                shard_count: 2,
                payload: vec![1u8; 8],
            },
            HistoryEvent {
                event_seq: 2,
                event_id: "event-x".to_owned(),
                artifact_id: "artifact-other".to_owned(),
                content_version: 1,
                shard_index: 1,
                shard_count: 2,
                payload: vec![2u8; 8],
            },
        ];
        assert_eq!(
            validate_events(&mismatched).unwrap_err(),
            SegmentError::EnvelopeCorrupt,
        );
    }

    #[test]
    fn the_shard_plan_is_deterministic_for_the_same_payload() {
        let first = plan_shards(MAX_SHARD_BYTES * 3 + 7).unwrap();
        let second = plan_shards(MAX_SHARD_BYTES * 3 + 7).unwrap();
        assert_eq!(first, second);
        assert_eq!(first.shard_count, 4);
        // 空正文没有可切的东西。
        assert_eq!(plan_shards(0).unwrap_err(), SegmentError::InvalidIdentity);
    }

    #[test]
    fn a_payload_too_large_to_shard_is_refused_rather_than_allocating() {
        // 片数 × 片大小会撑爆内存：必须在分配之前就拒绝。
        let error = plan_shards(MAX_SHARD_BYTES * (MAX_SHARDS_PER_EVENT as usize + 1)).unwrap_err();
        assert_eq!(error, SegmentError::ShardLimitExceeded);
    }
    #[test]
    fn allocated_sequences_are_contiguous_and_ignore_the_callers_event_seq() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        // 调用方故意填了荒谬的序号：分配协议下必须被忽略。
        let mut events = batch(1, 2, "artifact-a", 16);
        events[0].event_seq = 999;
        events[1].event_seq = 1000;
        let receipt = store
            .allocate_and_append(
                &key,
                &AllocateRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 1,
                    history_policy_version: 1,
                    idempotency_id: "idem-1",
                    events: &events,
                },
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 1);
        assert_eq!(receipt.last_event_seq, 2);
        assert_eq!(receipt.next_event_seq, 3);
        assert_eq!(receipt.event_count, 2);
        assert!(!receipt.idempotent_replay);
        // 落盘的序号是分配的序号，不是调用方填的。
        let content = read(&store, &key).unwrap();
        assert_eq!(
            content
                .events
                .iter()
                .map(|e| e.event_seq)
                .collect::<Vec<_>>(),
            vec![1, 2]
        );
    }

    #[test]
    fn concurrent_appends_get_disjoint_sequence_ranges() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        // 同一运行必须用同一把项目密钥：密文段由项目密钥加密，
        // 换一把钥匙写进去的段读回来必然解不开。
        let key = DataKey::generate().unwrap();
        // 先占一段，让后续分配从已知位置开始。
        append(&store, &key, "idem-warm", &batch(1, 1, "artifact-warm", 16)).unwrap();

        let root = sandbox.root.join("store");
        let workers = 8;
        let mut handles = Vec::new();
        let shared_key = DataKey::from_slice(key.as_bytes()).unwrap();
        for index in 0..workers {
            let root = root.clone();
            let key = DataKey::from_slice(shared_key.as_bytes()).unwrap();
            handles.push(std::thread::spawn(move || {
                let store = SegmentStore::at_path(root, 64 * 1024 * 1024).unwrap();
                let events = batch(1, 1, "artifact-c", 16);
                store
                    .allocate_and_append(
                        &key,
                        &AllocateRequest {
                            project_id: PROJECT,
                            run_id: RUN,
                            authorization_version: 1,
                            history_policy_version: 1,
                            idempotency_id: &format!("idem-concurrent-{index}"),
                            events: &events,
                        },
                    )
                    .map(|receipt| (receipt.first_event_seq, receipt.last_event_seq))
            }));
        }
        let mut ranges = Vec::new();
        for handle in handles {
            ranges.push(handle.join().unwrap().unwrap());
        }
        // 每个并发调用都成功，没有一个撞上 SequenceConflict。
        assert_eq!(ranges.len(), workers);
        let mut starts: Vec<u64> = ranges.iter().map(|range| range.0).collect();
        starts.sort_unstable();
        // 序号区间互不重叠，且连成一片。
        assert_eq!(starts, vec![2, 3, 4, 5, 6, 7, 8, 9]);
        for range in &ranges {
            assert_eq!(range.1, range.0, "每个并发调用只占一个序号位");
        }
        // 落盘正文覆盖全部序号，没有重叠也没有空洞。
        let content = read(&store, &key).unwrap();
        let seqs: Vec<u64> = content.events.iter().map(|e| e.event_seq).collect();
        assert_eq!(seqs, vec![1, 2, 3, 4, 5, 6, 7, 8, 9]);
    }

    #[test]
    fn a_replayed_allocation_does_not_consume_new_sequence_numbers() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 2, "artifact-a", 16);
        let request = AllocateRequest {
            project_id: PROJECT,
            run_id: RUN,
            authorization_version: 1,
            history_policy_version: 1,
            idempotency_id: "idem-1",
            events: &events,
        };
        let first = store.allocate_and_append(&key, &request).unwrap();
        assert_eq!(first.first_event_seq, 1);
        assert!(!first.idempotent_replay);

        // 重放：同幂等标识同内容 → 成功，且不消耗新序号。
        let replay = store.allocate_and_append(&key, &request).unwrap();
        assert!(replay.idempotent_replay);
        assert_eq!(replay.first_event_seq, first.first_event_seq);
        assert_eq!(replay.segment_id, first.segment_id);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.next_event_seq, 3, "重放不得推进下一序号");
        assert_eq!(index.event_count, 2);

        // 同标识不同内容 → 冲突失败关闭。
        let other = batch(1, 2, "artifact-other", 16);
        let conflict = AllocateRequest {
            idempotency_id: "idem-1",
            events: &other,
            ..request
        };
        assert_eq!(
            store.allocate_and_append(&key, &conflict).unwrap_err(),
            SegmentError::IdempotencyConflict
        );
    }

    #[test]
    fn an_allocation_that_would_displace_another_run_is_refused() {
        // 序号是运行内单调的：调用方不能指定别人的序号位。
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 3, "artifact-a", 16)).unwrap();
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.next_event_seq, 4);
        // 分配协议下新事件只能接在 4，不会覆盖已有的 1..=3。
        let receipt = store
            .allocate_and_append(
                &key,
                &AllocateRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 1,
                    history_policy_version: 1,
                    idempotency_id: "idem-2",
                    events: &batch(99, 1, "artifact-b", 16),
                },
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 4);
        let content = read(&store, &key).unwrap();
        assert_eq!(
            content
                .events
                .iter()
                .map(|e| e.event_seq)
                .collect::<Vec<_>>(),
            vec![1, 2, 3, 4]
        );
    }
    #[test]
    fn allocations_never_overlap_the_sequence_numbers_already_published() {
        // 序号分配协议的**核心保证**：新分配只能接在已发布内容之后，
        // 绝不能覆盖已有序号。调用方即使填了越界序号也无效。
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-1", &batch(1, 3, "artifact-a", 16)).unwrap();
        // 调用方自称第 1 号（已被占用）。
        let mut events = batch(1, 1, "artifact-b", 16);
        events[0].event_seq = 1;
        let receipt = store
            .allocate_and_append(
                &key,
                &AllocateRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 1,
                    history_policy_version: 1,
                    idempotency_id: "idem-2",
                    events: &events,
                },
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 4, "必须接在已发布内容之后");
        assert_eq!(receipt.last_event_seq, 4);
        // 已有序号一个都没被覆盖。
        let content = read(&store, &key).unwrap();
        assert_eq!(
            content
                .events
                .iter()
                .map(|e| e.event_seq)
                .collect::<Vec<_>>(),
            vec![1, 2, 3, 4]
        );
        assert_eq!(content.events[0].artifact_id, "artifact-a");
    }
    /// 跨进程并发追加：证明序号分配不依赖进程内的共享状态。
    ///
    /// 线程级用例证明不了这一点——线程共享同一个 `SegmentStore`，进程闸门也是
    /// 进程内的。真正的对手是**另一个进程**：它有自己的闸门、自己的内存，
    /// 只靠运行目录里的 `lock` 文件与索引来协调。
    ///
    /// 做法：把当前测试二进制当作子进程重新执行，附带环境变量要求它只跑
    /// 这一条用例并追加一个事件；父进程并发拉起若干个这样的子进程。
    #[test]
    fn concurrent_appends_from_separate_processes_get_disjoint_ranges() {
        let child_mode = std::env::var("AGENTISLAND_XPROC_CHILD").is_ok();
        if child_mode {
            // 子进程：只做一次追加，然后把分到的序号写进输出文件。
            let root = PathBuf::from(std::env::var("AGENTISLAND_XPROC_ROOT").unwrap());
            let store = SegmentStore::at_path(root, 64 * 1024 * 1024).unwrap();
            let key = DataKey::from_slice(&hex_decode(
                &std::env::var("AGENTISLAND_XPROC_KEY").unwrap(),
            ))
            .unwrap();
            let events = batch(1, 1, "artifact-x", 16);
            let receipt = store
                .allocate_and_append(
                    &key,
                    &AllocateRequest {
                        project_id: PROJECT,
                        run_id: RUN,
                        authorization_version: 1,
                        history_policy_version: 1,
                        idempotency_id: &format!(
                            "idem-xproc-{}",
                            std::env::var("AGENTISLAND_XPROC_ID").unwrap()
                        ),
                        events: &events,
                    },
                )
                .unwrap();
            // 屏障：所有子进程都到齐后才一起动手，制造真正的竞争窗口。
            let barrier = std::env::var("AGENTISLAND_XPROC_BARRIER").unwrap();
            let ready = std::env::var("AGENTISLAND_XPROC_READY").unwrap();
            fs::write(&ready, b"ready").unwrap();
            let deadline = Instant::now() + Duration::from_secs(30);
            while !Path::new(&barrier).exists() {
                if Instant::now() > deadline {
                    panic!("屏障超时：其他子进程没到齐");
                }
                thread::sleep(Duration::from_millis(5));
            }
            let output = std::env::var("AGENTISLAND_XPROC_OUTPUT").unwrap();
            fs::write(output, format!("{}", receipt.first_event_seq)).unwrap();
            return;
        }

        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-warm", &batch(1, 1, "artifact-warm", 16)).unwrap();
        let store_root = sandbox.root.join("store");

        let barrier_path = sandbox.root.join("xproc-barrier");
        let ready_dir = sandbox.root.join("ready");
        fs::create_dir_all(&ready_dir).unwrap();
        let exe = std::env::current_exe().unwrap();
        let workers = 4;
        let mut children = Vec::new();
        let mut children_with_handles = Vec::new();
        let mut outputs = Vec::new();
        for index in 0..workers {
            let output = sandbox.root.join(format!("xproc-{index}.txt"));
            let ready_path = ready_dir.join(format!("ready-{index}"));
            let mut command = std::process::Command::new(&exe);
            command.env("AGENTISLAND_XPROC_BARRIER", &barrier_path);
            command.env("AGENTISLAND_XPROC_READY", &ready_path);
            command
                .arg("--exact")
                .arg("managed_run_history_segments::tests::concurrent_appends_from_separate_processes_get_disjoint_ranges")
                .arg("--nocapture")
                .env("AGENTISLAND_XPROC_CHILD", "1")
                .env("AGENTISLAND_XPROC_OUTPUT", &output)
                .env("AGENTISLAND_XPROC_ROOT", &store_root)
                .env("AGENTISLAND_XPROC_KEY", &hex_key(&key))
                .env("AGENTISLAND_XPROC_ID", index.to_string());
            let child = command.spawn().unwrap();
            children_with_handles.push(child.id());
            children.push(child);
            outputs.push(output);
        }
        // 四个子进程此刻应当**同时在跑**：逐个检查存活。
        // 若它们其实被串行化了，这条断言会立刻失败——否则这条用例只是
        // 「四个顺序调用」，证明不了并发。
        // 等所有子进程都到达屏障，再一起放行：这样竞争窗口是真的。
        let deadline = Instant::now() + Duration::from_secs(30);
        loop {
            let ready = fs::read_dir(&ready_dir)
                .map(|entries| entries.flatten().count())
                .unwrap_or(0);
            if ready >= workers {
                break;
            }
            if Instant::now() > deadline {
                panic!("子进程没能在超时前就位（{ready}/{workers}）");
            }
            thread::sleep(Duration::from_millis(5));
        }
        fs::write(&barrier_path, b"go").unwrap();
        let mut alive = 0usize;
        for pid in &children_with_handles {
            if process_alive(*pid) {
                alive += 1;
            }
        }
        assert!(
            alive >= 2,
            "至少要有两个子进程同时在跑，实际只有 {alive} 个——这条用例没测到并发"
        );
        for mut child in children {
            let status = child.wait().unwrap();
            assert!(status.success(), "子进程失败：{status}");
        }

        let mut starts: Vec<u64> = outputs
            .iter()
            .map(|path| {
                fs::read_to_string(path)
                    .unwrap()
                    .trim()
                    .parse::<u64>()
                    .unwrap()
            })
            .collect();
        starts.sort_unstable();
        assert_eq!(starts.len(), workers);
        for pair in starts.windows(2) {
            assert!(pair[0] < pair[1], "序号区间重叠：{starts:?}");
        }
    }
    /// 跨进程互斥的**确定性**证明：父进程先占住运行目录的锁，子进程必须等。
    ///
    /// 为什么不用「多个子进程并发追加后看序号是否重叠」来证明：那是概率性的。
    /// 实测把文件锁整个去掉，那种用例仍然全绿——因为每个追加只要亚毫秒，
    /// 四个进程根本撞不进去。测不出问题不等于没有问题。
    ///
    /// 这里改成可判定的等待：父进程持有锁期间子进程**必须**没有完成。
    #[test]
    fn a_second_process_cannot_enter_the_run_while_the_lock_is_held() {
        let child_mode = std::env::var("AGENTISLAND_XPROC_LOCK_CHILD").is_ok();
        if child_mode {
            let root = PathBuf::from(std::env::var("AGENTISLAND_XPROC_ROOT").unwrap());
            let store = SegmentStore::at_path(root, 64 * 1024 * 1024).unwrap();
            let key = DataKey::from_slice(&hex_decode(
                &std::env::var("AGENTISLAND_XPROC_KEY").unwrap(),
            ))
            .unwrap();
            // 告诉父进程「我马上要抢锁了」：没有这个信号，父进程无法区分
            // 「子进程被锁挡住」与「子进程还没启动完」——那样用例就测不出东西。
            fs::write(std::env::var("AGENTISLAND_XPROC_READY").unwrap(), b"ready").unwrap();
            let events = batch(1, 1, "artifact-lock", 16);
            let receipt = store
                .allocate_and_append(
                    &key,
                    &AllocateRequest {
                        project_id: PROJECT,
                        run_id: RUN,
                        authorization_version: 1,
                        history_policy_version: 1,
                        idempotency_id: "idem-lock-child",
                        events: &events,
                    },
                )
                .unwrap();
            fs::write(
                std::env::var("AGENTISLAND_XPROC_OUTPUT").unwrap(),
                format!("{}", receipt.first_event_seq),
            )
            .unwrap();
            return;
        }

        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        append(&store, &key, "idem-warm", &batch(1, 1, "artifact-warm", 16)).unwrap();
        let run_dir_path = run_dir(&store);
        let output = sandbox.root.join("lock-child.txt");

        let lock_path = run_dir_path.join("lock");
        let guard = fs::OpenOptions::new()
            .read(true)
            .write(true)
            .create(true)
            .truncate(false)
            .open(&lock_path)
            .unwrap();
        guard.try_lock().unwrap();

        let ready = sandbox.root.join("lock-child-ready.txt");
        let exe = std::env::current_exe().unwrap();
        let mut child = std::process::Command::new(&exe)
            .arg("--exact")
            .arg("managed_run_history_segments::tests::a_second_process_cannot_enter_the_run_while_the_lock_is_held")
            .arg("--nocapture")
            .env("AGENTISLAND_XPROC_LOCK_CHILD", "1")
            .env("AGENTISLAND_XPROC_OUTPUT", &output)
            .env("AGENTISLAND_XPROC_READY", &ready)
            .env("AGENTISLAND_XPROC_ROOT", &sandbox.root.join("store"))
            .env("AGENTISLAND_XPROC_KEY", &hex_key(&key))
            .stdout(std::process::Stdio::null())
            .stderr(std::process::Stdio::null())
            .spawn()
            .unwrap();

        // 持锁期间子进程必须完成不了。等待要长于子进程启动时间，结论才可靠。
        std::thread::sleep(Duration::from_millis(600));
        assert!(
            !output.exists(),
            "父进程还占着锁，子进程就已经写完了——跨进程互斥没有生效"
        );

        // 放锁之后子进程必须能进去并完成。
        drop(guard);
        let status = child.wait().unwrap();
        assert!(status.success(), "子进程失败：{status}");
        assert!(output.exists(), "放锁后子进程仍没完成");
    }
    #[test]
    fn turning_history_capture_off_stops_writes_even_though_the_index_still_matches() {
        // 这是上一轮遗留的缝：索引只记「这段历史是用哪版写的」，
        // 它不会因为用户后来关掉采集而变化。只要凭据仍与索引版本一致，
        // 旧凭据就能一直写下去——除非写入前拿**当前**策略再核一次。
        use crate::managed_run_authorization::{
            ProjectAuthorization, RunRole, RunTarget, VerifiedRunner,
        };
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let mut project = ProjectAuthorization::new(PROJECT).unwrap();
        let runner = VerifiedRunner::for_tests("runner-1", 1);
        project.grant_runner(RunRole::Executor, &runner).unwrap();
        project.set_enabled(true).unwrap();
        project.set_history_capture_enabled(true).unwrap();
        let target = RunTarget::new(PROJECT, "task-1", RUN).unwrap();
        let authorization = project
            .authorize_run(target.clone(), RunRole::Executor, &runner, 1)
            .unwrap();
        let grant = authorization
            .grant_history_write(&project, &target, &runner, 1)
            .unwrap();
        store
            .append_under_grant(
                &key,
                &grant,
                &project,
                "idem-off-1",
                &batch(1, 1, "artifact-h", 16),
            )
            .unwrap();

        // 用户关掉采集：策略版本前进。索引里的版本还是老的，与凭据一致。
        project.set_history_capture_enabled(false).unwrap();
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(
            index.history_policy_version,
            grant.history_policy_version(),
            "索引仍与旧凭据一致——这正是为什么只靠索引拦不住"
        );

        // 但带上当前策略后就拦得住了：旧凭据作废。
        assert_eq!(
            store
                .append_under_grant(
                    &key,
                    &grant,
                    &project,
                    "idem-off-2",
                    &batch(2, 1, "artifact-h", 16)
                )
                .unwrap_err(),
            SegmentError::PolicyChanged
        );
        // 索引没有被这次拒绝改写。
        let after = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(after.event_count, 1);
        assert_eq!(after.revision, index.revision);
    }
    #[test]
    fn writing_under_a_grant_uses_the_grant_versions_and_keeps_them_consistent() {
        use crate::managed_run_authorization::{
            ProjectAuthorization, RunRole, RunTarget, VerifiedRunner,
        };
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();

        // 授权侧：先授执行权，再打开历史采集（ADR 0041 的默认关闭口径）。
        let mut project = ProjectAuthorization::new(PROJECT).unwrap();
        let runner = VerifiedRunner::for_tests("runner-1", 1);
        project.grant_runner(RunRole::Executor, &runner).unwrap();
        project.set_enabled(true).unwrap();
        project.set_history_capture_enabled(true).unwrap();
        let target = RunTarget::new(PROJECT, "task-1", RUN).unwrap();
        let authorization = project
            .authorize_run(target.clone(), RunRole::Executor, &runner, 1)
            .unwrap();
        let grant = authorization
            .grant_history_write(&project, &target, &runner, 1)
            .unwrap();

        // 凭据把项目、运行与两个版本都带进来，调用方不用也不能自报。
        let receipt = store
            .append_under_grant(
                &key,
                &grant,
                &project,
                "idem-grant-1",
                &batch(1, 2, "artifact-g", 16),
            )
            .unwrap();
        assert_eq!(receipt.first_event_seq, 1);
        let index = store
            .load_index(&run_dir(&store), PROJECT, RUN)
            .unwrap()
            .unwrap();
        assert_eq!(index.authorization_version, grant.authorization_version());
        assert_eq!(index.history_policy_version, grant.history_policy_version());

        // 同一份凭据可以继续写：索引里的版本与它一致。
        let second = store
            .append_under_grant(
                &key,
                &grant,
                &project,
                "idem-grant-2",
                &batch(3, 1, "artifact-g", 16),
            )
            .unwrap();
        assert_eq!(second.first_event_seq, 3);

        // 换成**别的版本**的凭据必须被拒：存储层保证「同一运行的所有段
        // 都钉在同一个授权/策略版本上」，不允许中途换版本继续写。
        let other = project
            .authorize_run(target.clone(), RunRole::Executor, &runner, 1)
            .unwrap();
        project.set_history_capture_enabled(false).unwrap();
        project.set_history_capture_enabled(true).unwrap();
        let bumped = project
            .authorize_run(target.clone(), RunRole::Executor, &runner, 1)
            .unwrap();
        let bumped_grant = bumped
            .grant_history_write(&project, &target, &runner, 1)
            .unwrap();
        assert_ne!(
            bumped_grant.history_policy_version(),
            grant.history_policy_version()
        );
        assert_eq!(
            store
                .append_under_grant(
                    &key,
                    &bumped_grant,
                    &project,
                    "idem-grant-3",
                    &batch(4, 1, "artifact-g", 16)
                )
                .unwrap_err(),
            SegmentError::PolicyChanged
        );
        let _ = other;
    }

    #[test]
    fn segment_identity_fields_are_not_interchangeable() {
        let key = DataKey::generate().unwrap();
        let base = SegmentIdentity {
            project_id: PROJECT.to_owned(),
            run_id: RUN.to_owned(),
            segment_id: "a".repeat(32),
            first_event_seq: 1,
            last_event_seq: 2,
            authorization_version: 1,
            history_policy_version: 1,
            idempotency_id: "idem-1".to_owned(),
        };
        let envelope = seal_segment(&key, &base, b"frame").unwrap();
        assert_eq!(
            open_segment(&key, &base, &envelope).unwrap().as_slice(),
            b"frame"
        );
        let mut swapped = base.clone();
        swapped.segment_id = "b".repeat(32);
        assert_eq!(
            open_segment(&key, &swapped, &envelope).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut swapped = base.clone();
        swapped.first_event_seq = 2;
        swapped.last_event_seq = 3;
        assert_eq!(
            open_segment(&key, &swapped, &envelope).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut swapped = base.clone();
        swapped.authorization_version = 2;
        assert_eq!(
            open_segment(&key, &swapped, &envelope).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut swapped = base.clone();
        swapped.history_policy_version = 2;
        assert_eq!(
            open_segment(&key, &swapped, &envelope).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut swapped = base.clone();
        swapped.idempotency_id = "idem-2".to_owned();
        assert_eq!(
            open_segment(&key, &swapped, &envelope).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut swapped = base.clone();
        swapped.run_id = "run-0002".to_owned();
        assert_eq!(
            open_segment(&key, &swapped, &envelope).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        // 内容封装（AIHM）不能被段解封函数打开，反之亦然。
        assert_eq!(
            open_segment(&key, &base, b"AIHM\x01rest").unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        // 空身份与零版本一律拒绝。
        let mut invalid = base.clone();
        invalid.idempotency_id.clear();
        assert_eq!(
            seal_segment(&key, &invalid, b"frame").unwrap_err(),
            SegmentError::InvalidIdentity
        );
        let mut invalid = base.clone();
        invalid.authorization_version = 0;
        assert_eq!(
            seal_segment(&key, &invalid, b"frame").unwrap_err(),
            SegmentError::InvalidIdentity
        );
        // 篡改 nonce/tag 后认证失败。
        let mut broken = envelope.clone();
        let nonce_index = SEGMENT_MAGIC.len() + 1;
        broken[nonce_index] ^= 0xff;
        assert_eq!(
            open_segment(&key, &base, &broken).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        assert_eq!(
            open_segment(&key, &base, &envelope[..SEGMENT_HEADER_LEN]).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
    }

    #[test]
    fn invalid_identities_and_frames_are_refused_before_anything_is_written() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let events = batch(1, 1, "artifact-a", 8);
        let mut request = AppendRequest {
            project_id: "not-a-uuid",
            run_id: RUN,
            authorization_version: 1,
            history_policy_version: 1,
            idempotency_id: "idem-1",
            events: &events,
        };
        assert_eq!(
            store.append(&key, &request).unwrap_err(),
            SegmentError::InvalidIdentity
        );
        request.project_id = PROJECT;
        request.run_id = "../escape";
        assert_eq!(
            store.append(&key, &request).unwrap_err(),
            SegmentError::InvalidIdentity
        );
        request.run_id = RUN;
        request.idempotency_id = "";
        assert_eq!(
            store.append(&key, &request).unwrap_err(),
            SegmentError::InvalidIdentity
        );
        request.idempotency_id = "idem-1";
        let empty: Vec<HistoryEvent> = Vec::new();
        let mut empty_request = request.clone();
        empty_request.events = &empty;
        assert_eq!(
            store.append(&key, &empty_request).unwrap_err(),
            SegmentError::InvalidIdentity
        );
        let mut broken = events.clone();
        broken[0].shard_index = 1;
        broken[0].shard_count = 1;
        let mut broken_request = request.clone();
        broken_request.events = &broken;
        assert_eq!(
            store.append(&key, &broken_request).unwrap_err(),
            SegmentError::InvalidIdentity
        );
        // 帧自检：魔数、版本、截断、多余尾字节都失败关闭。
        let frame = encode_events(&events).unwrap();
        assert_eq!(decode_events(&frame).unwrap(), events);
        assert_eq!(
            decode_events(b"AIHX").unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut wrong_version = frame.clone();
        wrong_version[FRAME_MAGIC.len()] = 9;
        assert_eq!(
            decode_events(&wrong_version).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        assert_eq!(
            decode_events(&frame[..frame.len() - 1]).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        let mut extra = frame.clone();
        extra.push(0);
        assert_eq!(
            decode_events(&extra).unwrap_err(),
            SegmentError::EnvelopeCorrupt
        );
        // 拒绝路径没有留下任何索引或段文件。
        assert!(!run_dir(&store).join("index.json").exists());
        assert_eq!(
            fs::read_dir(run_dir(&store).join("segments"))
                .map(|entries| entries.count())
                .unwrap_or(0),
            0
        );
    }

    #[test]
    fn the_store_serializes_writers_through_the_run_lock() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let dir = run_dir(&store);
        store.ensure_run_dirs(&dir).unwrap();
        let guard = store.acquire_lock(&dir).unwrap();
        let root = sandbox.root.join("store");
        let worker = std::thread::spawn(move || {
            let store = SegmentStore::at_path(root, 64 * 1024 * 1024).unwrap();
            let key = DataKey::generate().unwrap();
            let events = batch(1, 1, "artifact-a", 8);
            let result = store.append(
                &key,
                &AppendRequest {
                    project_id: PROJECT,
                    run_id: RUN,
                    authorization_version: 1,
                    history_policy_version: 1,
                    idempotency_id: "idem-lock",
                    events: &events,
                },
            );
            result.is_ok()
        });
        std::thread::sleep(Duration::from_millis(150));
        assert!(!worker.is_finished());
        drop(guard);
        assert!(worker.join().unwrap());
    }

    #[cfg(unix)]
    #[test]
    fn every_published_file_is_private_to_the_user() {
        use std::os::unix::fs::PermissionsExt;
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let receipt = append(&store, &key, "idem-1", &batch(1, 1, "artifact-a", 8)).unwrap();
        let mut paths = vec![
            run_dir(&store).join("index.json"),
            run_dir(&store)
                .join("segments")
                .join(format!("{}.seg", receipt.segment_id)),
            run_dir(&store).join("lock"),
        ];
        for path in paths.drain(..) {
            let mode = fs::metadata(&path).unwrap().permissions().mode();
            assert_eq!(mode & 0o777, 0o600, "{}", path.display());
        }
        // 段文件里不能出现明文载荷。
        let envelope = fs::read(
            run_dir(&store)
                .join("segments")
                .join(format!("{}.seg", receipt.segment_id)),
        )
        .unwrap();
        assert!(!envelope.windows(11).any(|window| window == b"artifact-a"));
    }

    #[test]
    fn recovery_rolls_forward_contiguous_intents_in_sequence_order() {
        let sandbox = Sandbox::new();
        let store = sandbox.store(64 * 1024 * 1024);
        let key = DataKey::generate().unwrap();
        let dir = run_dir(&store);
        store.ensure_run_dirs(&dir).unwrap();

        // 两段都在索引提交之前中断：目录遍历顺序不代表序号顺序，恢复必须按序号结算。
        let mut ids = Vec::new();
        for (index, start) in [1u64, 3u64].into_iter().enumerate() {
            let events = batch(start, 2, "artifact-a", 32);
            let plaintext = encode_events(&events).unwrap();
            let content_digest = sha256_hex(&plaintext);
            let segment_id = format!("{:032x}", index + 1);
            let identity = SegmentIdentity {
                project_id: PROJECT.to_owned(),
                run_id: RUN.to_owned(),
                segment_id: segment_id.clone(),
                first_event_seq: start,
                last_event_seq: start + 1,
                authorization_version: 1,
                history_policy_version: 1,
                idempotency_id: format!("idem-{start}"),
            };
            let envelope = seal_segment(&key, &identity, &plaintext).unwrap();
            let intent = JournalIntent {
                format_version: INTENT_FORMAT_VERSION,
                project_id: PROJECT.to_owned(),
                run_id: RUN.to_owned(),
                segment_id: segment_id.clone(),
                idempotency_id: identity.idempotency_id.clone(),
                first_event_seq: start,
                last_event_seq: start + 1,
                event_count: 2,
                logical_bytes: plaintext.len() as u64,
                cipher_bytes: envelope.len() as u64,
                content_digest,
                cipher_digest: sha256_hex(&envelope),
                authorization_version: 1,
                history_policy_version: 1,
            };
            store.write_intent(&dir, &intent).unwrap();
            fs::write(SegmentStore::segment_path(&dir, &segment_id), &envelope).unwrap();
            ids.push(segment_id);
        }

        let report = store.recover(&key, PROJECT, RUN).unwrap();
        assert_eq!(report.rolled_forward, ids);
        assert!(report.quarantined.is_empty());
        assert!(report.problems.is_empty());
        assert!(journal_ids(&store).is_empty());
        let content = read(&store, &key).unwrap();
        assert_eq!(content.events.len(), 4);
        assert_eq!(
            content
                .events
                .iter()
                .map(|event| event.event_seq)
                .collect::<Vec<_>>(),
            vec![1, 2, 3, 4]
        );
        // 结算之后照常追加：序号从 5 开始。
        let receipt = append(&store, &key, "idem-5", &batch(5, 1, "artifact-a", 8)).unwrap();
        assert_eq!(receipt.first_event_seq, 5);
    }
}

/// Opt-in, synthetic-only measurement for the segment/index transaction.
/// It writes only under a fresh temporary directory with a generated key and
/// reports aggregate counts/bytes/timings — never payloads, IDs, or paths.
///
/// Declared limits (kept identical to the content-envelope measurement):
/// parent-directory fsync and hard power-loss durability are not measured, the
/// synthetic trace is not a real TASK-03 run, and whole-application memory is
/// not measured — only this process's peak RSS delta across each profile.
#[cfg(all(test, target_os = "macos"))]
mod measurement {
    use super::*;
    use std::fs;
    use std::os::unix::fs::MetadataExt;
    use std::path::PathBuf;
    use std::time::{SystemTime, UNIX_EPOCH};

    const PROJECT: &str = "3c9a2f4e-5b6d-4c8e-9a1f-2d3e4f5a6b7c";
    const TRACE_BYTES: usize = 8 * 1024 * 1024;
    const EVENT_BYTES: usize = 4 * 1024;

    struct Scratch(PathBuf);

    impl Scratch {
        fn new() -> Self {
            let nonce = SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .expect("clock is after Unix epoch")
                .as_nanos();
            let path = std::env::temp_dir().join(format!(
                "agentisland-segment-measure-{}-{nonce}",
                std::process::id()
            ));
            fs::create_dir(&path).expect("create isolated measurement directory");
            Self(path)
        }
    }

    impl Drop for Scratch {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn peak_rss_bytes() -> u64 {
        let mut usage = std::mem::MaybeUninit::<libc::rusage>::uninit();
        // SAFETY: getrusage only writes into the provided buffer.
        let status = unsafe { libc::getrusage(libc::RUSAGE_SELF, usage.as_mut_ptr()) };
        if status != 0 {
            return 0;
        }
        // SAFETY: status == 0 means the kernel initialized the struct.
        let usage = unsafe { usage.assume_init() };
        // macOS reports ru_maxrss in bytes; Linux reports KiB. This module is macOS-only.
        u64::try_from(usage.ru_maxrss).unwrap_or(0)
    }

    fn allocated_bytes(path: &Path) -> u64 {
        fs::metadata(path)
            .map(|metadata| metadata.blocks().saturating_mul(512))
            .unwrap_or(0)
    }

    fn event(seq: u64) -> HistoryEvent {
        HistoryEvent {
            event_seq: seq,
            event_id: format!("evt-{seq:06}"),
            artifact_id: format!("artifact-{}", seq % 8),
            content_version: 1,
            shard_index: 0,
            shard_count: 1,
            payload: vec![(seq % 251) as u8; EVENT_BYTES],
        }
    }

    #[test]
    #[ignore = "Opt-in synthetic segment measurement; reads and writes no user history"]
    fn measure_synthetic_segment_index_transaction() {
        let events_per_segment = [(65_536usize, 16u64), (262_144, 64), (1_048_576, 256)];
        let key = DataKey::generate().expect("synthetic key");
        let scratch = Scratch::new();
        let baseline_rss = peak_rss_bytes();
        let mut profiles = Vec::new();
        for (profile_index, (segment_plaintext_bytes, events_per_segment)) in
            events_per_segment.into_iter().enumerate()
        {
            let root = scratch.0.join(format!("profile-{profile_index}"));
            fs::create_dir(&root).expect("create profile directory");
            let store = SegmentStore::at_path(root.join("store"), u64::MAX).expect("store");
            let run_id = format!("synthetic-run-{profile_index}");
            let total_segments = (TRACE_BYTES as u64).div_ceil(segment_plaintext_bytes as u64);
            let total_events = total_segments * events_per_segment;
            let mut next_seq = 1u64;
            let mut append_ms = Vec::with_capacity(total_segments as usize);
            let mut append_bytes = 0u64;
            let mut index_write_bytes = 0u64;
            let run_dir_probe = store.run_dir(PROJECT, &run_id).expect("run directory");
            for segment_index in 0..total_segments {
                let events = (0..events_per_segment)
                    .map(|_| {
                        let event = event(next_seq);
                        next_seq += 1;
                        event
                    })
                    .collect::<Vec<_>>();
                let started = Instant::now();
                let receipt = store
                    .append(
                        &key,
                        &AppendRequest {
                            project_id: PROJECT,
                            run_id: &run_id,
                            authorization_version: 1,
                            history_policy_version: 1,
                            idempotency_id: &format!("synthetic-idem-{segment_index}"),
                            events: &events,
                        },
                    )
                    .expect("append synthetic segment");
                append_ms.push(started.elapsed().as_secs_f64() * 1_000.0);
                append_bytes = append_bytes.saturating_add(receipt.cipher_bytes);
                // 索引每次追加都整体原子替换：累计值就是索引写放大。
                // ADR 0045 把「是否需要分片或增量索引」挂在这组数字上。
                index_write_bytes = index_write_bytes.saturating_add(
                    fs::metadata(run_dir_probe.join("index.json"))
                        .map(|metadata| metadata.len())
                        .unwrap_or(0),
                );
            }
            let run_dir = store.run_dir(PROJECT, &run_id).expect("run directory");
            let started = Instant::now();
            let content = store
                .read_run(&key, PROJECT, &run_id, 1, 1)
                .expect("read synthetic run");
            let read_ms = started.elapsed().as_secs_f64() * 1_000.0;
            assert_eq!(content.events.len() as u64, total_events);
            let started = Instant::now();
            let manifest = store
                .backup_manifest(PROJECT, &run_id)
                .expect("synthetic backup manifest");
            let manifest_ms = started.elapsed().as_secs_f64() * 1_000.0;
            let index_bytes = fs::metadata(run_dir.join("index.json"))
                .map(|metadata| metadata.len())
                .unwrap_or(0);
            let manifest_bytes = serde_json::to_vec(&serde_json::json!({
                "entries": manifest.entries.len(),
                "total_cipher_bytes": manifest.total_cipher_bytes,
            }))
            .map(|bytes| bytes.len() as u64)
            .unwrap_or(0);
            let segments_dir = run_dir.join("segments");
            let mut segment_files = 0u64;
            let mut allocated = 0u64;
            for entry in fs::read_dir(&segments_dir).expect("segments directory") {
                let path = entry.expect("segment entry").path();
                segment_files = segment_files.saturating_add(1);
                allocated = allocated.saturating_add(allocated_bytes(&path));
            }
            allocated = allocated.saturating_add(allocated_bytes(&run_dir.join("index.json")));
            let median = {
                let mut samples = append_ms.clone();
                samples.sort_by(f64::total_cmp);
                samples[samples.len() / 2]
            };
            profiles.push(serde_json::json!({
                "profile_plaintext_bytes": segment_plaintext_bytes,
                "events_per_segment": events_per_segment,
                "trace_plaintext_bytes": TRACE_BYTES,
                "segment_files": segment_files,
                "total_events": content.events.len(),
                "stored_cipher_bytes": append_bytes,
                "allocated_bytes": allocated,
                "allocation_overhead_bytes": allocated.saturating_sub(append_bytes),
                "index_bytes": index_bytes,
                "index_write_bytes_total": index_write_bytes,
                "index_write_amplification": index_write_bytes as f64 / append_bytes.max(1) as f64,
                "backup_manifest_estimate_bytes": manifest_bytes,
                "append_median_ms": median,
                "append_total_ms": append_ms.iter().sum::<f64>(),
                "read_reassembly_ms": read_ms,
                "backup_manifest_ms": manifest_ms,
                // ru_maxrss is a process-lifetime high-water mark, so this is the
                // cumulative peak above the pre-measurement baseline, not a
                // per-profile isolated delta.
                "peak_rss_above_baseline_bytes": peak_rss_bytes().saturating_sub(baseline_rss),
            }));
        }
        // 索引写放大随段数增长：ADR 0045 把「是否需要分片或增量索引」挂在这组数字上。
        // 固定 64 KiB 段、每段 16 条事件，只改变段数，看放大比例怎么走。
        let mut scaling = Vec::new();
        for segment_target in [16u64, 32, 64, 128] {
            let root = scratch.0.join(format!("scaling-{segment_target}"));
            fs::create_dir(&root).expect("create scaling directory");
            let store = SegmentStore::at_path(root.join("store"), u64::MAX).expect("store");
            let run_id = format!("scaling-run-{segment_target}");
            let run_dir = store.run_dir(PROJECT, &run_id).expect("run directory");
            let mut next_seq = 1u64;
            let mut stored = 0u64;
            let mut index_written = 0u64;
            for segment_index in 0..segment_target {
                let events = (0..16u64)
                    .map(|_| {
                        let event = event(next_seq);
                        next_seq += 1;
                        event
                    })
                    .collect::<Vec<_>>();
                let receipt = store
                    .append(
                        &key,
                        &AppendRequest {
                            project_id: PROJECT,
                            run_id: &run_id,
                            authorization_version: 1,
                            history_policy_version: 1,
                            idempotency_id: &format!("scaling-idem-{segment_index}"),
                            events: &events,
                        },
                    )
                    .expect("append scaling segment");
                stored = stored.saturating_add(receipt.cipher_bytes);
                index_written = index_written.saturating_add(
                    fs::metadata(run_dir.join("index.json"))
                        .map(|metadata| metadata.len())
                        .unwrap_or(0),
                );
            }
            scaling.push(serde_json::json!({
                "segments": segment_target,
                "stored_cipher_bytes": stored,
                "index_write_bytes_total": index_written,
                "index_write_amplification": index_written as f64 / stored.max(1) as f64,
            }));
        }
        println!(
            "{}",
            serde_json::to_string_pretty(&serde_json::json!({
                "measurement": "managed_run_history_segments",
                "build_profile": "debug (cargo test default); ratios matter more than absolute times",
                "event_payload_bytes": EVENT_BYTES,
                "profiles": profiles,
                "index_write_scaling": scaling,
                "unmeasured": [
                    "parent-directory fsync and hard power-loss durability",
                    "real TASK-03 authorization issuance and runner identity handshake",
                    "whole-application RSS",
                    "backup archive copy and encrypted backup publication"
                ],
            }))
            .expect("serialize measurement")
        );
    }
}
