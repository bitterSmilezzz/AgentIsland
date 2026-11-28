use crate::cost;
use crate::models::{ModelUsage, SessionSchema, TokenReport, TokenUsage};
use crate::session;
use crate::sqlite;
use crate::usage_context::{Counts, Cursor, Fact};
use serde_json::Value;
use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{SystemTime, UNIX_EPOCH};

/// Token 用量监控：只读解析会话 JSONL 的结构化 usage 字段
/// （净消耗口径，不含缓存读取），文件指纹增量缓存。
pub struct TokenUsageMonitor {
    states: HashMap<String, FileState>,
    charged_payload: usize,
    cache_budget: usize,
    access_clock: u64,
    transient_key: Option<String>,
    /// 当轮跨文件归并工作集，仅 Codex response_id 具有强身份。
    /// 两个扫描入口均独立重建，并在返回前释放全部键与桶容量。
    scan_index: HashMap<ResponseId, ScanResponse>,
    /// 最近完成扫描的键数，诊断只保留标量，不保留扫描工作集。
    last_cross_file_keys: usize,
    scan_active: bool,
}

const CACHE_BUDGET_BYTES: usize = 16 * 1024 * 1024;
const MAX_CACHED_FILES: usize = 8000;

/// A conservative policy charge for the table's capacity, including slack and
/// control/alignment allowance. This is not an allocator or OS memory metric.
fn table_charge<K, V>(capacity: usize) -> usize {
    capacity
        .saturating_mul(std::mem::size_of::<(K, V)>() + std::mem::size_of::<usize>())
        .saturating_mul(2)
}

fn add_model_amounts(
    models: &mut HashMap<String, (i64, f64)>,
    model: &str,
    tokens: i64,
    cost: f64,
) {
    if let Some(value) = models.get_mut(model) {
        value.0 += tokens;
        value.1 += cost;
    } else {
        models.insert(model.to_owned(), (tokens, cost));
    }
}

/// 明细保留窗口。**70 天不是拍的**：分析页最宽 30 天，那一档还要往前读同样长的
/// 「上一周期」做对比，所以取 2×最宽档 + 10 天余量（余量免得刚好掉出边界的明细
/// 被反复折出/折回，折回要重读整份文件）。与 Swift `detailRetention` 同一个数。
const RETENTION_MS: i64 = 70 * 86_400_000;

/// 单文件明细条数硬上限（与 Swift `maxDetailEventsPerFile` 同值）。触顶时折掉**最早**的一段：
/// 明细有界，累计不受影响。
const MAX_DETAIL_PER_FILE: usize = 20_000;

/// 单文件的（类型, 时间, 大小）。**三者任一变化都要重判怎么读**：
/// 只看「变小了」会漏掉等长的原地重写（日志轮转、备份恢复都是这个形状），
/// 只看大小会漏掉「同名同长但换了内容」。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct Stamp {
    inode: u64,
    mtime_ns: i64,
    size: u64,
}

fn stamp_of(path: &Path) -> Option<Stamp> {
    let meta = fs::metadata(path).ok()?;
    #[cfg(unix)]
    let inode = {
        use std::os::unix::fs::MetadataExt;
        meta.ino()
    };
    #[cfg(not(unix))]
    let inode = 0u64;
    let mtime_ns = meta
        .modified()
        .ok()
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_nanos() as i64)
        .unwrap_or(0);
    Some(Stamp {
        inode,
        mtime_ns,
        size: meta.len(),
    })
}

/// 明细沿用净用量与费用，匹配的会话上下文只保留共享引用。
struct Entry {
    ts: i64,
    model: Arc<str>,
    tokens: i64,
    cost: f64,
    context: Option<Arc<Fact>>,
    /// 跨文件归并身份。`None` = 本条不参与跨文件归并（绝大多数方言都是）。
    /// 文件内的物理兜底键仍只存在 `FileState::seen_ids` 里，不进这里——那条键带
    /// 完整文件路径，逐条存进明细会把常驻内存推高一截。
    identity: Option<ResponseId>,
}

/// 「一次实际请求」的响应身份。**只有拿到生产者契约的字段才配进这里。**
///
/// 当前唯一成员是 Codex `payload.response_id`：上游协议（固定提交 b6e8a2e）承诺
/// "Exact usage and metadata reported by one upstream Responses API completion.
///  Unlike TokenCountEvent, this is not accumulated, estimated, or replayed."
/// 本机 5 份文件 7955 条记录 7955 个不同 id 也印证。
///
/// 其余方言的 id 字段**刻意不进**：Claude 的 `message.id`/`uuid`（本机无语料、官方
/// 契约未取证）、ZCode 的 `requestId`（有 `attempt` 字段，无证据）、WorkBuddy 的
/// `doc.id`（同一 `conversationRequestId` 下挂上百行 usage）都只能证明「这一行」或
/// 「这一次意图」，不能证明「一次计费调用」。把它们升级成强身份会把两次真实请求合并
/// 成一次——静默少计比重复多计更坏。要加入新方言，先拿契约取证。
#[derive(Clone, PartialEq, Eq, Hash, Debug)]
struct ResponseId(String);

struct ScanResponse {
    ts: i64,
    tokens: i64,
    context: Option<Arc<Fact>>,
    retained: bool,
}

#[derive(Default)]
struct FileState {
    retained_charge: usize,
    last_used: u64,
    /// 上一次读完之后文件的标识
    stamp: Option<Stamp>,
    /// 窗口内的明细（≤ RETENTION_MS，且 ≤ MAX_DETAIL_PER_FILE 条）
    entries: Vec<Entry>,
    /// 折入合计：掉出窗口或被上限裁掉的那部分。
    /// **累计 = rolled + Σentries** —— 「折入保和」因此是结构上成立的，
    /// 而不是靠两处加减互相对齐（旧实现用累加器，文件被整体重写时会把同一批再加一遍）。
    rolled_tokens: i64,
    rolled_cost: f64,
    /// 折入条数。**非零 ⇒ 不许增量续读**：折入的去重看不见已经折掉的那段键。
    rolled_count: i64,
    rolled_models: HashMap<String, (i64, f64)>,
    /// 增量续读用的去重键。resume/fork 会把同一响应在同一份文件里抄第二遍，
    /// 不挡就会计两次。只在 `rolled_count == 0` 期间保留——一旦有折入就每轮整份重读、
    /// 当轮内去重，这个集合随之清空（内存也就有界了）。
    seen_ids: HashMap<String, usize>,
    model_names: HashMap<String, Arc<str>>,
    context: Cursor,
    /// 上次是否停在整行边界上。false 时不许增量续读（否则半个 JSON 行会被跳过去）。
    ended_with_newline: bool,
    /// Streaming sources revise earlier calls; changed files must rebuild before folding.
    revisable_usage: bool,
    /// 归并结果依赖本轮文件集合，不能复用上轮已过滤的明细或折入合计。
    cross_file_usage: bool,
    /// 见过的响应记录条数（含重复）。**尝试账目**的分子：一条记录 = 一次尝试。
    records_seen: u64,
    /// 因同一响应 id 被判为重复而**跳过**的条数（resume/fork 重抄、重试）。
    /// 用量只计一次，但次数要照实记——否则「尝试数」会等于「请求数」，重试就看不见了。
    duplicates_skipped: u64,
}

/// 尝试账目：请求与尝试分开计数。
///
/// * `records` = 见过的响应记录数（一次尝试一条）
/// * `requests` = 不同的响应 id 数（去重后的真实请求量，也就是计费口径）
/// * `duplicates` = 被判重复而跳过的条数 = `records - requests`
///
/// 三者必须满足 `requests + duplicates == records`：这条恒等式就是「不双计」的可核对形式。
#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AttemptLedger {
    pub records: u64,
    pub requests: u64,
    pub duplicates: u64,
}

impl FileState {
    fn payload_charge(&self, path_bytes: usize) -> usize {
        let mut facts = HashSet::new();
        let mut models = HashSet::new();
        let model_bytes: usize = self
            .entries
            .iter()
            .map(|entry| &entry.model)
            .chain(self.model_names.values())
            .filter(|model| models.insert(Arc::as_ptr(model) as *const ()))
            .map(|model| model.len() + 2 * std::mem::size_of::<usize>())
            .sum();
        path_bytes
            + self.entries.capacity() * std::mem::size_of::<Entry>()
            + self.entries.iter().map(|entry| {
                entry.context.as_ref().map_or(0, |fact| {
                    if facts.insert(Arc::as_ptr(fact)) { fact.cache_charge() } else { 0 }
                })
            }).sum::<usize>()
            + table_charge::<String, usize>(self.seen_ids.capacity())
            + self.seen_ids.keys().map(String::capacity).sum::<usize>()
            + table_charge::<String, (i64, f64)>(self.rolled_models.capacity())
            + self.rolled_models.keys().map(String::capacity).sum::<usize>()
            + table_charge::<String, Arc<str>>(self.model_names.capacity())
            + self.model_names.keys().map(String::capacity).sum::<usize>()
            + model_bytes
            + self.context.cache_heap_charge()
            // 明细里的响应身份：随窗口折入而消失，随 LRU 驱逐而释放。
            // 本机 1.4 万条 × 平均 52B ≈ 0.7 MiB，相对 16 MiB 预算可接受。
            + self.entries.iter().map(|entry| {
                entry.identity.as_ref().map_or(0, |id| id.0.capacity() + std::mem::size_of::<usize>())
            }).sum::<usize>()
    }
}

/// 折入：先按窗口分，再按条数上限裁。**保和**——被折掉的每一条都进合计。
fn fold(events: Vec<Entry>, carry: Vec<Entry>, cutoff_ms: i64) -> (Vec<Entry>, i64, f64, i64) {
    let mut kept: Vec<Entry> = Vec::new();
    let mut tokens = 0i64;
    let mut cost = 0.0f64;
    let mut count = 0i64;
    for event in carry.into_iter().chain(events) {
        if event.ts < cutoff_ms {
            tokens += event.tokens;
            cost += event.cost;
            count += 1;
        } else {
            kept.push(event);
        }
    }
    // 上限只裁明细、不裁累计：折掉**最早**的那一段，留住最近（图表用得上的部分）。
    // 用下标集合而不是先排序，是为了别打乱存留明细的解析顺序。
    if kept.len() > MAX_DETAIL_PER_FILE {
        let mut order: Vec<usize> = (0..kept.len()).collect();
        order.sort_by_key(|&i| kept[i].ts);
        let doomed: HashSet<usize> = order
            .into_iter()
            .take(kept.len() - MAX_DETAIL_PER_FILE)
            .collect();
        let mut survivors: Vec<Entry> = Vec::with_capacity(MAX_DETAIL_PER_FILE);
        for (index, event) in kept.into_iter().enumerate() {
            if doomed.contains(&index) {
                tokens += event.tokens;
                cost += event.cost;
                count += 1;
            } else {
                survivors.push(event);
            }
        }
        kept = survivors;
    }
    (kept, tokens, cost, count)
}

struct UsageLine {
    context: Option<Arc<Fact>>,
    /// 记录自带的 id（没有则调用方用「文件 + 段起点 + 行号」兜底）
    id: Option<String>,
    /// 该 id 是否足以支撑跨文件归并。只有拿到生产者契约的方言才为 true。
    cross_file: bool,
    tokens: i64,
    cost: f64,
    model: String,
    ts_ms: i64,
    revisable: bool,
}

impl TokenUsageMonitor {
    pub fn new() -> Self {
        TokenUsageMonitor {
            states: HashMap::new(),
            charged_payload: 0,
            cache_budget: CACHE_BUDGET_BYTES,
            access_clock: 0,
            transient_key: None,
            scan_index: HashMap::new(),
            last_cross_file_keys: 0,
            scan_active: false,
        }
    }

    fn begin_scan(&mut self) {
        self.scan_index = HashMap::new();
        self.last_cross_file_keys = 0;
        self.scan_active = true;
    }

    fn end_scan(&mut self) {
        self.last_cross_file_keys = self.scan_index.len();
        self.scan_index = HashMap::new();
        self.scan_active = false;
    }

    fn cache_charge(&self) -> usize {
        self.charged_payload + table_charge::<String, FileState>(self.states.capacity())
    }

    /// Current-file data remains available until the caller consumes all report
    /// fields. Oversized files are transient work, never retained after reporting.
    fn trim_cache(&mut self, protected: Option<&str>) {
        if protected.is_none() {
            if let Some(key) = self.transient_key.take() {
                if let Some(state) = self.states.remove(&key) {
                    self.charged_payload -= state.retained_charge;
                }
                self.states.shrink_to_fit();
            }
        } else if let Some(key) = protected {
            if self
                .states
                .get(key)
                .is_some_and(|state| state.retained_charge > self.cache_budget)
            {
                self.transient_key = Some(key.to_owned());
                return; // Do not flush the warm working set for one transient file.
            }
        }
        if self.states.len() <= MAX_CACHED_FILES && self.cache_charge() <= self.cache_budget {
            return;
        }
        // Batch eviction avoids repeatedly sorting a full cache at its boundary.
        let target_files = MAX_CACHED_FILES - MAX_CACHED_FILES / 8;
        let target_bytes = self.cache_budget - self.cache_budget / 8;
        let mut oldest: Vec<_> = self
            .states
            .iter()
            .filter(|(key, _)| Some(key.as_str()) != protected)
            .map(|(key, state)| (state.last_used, key.clone()))
            .collect();
        oldest.sort_unstable();
        for (_, key) in oldest {
            if self.states.len() <= target_files && self.cache_charge() <= target_bytes {
                break;
            }
            let state = self.states.remove(&key).unwrap();
            self.charged_payload -= state.retained_charge;
            // Removing values alone does not release the table's buckets.
            if self.states.len() < self.states.capacity() / 4 {
                self.states.shrink_to_fit();
            }
        }
        if self.states.is_empty() {
            self.states = HashMap::new();
        }
    }

    /// 尝试账目（请求 / 尝试 / 重复）。计数只增不减：它们是本进程的观测事实，
    /// 不随缓存折入而回退；`diagnostic_cache` 那套是内存口径，两者别混。
    pub fn attempt_ledger(&self) -> AttemptLedger {
        let records: u64 = self.states.values().map(|state| state.records_seen).sum();
        let duplicates: u64 = self
            .states
            .values()
            .map(|state| state.duplicates_skipped)
            .sum();
        AttemptLedger {
            records,
            requests: records.saturating_sub(duplicates),
            duplicates,
        }
    }

    pub fn diagnostic_cache(&self) -> crate::resource_diagnostics::Cache {
        crate::resource_diagnostics::Cache {
            files: self.states.len(),
            entries: self.states.values().map(|s| s.entries.len()).sum(),
            entry_capacity: self.states.values().map(|s| s.entries.capacity()).sum(),
            dedup_keys: self.states.values().map(|s| s.seen_ids.len()).sum(),
            dedup_capacity: self.states.values().map(|s| s.seen_ids.capacity()).sum(),
            cross_file_keys: self.last_cross_file_keys,
            retained_charge_bytes: self.cache_charge(),
            retained_budget_bytes: self.cache_budget,
        }
    }

    pub fn monitor(&mut self, profile: &crate::models::AgentProfile) -> TokenReport {
        // 每个枚举入口都从空索引开始（`range_totals` 同样清）。索引只在一轮完整扫描内
        // 有意义：跨轮或跨入口保留会让重读的每一条都被判成「已在别处计过」而丢掉，
        // 也会让「删掉一份来源」之后粘着旧归属——两种都是静默少计。
        self.begin_scan();
        let now = now_ms();
        let cutoff24 = now - 24 * 3600 * 1000;
        let cutoff30 = now - 30 * 24 * 3600 * 1000;
        let mut tokens24 = 0i64;
        let mut tokens_total = 0i64;
        let mut cost24 = 0f64;
        let mut cost_total = 0f64;
        // 成本是估的还是记录的（见 models.rs 的 `cost_estimated`）。**逐来源记账**：
        // JSONL 的成本一律来自 `cost::estimate_cost`（估的）；SQLite 的成本是库里的
        // 记录值，不置这个标记。上一版靠「非零即估价」这条等价关系，SQLite 一进来就不成立了。
        let mut cost_estimated = false;
        // (tokens, cost, 该模型是否含估价)
        let mut models: HashMap<String, (i64, f64, bool)> = HashMap::new();
        let mut profile_files = HashSet::new();
        let mut all_models: HashMap<String, (i64, f64, bool)> = HashMap::new();
        let mut hourly: HashMap<i64, i64> = HashMap::new();
        let mut context_counts = Counts::default();

        let rooted_database = profile
            .token_roots
            .iter()
            .filter(|p| Path::new(p).is_file())
            .find_map(|p| query_inclusive_messages(p, cutoff24));
        for root in &profile.token_roots {
            if rooted_database.is_some() {
                break;
            }
            if !Path::new(root).is_dir() {
                continue;
            }
            for entry in walkdir::WalkDir::new(root)
                .max_depth(4)
                .follow_links(false)
                .into_iter()
                .filter_map(|e| e.ok())
            {
                if !entry.file_type().is_file() {
                    continue;
                }
                if entry
                    .path()
                    .extension()
                    .map(|e| e.to_string_lossy() != "jsonl")
                    .unwrap_or(true)
                {
                    continue;
                }
                let path = entry.path().to_path_buf();
                if !profile_files.insert(path.to_string_lossy().into_owned()) {
                    continue;
                }
                let (t24, c24, tt, ct, m) = self.parse_file(&path, cutoff24);
                tokens24 += t24;
                cost24 += c24;
                tokens_total += tt;
                cost_total += ct;
                for (model, (tk, co)) in self.summarize(&path.to_string_lossy(), 0).4 {
                    merge_model(&mut all_models, model, tk, co, true);
                }
                // JSONL 方言不带记录成本：这里的成本全部是 `cost::estimate_cost` 估出来的
                if c24 > 0.0 || ct > 0.0 {
                    cost_estimated = true;
                }
                for (model, (tk, co)) in m {
                    merge_model(&mut models, model, tk, co, true);
                }
                // Consume report detail while this file is protected. A later
                // file may evict its cache, but must not erase this scan's chart
                // or turn verified conversation context into unknown coverage.
                if let Some(st) = self.states.get(path.to_string_lossy().as_ref()) {
                    for entry in &st.entries {
                        if entry.ts >= cutoff30 && entry.tokens > 0 {
                            let hour = entry.ts - entry.ts % 3_600_000;
                            *hourly.entry(hour).or_default() += entry.tokens;
                        }
                        if entry.ts >= cutoff24 && entry.identity.is_none() {
                            if let Some(fact) = &entry.context {
                                context_counts.add(fact, entry.tokens);
                            }
                        }
                    }
                }
                self.trim_cache(None);
            }
        }

        // ── SQLite 源：与 JSONL 并列的第二类明细源 ─────────────────────────────
        // 位置与方言全部来自档案声明（ADR 0004），这里一个路径字面量都不出现。
        let part = rooted_database.or_else(|| query_declared_database(profile, cutoff24));
        if let Some(part) = part {
            tokens24 += part.tokens24;
            tokens_total += part.tokens_total;
            cost24 += part.cost24;
            cost_total += part.cost_total;
            cost_estimated |= part.cost_estimated && (part.cost24 > 0.0 || part.cost_total > 0.0);
            for model in part.models {
                merge_model(
                    &mut all_models,
                    model.model,
                    model.tokens,
                    model.cost,
                    model.cost_estimated,
                );
            }
            for model in database_series(profile, cutoff24).0 {
                merge_model(&mut models, model.model, model.tokens, model.cost, false);
            }
        }

        let mut models24h: Vec<ModelUsage> = models
            .into_iter()
            .map(|(model, (tokens, cost, estimated))| ModelUsage {
                model,
                tokens,
                cost,
                // 这个模型的花费是估的 ⟺ 成本非零，且其中有估价那一份参与
                cost_estimated: cost > 0.0 && estimated,
            })
            .collect();
        models24h.sort_by(|a, b| b.tokens.cmp(&a.tokens));

        // 30 天逐小时桶
        for (hour, tokens) in database_series(profile, cutoff30).1 {
            *hourly.entry(hour).or_default() += tokens;
        }
        let mut hourly30d: Vec<(i64, i64)> = hourly.into_iter().collect();
        hourly30d.sort_by_key(|kv| kv.0);
        let mut models_total: Vec<ModelUsage> = all_models
            .into_iter()
            .map(|(model, (tokens, cost, estimated))| ModelUsage {
                model,
                tokens,
                cost,
                cost_estimated: cost > 0.0 && estimated,
            })
            .collect();
        models_total.sort_by(|a, b| b.tokens.cmp(&a.tokens));
        // 强身份的上下文等所有副本核对完才计入；冲突降为未知，避免枚举顺序
        // 或 LRU 驱逐决定覆盖率。净消耗、模型与小时桶仍只计第一份精确记录。
        for response in self.scan_index.values() {
            if response.retained && response.ts >= cutoff24 {
                if let Some(fact) = &response.context {
                    context_counts.add(fact, response.tokens);
                }
            }
        }
        self.end_scan();
        let context24h = crate::usage_context::Report::from_counts(
            &profile.id,
            &profile.name,
            tokens24,
            context_counts,
        );
        TokenReport {
            context24h,
            usage: TokenUsage {
                tokens24h: tokens24,
                tokens_total,
                cost24h: cost24,
                cost_total,
                cost_estimated,
            },
            models24h,
            models_total,
            hourly30d,
        }
    }

    /// 某个周期内的（tokens, cost）合计。
    ///
    /// 复用同一套解析：`parse_file` 本来就按传入的 cutoff 聚合（`summarize` 里逐条
    /// 比 `ts >= cutoff`），所以周期口径与 24h 那一档不会因为两处各写一份而对不上，
    /// 文件指纹缓存也照旧命中——重复换档查询不会重读文件。
    pub fn range_totals(
        &mut self,
        profile: &crate::models::AgentProfile,
        range_ms: i64,
        now: i64,
    ) -> (i64, f64) {
        // 每个枚举入口都从空索引开始。`monitor` 与 `range_totals` 是两次独立的完整扫描，
        // 第二次复用第一次的已见集合会让重读的每一条都被判成「已在别处计过」而丢掉。
        // 跨轮保留索引还会让「删掉一份来源」之后粘着旧归属，造成少计。
        self.begin_scan();
        let cutoff = now.saturating_sub(range_ms);
        let mut tokens = 0i64;
        let mut cost = 0f64;
        if let Some(part) = profile
            .token_roots
            .iter()
            .filter(|p| Path::new(p).is_file())
            .find_map(|p| query_inclusive_messages(p, cutoff))
        {
            self.end_scan();
            return (part.tokens24, part.cost24);
        }
        // 同一个文件可能被两个声明根同时覆盖（重叠根）：与主报告一样按路径去重，
        // 否则周期口径会比 24h 那一档把同一份明细多算一遍。
        let mut range_files = HashSet::new();
        for root in &profile.token_roots {
            if !Path::new(root).is_dir() {
                continue;
            }
            for entry in walkdir::WalkDir::new(root)
                .max_depth(4)
                .follow_links(false)
                .into_iter()
                .filter_map(|e| e.ok())
            {
                if !entry.file_type().is_file() {
                    continue;
                }
                if entry
                    .path()
                    .extension()
                    .map(|e| e.to_string_lossy() != "jsonl")
                    .unwrap_or(true)
                {
                    continue;
                }
                let path = entry.path().to_path_buf();
                if !range_files.insert(path.to_string_lossy().into_owned()) {
                    continue;
                }
                let (t, c, _, _, _) = self.parse_file(&path, cutoff);
                tokens += t;
                cost += c;
                self.trim_cache(None);
            }
        }
        if let Some(part) = query_declared_database(profile, cutoff) {
            tokens += part.tokens24;
            cost += part.cost24;
        }
        self.end_scan();
        (tokens, cost)
    }

    fn parse_file(
        &mut self,
        path: &PathBuf,
        cutoff24: i64,
    ) -> (i64, f64, i64, f64, HashMap<String, (i64, f64)>) {
        let key = path.to_string_lossy().to_string();
        if self.transient_key.is_some() {
            self.trim_cache(None);
        }
        self.access_clock = self.access_clock.saturating_add(1);
        if let Some(state) = self.states.get_mut(&key) {
            state.last_used = self.access_clock;
        }
        let previous_charge = self
            .states
            .get(&key)
            .map_or(0, |state| state.retained_charge);
        let now = now_ms();
        // stat 失败（文件消失 / 读不到）：保留上一轮的值——「没看到」不等于「没有」
        let Some(stamp) = stamp_of(path) else {
            return self.summarize(&key, cutoff24);
        };
        let (start, can_append) = match self.states.get(&key).and_then(|st| st.stamp) {
            // 仅按文件隔离的来源可复用原汇总；强身份的归属取决于本轮全部来源。
            Some(prev) if prev == stamp && !self.states[&key].cross_file_usage => {
                return self.summarize(&key, cutoff24);
            }
            Some(prev) => {
                let st = self.states.get(&key).unwrap();
                // 增量续读四个条件缺一不可：没折过东西（折入的去重看不见已折掉的键）、
                // 同一个 inode、上次停在整行边界、文件确实变长了
                let can_append = !st.revisable_usage
                    && !st.cross_file_usage
                    && st.rolled_count == 0
                    && st.ended_with_newline
                    && prev.inode == stamp.inode
                    && stamp.size > prev.size;
                (if can_append { prev.size } else { 0 }, can_append)
            }
            None => (0, false),
        };

        let mut context = if can_append {
            self.states.get(&key).unwrap().context.clone()
        } else {
            Cursor::default()
        };
        let mut collected: Vec<(u64, UsageLine)> = Vec::new();
        let mut index: u64 = 0;
        let consumed = session::for_each_complete_line(path, start, |line| {
            let line_index = index;
            index += 1;
            if line.len() < 8 {
                return;
            }
            context.observe(line);
            if let Some(u) = parse_usage(line, Some(&context)) {
                collected.push((line_index, u));
            }
        });

        // Keep the most complete streaming revision, not the first content block.
        let mut unique: Vec<(u64, UsageLine)> = Vec::new();
        let mut positions: HashMap<String, usize> = HashMap::new();
        for item in collected {
            if item.1.revisable {
                if let Some(id) = &item.1.id {
                    if let Some(index) = positions.get(id).copied() {
                        if item.1.tokens > unique[index].1.tokens {
                            unique[index] = item;
                        }
                        continue;
                    }
                    positions.insert(id.clone(), unique.len());
                }
            }
            unique.push(item);
        }
        {
            let st = self.states.entry(key.clone()).or_default();
            if !can_append {
                // 整份重读：明细与折入合计都按这一遍重建，去重也在这遍内完成
                st.entries.clear();
                st.rolled_tokens = 0;
                st.rolled_cost = 0.0;
                st.rolled_count = 0;
                st.seen_ids.clear();
                st.model_names.clear();
                st.cross_file_usage = false;
            }
            if consumed.is_some() {
                st.context = context;
            }
            let mut fresh: Vec<Entry> = Vec::new();
            for (line_index, u) in unique {
                st.revisable_usage |= u.revisable;
                // 去重键：优先用记录自带 id（resume/fork 会把同一响应抄第二遍）；
                // 没有 id 的行用「文件 + 段起点 + 行号」兜底——与 Swift 的 fallbackId 同构
                let dedup = match &u.id {
                    Some(id) => id.clone(),
                    None => format!("{key}#{start}-{line_index}"),
                };
                let identity = if u.cross_file {
                    u.id.as_deref().map(|id| ResponseId(id.to_owned()))
                } else {
                    None
                };
                // 即使本文件的所有强身份都被另一份副本挡住，也必须标记重建。
                st.cross_file_usage |= identity.is_some();
                if self.scan_active {
                    if let Some(identity) = &identity {
                        if let Some(previous) = self.scan_index.get_mut(identity) {
                            if previous.context != u.context {
                                previous.context = None;
                            }
                            st.records_seen += 1;
                            st.duplicates_skipped += 1;
                            continue;
                        }
                        self.scan_index.insert(
                            identity.clone(),
                            ScanResponse {
                                ts: u.ts_ms,
                                tokens: u.tokens,
                                context: u.context.clone(),
                                retained: false,
                            },
                        );
                    }
                }
                st.records_seen += 1;
                if let Some(&index) = st.seen_ids.get(&dedup) {
                    st.duplicates_skipped += 1;
                    let previous = if index < st.entries.len() {
                        &mut st.entries[index]
                    } else {
                        &mut fresh[index - st.entries.len()]
                    };
                    if previous.context != u.context {
                        previous.context = None;
                    }
                    continue;
                }
                st.seen_ids.insert(dedup, st.entries.len() + fresh.len());
                let model = st
                    .model_names
                    .entry(u.model)
                    .or_insert_with_key(|name| Arc::from(name.as_str()))
                    .clone();
                fresh.push(Entry {
                    ts: u.ts_ms,
                    model,
                    tokens: u.tokens,
                    cost: u.cost,
                    context: u.context,
                    identity,
                });
            }
            let carry = if can_append {
                std::mem::take(&mut st.entries)
            } else {
                Vec::new()
            };
            let mut model_totals: HashMap<String, (i64, f64)> = HashMap::new();
            for e in fresh.iter().chain(carry.iter()) {
                add_model_amounts(&mut model_totals, &e.model, e.tokens, e.cost);
            }
            let (kept, folded_tokens, folded_cost, folded_count) =
                fold(fresh, carry, now - RETENTION_MS);
            if !can_append {
                st.rolled_models.clear();
            }
            for e in &kept {
                add_model_amounts(&mut model_totals, &e.model, -e.tokens, -e.cost);
            }
            for (model, (tokens, cost)) in model_totals {
                if tokens > 0 || cost > 0.0 {
                    let value = st.rolled_models.entry(model).or_default();
                    value.0 += tokens;
                    value.1 += cost;
                }
            }
            if self.scan_active {
                for entry in &kept {
                    if let Some(identity) = &entry.identity {
                        if let Some(response) = self.scan_index.get_mut(identity) {
                            response.retained = true;
                        }
                    }
                }
            }
            st.entries = kept;
            st.rolled_tokens += folded_tokens;
            st.rolled_cost += folded_cost;
            st.rolled_count += folded_count;
            if st.rolled_count > 0 {
                // 有折入 ⇒ 之后每轮走整份重读、当轮内去重，跨轮去重集不再需要（内存随之有界）
                st.seen_ids = HashMap::new();
            }
            if st.rolled_count > 0 || st.revisable_usage {
                // These sources rebuild on change. Entries own their shared names;
                // no cross-tick lookup table is needed for incremental append.
                st.model_names = HashMap::new();
            }
            if let Some((bytes, ended)) = consumed {
                // size 记**真正承认到的字节数**而不是 stat 到的大小：stat 与读之间文件
                // 还可能被追加，记大了下一轮的 offset 就落在从未解析过的字节之后
                st.stamp = Some(Stamp {
                    inode: stamp.inode,
                    mtime_ns: stamp.mtime_ns,
                    size: bytes,
                });
                st.ended_with_newline = ended;
            }
            st.last_used = self.access_clock;
            st.retained_charge = st.payload_charge(key.len());
            self.charged_payload = self.charged_payload - previous_charge + st.retained_charge;
        }
        self.trim_cache(Some(&key));
        self.summarize(&key, cutoff24)
    }

    /// 由「折入合计 + 窗口内明细」汇总出这一轮的口径。
    /// 累计**每次重算**而不是往上累加：这既是「折入保和」的保证，也是「文件被整体重写
    /// 不重复计数」的保证（旧实现用累加器，同一份文件重读一遍就把同一批用量又加了一次）。
    fn summarize(
        &self,
        key: &str,
        cutoff24: i64,
    ) -> (i64, f64, i64, f64, HashMap<String, (i64, f64)>) {
        let Some(st) = self.states.get(key) else {
            return (0, 0.0, 0, 0.0, HashMap::new());
        };
        let mut models: HashMap<String, (i64, f64)> = if cutoff24 == 0 {
            st.rolled_models.clone()
        } else {
            HashMap::new()
        };
        let mut tokens24 = 0i64;
        let mut cost24 = 0f64;
        let mut detail_tokens = 0i64;
        let mut detail_cost = 0f64;
        for entry in &st.entries {
            detail_tokens += entry.tokens;
            detail_cost += entry.cost;
            if entry.ts >= cutoff24 {
                tokens24 += entry.tokens;
                cost24 += entry.cost;
                add_model_amounts(&mut models, &entry.model, entry.tokens, entry.cost);
            }
        }
        (
            tokens24,
            cost24,
            st.rolled_tokens + detail_tokens,
            st.rolled_cost + detail_cost,
            models,
        )
    }
}

pub fn now_ms() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

/// 各方言的**记录形状**（对齐 Swift `StructuredTokenUsageIndex.parse`）：
/// · Anthropic/Claude：`{"timestamp":…,"id"|"uuid":…,"message":{"model":…,"usage":{…}}}`
/// · Codex：`{"type":"token_usage_record","timestamp":…,"payload":{"response_id":…,"usage":{…}}}`
///   独立响应族按 response_id 去重，不与 event_msg/token_count 的镜像族叠加；
///   两族并非所有版本都完全一致，event-only/replay 支持边界见 Vibe Usage 核查记录。
/// · ZCode rollout：`{"requestId":…,"model":{"modelId":…},"response":{"usage":{…}}}`
#[cfg(test)]
fn parse_usage_line(line: &str) -> Option<UsageLine> {
    parse_usage(line, None)
}
fn parse_usage(line: &str, context: Option<&Cursor>) -> Option<UsageLine> {
    // 日志里 99% 以上的行是对话正文：先在字符串上找标记，命中才解析 JSON
    if !line.contains("\"usage\"") && !line.contains("\"providerData\"") {
        return None;
    }
    let doc = crate::usage_projection::usage(line).ok()?;
    parse_usage_doc(&doc, context)
}
fn parse_usage_doc(doc: &Value, context: Option<&Cursor>) -> Option<UsageLine> {
    if doc.get("providerData").is_some() {
        return parse_provider_usage(doc);
    }
    let obj = doc.as_object()?;

    let (usage, model, cached_key, id, fresh_input, revisable, cross_file): (
        Value,
        Option<String>,
        &str,
        Option<String>,
        bool,
        bool,
        bool,
    ) = if let Some(msg) = obj.get("message") {
        let usage = msg.get("usage")?.clone();
        let model = msg
            .get("model")
            .and_then(|v| v.as_str())
            .map(|s| s.to_string());
        let id = msg
            .get("id")
            .or_else(|| obj.get("id"))
            .or_else(|| obj.get("uuid"))
            .and_then(|v| v.as_str())
            .map(|s| s.to_string());
        // Claude：`message.id` / 顶层 `id` / `uuid` 三级 fallback。本机无 `~/.claude/projects`
        // 语料，官方契约未取证，**不得**当调用级身份（`message.id` 与 `uuid` 还是两种东西）
        (
            usage,
            model,
            "cache_read_input_tokens",
            id,
            true,
            true,
            false,
        )
    } else if obj.get("type").and_then(|v| v.as_str()) == Some("token_usage_record") {
        let payload = obj.get("payload")?;
        let usage = payload.get("usage")?.clone();
        let id = payload
            .get("response_id")
            .and_then(|v| v.as_str())
            .map(|s| s.to_string());
        // 这一族记录里**没有模型名**（payload 只有 response_id / turn_id / usage 一族），
        // 所以落 unknown——旧实现写死 "gpt-5"，那是编的
        // cross_file=true：上游协议承诺 response_id 是「一次 Responses API completion 的
        // 精确用量」，且明言 not accumulated / estimated / replayed。本机 7955 条 7955 个
        // 不同 id 也印证。这是五个来源里唯一有生产者契约的字段。
        (usage, None, "cached_input_tokens", id, false, false, true)
    } else if let Some(resp) = obj.get("response") {
        // ZCode rollout：response.usage {inputTokens, outputTokens, cacheRead/WriteTokens}
        let usage = resp.get("usage")?.clone();
        let model = obj
            .get("model")
            .and_then(|m| m.get("modelId"))
            .and_then(|v| v.as_str())
            .map(|s| s.to_string());
        let id = obj
            .get("requestId")
            .or_else(|| resp.get("responseId"))
            .and_then(|v| v.as_str())
            .map(|s| s.to_string());
        // ZCode rollout：`requestId` / `response.responseId`。本机 204 条全异，但存在
        // `attempt` 字段（同一 requestId 可能多次尝试），无证据证明它是调用级身份
        (usage, model, "cacheReadTokens", id, false, false, false)
    } else {
        return None;
    };

    let get = |key: &str| usage.get(key).and_then(|v| v.as_i64()).unwrap_or(0);
    // snake_case 与 camelCase 两种拼法都认（实测各方言各用一种：Anthropic/Codex 用
    // `input_tokens`，ZCode 用 `inputTokens`）
    let input = get("input_tokens").max(get("inputTokens"));
    let output = get("output_tokens").max(get("outputTokens"));
    let cached = get(cached_key);
    // Anthropic input is already exclusive of cache reads. Cache creation is fresh input.
    // OpenAI/ZCode rollout input is inclusive, so only those dialects subtract reads.
    let cache_write = if fresh_input {
        let split = usage
            .get("cache_creation")
            .map(|v| {
                v.get("ephemeral_5m_input_tokens")
                    .and_then(Value::as_i64)
                    .unwrap_or(0)
                    .max(0)
                    + v.get("ephemeral_1h_input_tokens")
                        .and_then(Value::as_i64)
                        .unwrap_or(0)
                        .max(0)
            })
            .unwrap_or(0);
        get("cache_creation_input_tokens").max(split).max(0)
    } else {
        0
    };
    let net = if fresh_input {
        input.max(0) + cache_write + output.max(0)
    } else {
        (input - cached.max(0).min(input)).max(0) + output.max(0)
    };
    if net <= 0 {
        return None;
    }

    // 成本口径与 Swift `TokenCostEstimator` 同源：3:1 混合单价 × 总 token。
    // 估不出来（模型不在费率表里）就是 0，**不编价**——旧实现按分量分别计价，
    // 并给没见过的模型兜底 (1.25,10.0)，于是两台实现同日同量会算出两个数。
    let name = short_model_name(model.as_deref());
    let cost = model
        .as_deref()
        .and_then(|m| cost::estimate_cost(m, net))
        .unwrap_or(0.0);

    let ts_ms = obj
        .get("timestamp")
        .or_else(|| obj.get("completedAt"))
        .and_then(|v| v.as_str())
        .and_then(parse_iso_ms)
        .unwrap_or_else(now_ms);

    Some(UsageLine {
        context: context.and_then(|c| c.for_usage(doc)),
        id,
        cross_file,
        tokens: net,
        cost,
        model: name,
        ts_ms,
        revisable,
    })
}

pub fn parse_iso_ms_pub(s: &str) -> Option<i64> {
    parse_iso_ms(s)
}

/// WorkBuddy's completed messages/function calls keep inclusive provider counters.
/// Ignore in-flight messages and prefer explicit cache-miss counters when supplied.
fn parse_provider_usage(doc: &Value) -> Option<UsageLine> {
    let kind = doc.get("type")?.as_str()?;
    let completed = matches!(
        doc.get("status")
            .or_else(|| doc.pointer("/message/status"))
            .and_then(Value::as_str),
        Some("completed" | "complete" | "success")
    );
    let assistant = matches!(
        doc.get("role")
            .or_else(|| doc.pointer("/message/role"))
            .and_then(Value::as_str),
        Some("assistant" | "assistant_message")
    );
    if kind != "function_call" && !(kind == "message" && completed && assistant) {
        return None;
    }
    let provider = doc.get("providerData")?;
    let usage = provider
        .get("usage")
        .or_else(|| doc.pointer("/message/usage"));
    let raw = provider.get("rawUsage");
    if usage.is_none() && raw.is_none() {
        return None;
    }
    let number = |paths: &[&str]| -> Option<i64> {
        paths
            .iter()
            .find_map(|p| doc.pointer(p).and_then(Value::as_i64))
            .map(|v| v.max(0))
    };
    let input = number(&[
        "/providerData/usage/inputTokens",
        "/providerData/usage/input_tokens",
        "/providerData/rawUsage/prompt_tokens",
        "/message/usage/input_tokens",
    ])
    .unwrap_or(0);
    let output = number(&[
        "/providerData/usage/outputTokens",
        "/providerData/usage/output_tokens",
        "/providerData/rawUsage/completion_tokens",
        "/message/usage/output_tokens",
    ])
    .unwrap_or(0);
    let direct_cached = number(&[
        "/providerData/usage/input_details/cached_tokens",
        "/providerData/usage/inputDetails/cachedTokens",
        "/providerData/usage/inputTokensDetails/cachedTokens",
        "/providerData/usage/cachedInputTokens",
        "/providerData/usage/cache_read_input_tokens",
        "/providerData/rawUsage/prompt_cache_hit_tokens",
        "/providerData/rawUsage/cache_read_input_tokens",
    ])
    .unwrap_or(0);
    let details = usage
        .and_then(|u| {
            u.get("input_details")
                .or_else(|| u.get("inputDetails"))
                .or_else(|| u.get("inputTokensDetails"))
        })
        .or_else(|| raw.and_then(|r| r.get("prompt_tokens_details")));
    let detail_cache = |v: &Value| {
        v.get("cached_tokens")
            .or_else(|| v.get("cachedTokens"))
            .and_then(Value::as_i64)
            .unwrap_or(0)
            .max(0)
    };
    let cached = details
        .map(|v| {
            v.as_array()
                .map(|a| a.iter().map(detail_cache).find(|n| *n > 0).unwrap_or(0))
                .unwrap_or_else(|| detail_cache(v))
        })
        .filter(|n| *n > 0)
        .unwrap_or(direct_cached);
    let fresh = number(&["/providerData/rawUsage/prompt_cache_miss_tokens"])
        .filter(|n| *n > 0)
        .unwrap_or_else(|| (input - cached).max(0));
    let tokens = fresh + output;
    if tokens == 0 {
        return None;
    }
    let model = [
        "/providerData/requestModelId",
        "/requestModelName",
        "/providerData/requestModelName",
        "/providerData/model",
    ]
    .iter()
    .find_map(|p| doc.pointer(p).and_then(Value::as_str));
    let ts_ms = [
        "completedAt",
        "completed_at",
        "timestamp",
        "createdAt",
        "created_at",
    ]
    .iter()
    .find_map(|p| doc.get(p))
    .and_then(|v| {
        v.as_str().and_then(parse_iso_ms).or_else(|| {
            v.as_i64()
                .map(|n| if n < 1_000_000_000_000 { n * 1000 } else { n })
        })
    })?;
    Some(UsageLine {
        context: None,
        id: doc.get("id").and_then(Value::as_str).map(str::to_owned),
        // WorkBuddy：`doc.id` 唯一但只是行/消息身份；同一 `conversationRequestId` 下挂
        // 几十上百条 usage 行（本机最多 131 行）。跨文件归并只会放大误判，不参与。
        cross_file: false,
        tokens,
        cost: model
            .and_then(|m| cost::estimate_cost(m, tokens))
            .unwrap_or(0.0),
        model: short_model_name(model),
        ts_ms,
        revisable: true,
    })
}

fn parse_iso_ms(s: &str) -> Option<i64> {
    // "2026-09-24T12:34:56.789Z" 或无毫秒/带时区
    let s = s.trim_end_matches('Z').trim_end_matches("+00:00");
    let (date, time) = s.split_once('T')?;
    let dp: Vec<i64> = date.split('-').filter_map(|x| x.parse().ok()).collect();
    if dp.len() != 3 {
        return None;
    }
    let time = time.split('.').next().unwrap_or(time);
    let tp: Vec<i64> = time.split(':').filter_map(|x| x.parse().ok()).collect();
    if tp.len() < 2 {
        return None;
    }
    // 一律按 UTC 计算（本地时区偏差只影响桶归属，不影响总量）
    Some(
        days_from_civil(dp[0], dp[1], dp[2]) * 86_400_000
            + tp[0] * 3_600_000
            + tp[1] * 60_000
            + tp.get(2).copied().unwrap_or(0) * 1_000,
    )
}

fn days_from_civil(y: i64, m: i64, d: i64) -> i64 {
    let y = if m <= 2 { y - 1 } else { y };
    let era = if y >= 0 { y } else { y - 399 } / 400;
    let yoe = y - era * 400;
    let mp = (m + 9) % 12;
    let doy = (153 * mp + 2) / 5 + d - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    era * 146_097 + doe - 719_468
}

fn short_model_name(model: Option<&str>) -> String {
    let m = match model {
        Some(m) if !m.is_empty() => m.to_string(),
        _ => "unknown".to_string(),
    };
    match m.rfind('/') {
        Some(i) => m[i + 1..].to_string(),
        None => m,
    }
}

// ── SQLite 明细源 ────────────────────────────────────────────────────────────

/// 一个 SQLite 源贡献的用量。
/// SQLite 的成本是**记录值**（不是估的），所以 `cost_estimated` 恒为 false——
/// 留这个字段是为了让「记录的 vs 估的」在同一结构里说清，而不是靠调用方记规矩。
#[derive(Default, Debug, Clone)]
struct UsagePart {
    tokens24: i64,
    tokens_total: i64,
    cost24: f64,
    cost_total: f64,
    cost_estimated: bool,
    models: Vec<ModelUsage>,
}

fn query_declared_database(
    profile: &crate::models::AgentProfile,
    cutoff: i64,
) -> Option<UsagePart> {
    let database = profile.session_database.as_ref()?;
    match database.schema {
        SessionSchema::OpenCode => query_open_code(&database.path, cutoff),
        SessionSchema::DimTasks => query_dim_tasks(&database.path, cutoff),
        SessionSchema::MiniMaxRuntime => query_minimax(&database.path, cutoff),
        SessionSchema::StatusIndex => None,
    }
}

/// ZCode CLI's canonical message ledger: input includes cache reads, output includes reasoning.
/// A database token root replaces its mirrored JSONL roots when this schema is readable.
fn query_inclusive_messages(path: &str, cutoff: i64) -> Option<UsagePart> {
    let connection = sqlite::open_readonly(path).ok()?;
    const NET: &str = "MAX(COALESCE(json_extract(data,'$.tokens.input'),0)-MAX(COALESCE(json_extract(data,'$.tokens.cache.read'),0),0),0)+MAX(COALESCE(json_extract(data,'$.tokens.output'),0),0)";
    let base=format!("SELECT time_created, {NET} AS t, MAX(COALESCE(json_extract(data,'$.cost'),0),0) AS c FROM message WHERE json_valid(data) AND json_extract(data,'$.role')='assistant'");
    let (tokens_total,cost_total,tokens24,cost24)=connection.query_row(&format!("SELECT COALESCE(SUM(t),0),COALESCE(SUM(c),0),COALESCE(SUM(CASE WHEN time_created>=?1 THEN t ELSE 0 END),0),COALESCE(SUM(CASE WHEN time_created>=?1 THEN c ELSE 0 END),0) FROM ({base})"),[cutoff],|r| Ok((column_i64(r,0),column_f64(r,1),column_i64(r,2),column_f64(r,3)))).ok()?;
    let models=collect_models(&connection,&format!("SELECT COALESCE(json_extract(data,'$.modelID'),json_extract(data,'$.modelId'),'unknown'),SUM({NET}),SUM(MAX(COALESCE(json_extract(data,'$.cost'),0),0)) FROM message WHERE json_valid(data) AND json_extract(data,'$.role')='assistant' GROUP BY 1 ORDER BY 2 DESC"));
    Some(UsagePart {
        tokens_total,
        cost_total,
        tokens24,
        cost24,
        models,
        cost_estimated: false,
    })
}

/// Share timestamp/model projections across 24h tables and 30d charts.
fn database_series(
    profile: &crate::models::AgentProfile,
    cutoff: i64,
) -> (Vec<ModelUsage>, Vec<(i64, i64)>) {
    let projection = || -> Option<(rusqlite::Connection, String)> {
        if let Some(path) = profile.token_roots.iter().find(|p| Path::new(p).is_file()) {
            let c = sqlite::open_readonly(path).ok()?;
            let sql="SELECT time_created AS ts,COALESCE(json_extract(data,'$.modelID'),json_extract(data,'$.modelId'),'unknown') AS model,MAX(COALESCE(json_extract(data,'$.tokens.input'),0)-MAX(COALESCE(json_extract(data,'$.tokens.cache.read'),0),0),0)+MAX(COALESCE(json_extract(data,'$.tokens.output'),0),0) AS t,MAX(COALESCE(json_extract(data,'$.cost'),0),0) AS c FROM message WHERE json_valid(data) AND json_extract(data,'$.role')='assistant'";
            c.prepare(sql).ok()?;
            return Some((c, sql.into()));
        }
        let db = profile.session_database.as_ref()?;
        let c = sqlite::open_readonly(&db.path).ok()?;
        let sql=match db.schema {
            SessionSchema::MiniMaxRuntime => "SELECT ts,COALESCE(model,'unknown') AS model,MAX(COALESCE(input_tokens,0),0)+MAX(COALESCE(cache_write_tokens,0),0)+MAX(COALESCE(output_tokens,0),0)+MAX(COALESCE(reasoning_tokens,0),0) AS t,MAX(COALESCE(cost_usd,0),0) AS c FROM local_runtime_token_usage".into(),
            SessionSchema::OpenCode => format!("SELECT time_created AS ts,COALESCE(json_extract(data,'$.modelID'),'unknown') AS model,COALESCE(json_extract(data,'$.tokens.input'),0)+COALESCE(json_extract(data,'$.tokens.output'),0)+COALESCE(json_extract(data,'$.tokens.reasoning'),0)+COALESCE(json_extract(data,'$.tokens.cache.write'),0) AS t,COALESCE(json_extract(data,'$.cost'),0) AS c FROM {} WHERE json_extract(data,'$.role')='assistant'",sqlite::OpenCodeTables::resolve(&c)?.message),
            SessionSchema::DimTasks => "SELECT CAST((julianday(createdAt)-2440587.5)*86400000+0.5 AS INTEGER) AS ts,COALESCE(modelId,'unknown') AS model,MAX(COALESCE(json_extract(usage,'$.promptTokens'),0)-COALESCE(json_extract(usage,'$.cacheReadTokens'),0),0)+COALESCE(json_extract(usage,'$.completionTokens'),0) AS t,COALESCE(cost,0) AS c FROM usage_ledger".into(),
            SessionSchema::StatusIndex => return None,
        };
        Some((c, sql))
    };
    let Some((c, sql)) = projection() else {
        return (vec![], vec![]);
    };
    let models=collect_models(&c,&format!("SELECT model,SUM(t),SUM(c) FROM ({sql}) WHERE ts >= {cutoff} GROUP BY model ORDER BY 2 DESC"));
    let mut buckets = Vec::new();
    if let Ok(mut stmt) = c.prepare(&format!(
        "SELECT ts-ts%3600000,SUM(t) FROM ({sql}) WHERE ts >= ?1 GROUP BY 1"
    )) {
        if let Ok(rows) = stmt.query_map([cutoff], |r| Ok((column_i64(r, 0), column_i64(r, 1)))) {
            buckets.extend(rows.flatten());
        }
    }
    (models, buckets)
}

/// 把一份用量并进模型表。`estimated` 按位或——同名模型可能两个来源都有。
fn merge_model(
    models: &mut HashMap<String, (i64, f64, bool)>,
    model: String,
    tokens: i64,
    cost: f64,
    estimated: bool,
) {
    let entry = models.entry(model).or_insert((0, 0.0, false));
    entry.0 += tokens;
    entry.1 += cost;
    entry.2 = entry.2 || (estimated && cost > 0.0);
}

/// 列 → i64。**必须容忍 SQLite 的动态类型**：列里只要有一行是 REAL，`SUM` 的整体结果
/// 就变成浮点，直接 `get::<i64>` 会当场失败、让整份统计静默消失（Swift 侧同样「经 Double
/// 中转」，注释在 `tokenColumn`）。浮点→整型走 Rust 的饱和转换，越界不会 panic。
fn column_i64(row: &rusqlite::Row<'_>, index: usize) -> i64 {
    match row.get_ref(index) {
        Ok(rusqlite::types::ValueRef::Integer(value)) => value,
        Ok(rusqlite::types::ValueRef::Real(value)) => value as i64,
        Ok(rusqlite::types::ValueRef::Text(bytes)) => {
            String::from_utf8_lossy(bytes).trim().parse().unwrap_or(0)
        }
        _ => 0,
    }
}

/// 列 → f64，同 `column_i64` 的容忍口径；**非有限值归 0** 而不是往下游传。
fn column_f64(row: &rusqlite::Row<'_>, index: usize) -> f64 {
    let value = match row.get_ref(index) {
        Ok(rusqlite::types::ValueRef::Integer(value)) => value as f64,
        Ok(rusqlite::types::ValueRef::Real(value)) => value,
        Ok(rusqlite::types::ValueRef::Text(bytes)) => {
            String::from_utf8_lossy(bytes).trim().parse().unwrap_or(0.0)
        }
        _ => 0.0,
    };
    if value.is_finite() {
        value
    } else {
        0.0
    }
}

/// 模型拆分。SQLite 的成本是记录值，故一律 `cost_estimated: false`；
/// 模型名为 NULL 时落 `unknown`（与 JSONL 侧 `short_model_name` 同一个记号）。
fn collect_models(connection: &rusqlite::Connection, sql: &str) -> Vec<ModelUsage> {
    let Ok(mut statement) = connection.prepare(sql) else {
        return Vec::new();
    };
    let Ok(rows) = statement.query_map([], |row| {
        let model = row
            .get::<_, Option<String>>(0)?
            .unwrap_or_else(|| "unknown".to_string());
        Ok(ModelUsage {
            model,
            tokens: column_i64(row, 1),
            cost: column_f64(row, 2),
            cost_estimated: false,
        })
    }) else {
        return Vec::new();
    };
    rows.filter_map(|row| row.ok()).collect()
}

/// OpenCode 方言（含同表 fork，如小米 MiMo Code）：`message.data` 是 JSON。
/// 净 token = input + output + reasoning + cache.write（**cache.read 不参与**），只算
/// `role='assistant'` 的行。与 Swift 的两条查询逐字段同口径。
///
/// **表名由 [`crate::sqlite::OpenCodeTables`] 现查**（老库 `message`，
/// 当前版本 `session_message`）。写死表名的后果不是报错，是**读到零**——
/// 那在界面上与「这个 Agent 真的没用过」完全一样。
fn query_open_code(path: &str, cutoff24: i64) -> Option<UsagePart> {
    let connection = sqlite::open_readonly(path).ok()?;
    let tables = sqlite::OpenCodeTables::resolve(&connection)?;
    let (tokens_total, cost_total, tokens24, cost24) = connection
        .query_row(
            &format!(
                "SELECT COALESCE(SUM(t),0), COALESCE(SUM(c),0), \
                        COALESCE(SUM(CASE WHEN time_created >= ?1 THEN t ELSE 0 END),0), \
                        COALESCE(SUM(CASE WHEN time_created >= ?1 THEN c ELSE 0 END),0) \
                 FROM ( \
                     SELECT time_created, \
                            COALESCE(json_extract(data,'$.cost'),0) AS c, \
                            COALESCE(json_extract(data,'$.tokens.input'),0) \
                              + COALESCE(json_extract(data,'$.tokens.output'),0) \
                              + COALESCE(json_extract(data,'$.tokens.reasoning'),0) + COALESCE(json_extract(data,'$.tokens.cache.write'),0) AS t \
                     FROM {} \
                     WHERE json_extract(data,'$.role')='assistant' \
                 )",
                tables.message
            ),
            [cutoff24],
            |row| {
                Ok((
                    column_i64(row, 0),
                    column_f64(row, 1),
                    column_i64(row, 2),
                    column_f64(row, 3),
                ))
            },
        )
        .ok()?;
    let models = collect_models(
        &connection,
        &format!(
            "SELECT json_extract(data,'$.modelID') AS model, \
                    COALESCE(SUM(COALESCE(json_extract(data,'$.tokens.input'),0) \
                      + COALESCE(json_extract(data,'$.tokens.output'),0) \
                      + COALESCE(json_extract(data,'$.tokens.reasoning'),0) + COALESCE(json_extract(data,'$.tokens.cache.write'),0)),0), \
                    COALESCE(SUM(json_extract(data,'$.cost')),0) \
             FROM {} WHERE json_extract(data,'$.role')='assistant' \
             GROUP BY 1 ORDER BY 2 DESC",
            tables.message
        ),
    );
    Some(UsagePart {
        tokens24,
        tokens_total,
        cost24,
        cost_total,
        cost_estimated: false,
        models,
    })
}

/// MiniMax stores fresh provider input/output/reasoning and cache creation independently.
/// Do not also scan its message projections: they duplicate this usage ledger.
fn query_minimax(path: &str, cutoff: i64) -> Option<UsagePart> {
    let connection = sqlite::open_readonly(path).ok()?;
    const NET: &str = "MAX(COALESCE(input_tokens,0),0)+MAX(COALESCE(cache_write_tokens,0),0)+MAX(COALESCE(output_tokens,0),0)+MAX(COALESCE(reasoning_tokens,0),0)";
    let (tokens_total, cost_total, tokens24, cost24) = connection.query_row(
        &format!("SELECT COALESCE(SUM({NET}),0), COALESCE(SUM(MAX(COALESCE(cost_usd,0),0)),0), COALESCE(SUM(CASE WHEN ts>=?1 THEN {NET} ELSE 0 END),0), COALESCE(SUM(CASE WHEN ts>=?1 THEN MAX(COALESCE(cost_usd,0),0) ELSE 0 END),0) FROM local_runtime_token_usage"),
        [cutoff], |row| Ok((column_i64(row,0),column_f64(row,1),column_i64(row,2),column_f64(row,3)))).ok()?;
    let models = collect_models(&connection, &format!("SELECT COALESCE(model,'unknown'), SUM({NET}), SUM(MAX(COALESCE(cost_usd,0),0)) FROM local_runtime_token_usage GROUP BY 1 ORDER BY 2 DESC"));
    Some(UsagePart {
        tokens_total,
        cost_total,
        tokens24,
        cost24,
        models,
        cost_estimated: false,
    })
}

/// DimAgent 方言：`usage_ledger`。净 token = (promptTokens − cacheReadTokens，**下限 0**)
/// + completionTokens——`promptTokens` 含缓存命中部分，直接相加会把同一批 token 计两遍。
/// `createdAt` 是 ISO8601 字符串，SQL 里靠**字典序**当时间比较，所以下界必须按同一个
/// 形状生成（带毫秒，见 `iso_utc_from_ms`）。
fn query_dim_tasks(path: &str, cutoff24: i64) -> Option<UsagePart> {
    let connection = sqlite::open_readonly(path).ok()?;
    let cutoff = iso_utc_from_ms(cutoff24);
    const NET: &str = "MAX(COALESCE(json_extract(usage,'$.promptTokens'),0) \
                       - COALESCE(json_extract(usage,'$.cacheReadTokens'),0), 0) \
                       + COALESCE(json_extract(usage,'$.completionTokens'),0)";
    let aggregate = format!(
        "SELECT COALESCE(SUM(t),0), COALESCE(SUM(c),0), \
                COALESCE(SUM(CASE WHEN createdAt >= ?1 THEN t ELSE 0 END),0), \
                COALESCE(SUM(CASE WHEN createdAt >= ?1 THEN c ELSE 0 END),0) \
         FROM (SELECT createdAt, COALESCE(cost,0) AS c, {NET} AS t FROM usage_ledger)"
    );
    let (tokens_total, cost_total, tokens24, cost24) = connection
        .query_row(&aggregate, [cutoff.as_str()], |row| {
            Ok((
                column_i64(row, 0),
                column_f64(row, 1),
                column_i64(row, 2),
                column_f64(row, 3),
            ))
        })
        .ok()?;
    let models = collect_models(
        &connection,
        &format!(
            "SELECT modelId, COALESCE(SUM({NET}),0), COALESCE(SUM(cost),0) \
             FROM usage_ledger GROUP BY modelId ORDER BY 2 DESC"
        ),
    );
    Some(UsagePart {
        tokens24,
        tokens_total,
        cost24,
        cost_total,
        cost_estimated: false,
        models,
    })
}

/// unix 毫秒 → `YYYY-MM-DDTHH:MM:SS.mmmZ`。
/// 与 Swift `isoFormatter` 同形（`.withInternetDateTime, .withFractionalSeconds`，带毫秒）：
/// dim 的 `createdAt` 就是这种字符串，比较靠字典序，形状不一致会静默漏掉整段窗口。
fn iso_utc_from_ms(ms: i64) -> String {
    let seconds = ms.div_euclid(1_000);
    let millis = ms.rem_euclid(1_000);
    let (year, month, day) = civil_from_days(seconds.div_euclid(86_400));
    let secs_of_day = seconds.rem_euclid(86_400);
    format!(
        "{year:04}-{month:02}-{day:02}T{:02}:{:02}:{:02}.{millis:03}Z",
        secs_of_day / 3_600,
        (secs_of_day % 3_600) / 60,
        secs_of_day % 60
    )
}

/// Howard Hinnant 的 `civil_from_days`（本文件 `days_from_civil` 的逆）
fn civil_from_days(days: i64) -> (i64, i64, i64) {
    let z = days + 719_468;
    let era = if z >= 0 { z } else { z - 146_096 } / 146_097;
    let doe = z - era * 146_097;
    let yoe = (doe - doe / 1_460 + doe / 36_524 - doe / 146_096) / 365;
    let year = yoe + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let day = doy - (153 * mp + 2) / 5 + 1;
    let month = if mp < 10 { mp + 3 } else { mp - 9 };
    (if month <= 2 { year + 1 } else { year }, month, day)
}

// 费率表已迁到 `crate::cost`（与 Swift `TokenCostEstimator` 同表）。此前这里有一份
// 5 档粗分档的 `price_lookup`——同一件事两份算法，正是 ADR 0010 明令不许的。

/// 紧凑显示（Swift `TokenUsage.compact` 同口径、同阈值）：
/// 10 亿以上 `1.23B`、百万以上 `1.23M`、**一万以上** `1.2k`、其余原样整数。
///
/// 阈值与卡片、汇总栏共用一处——同一份用量在卡片上写 `1.2M`、在告警里写 `1200000`
/// 会让人以为是两件事。
pub fn compact(n: i64) -> String {
    // 唯一的**有意差异**：负数钳成 0。Swift 原样打印（`-1`），但负用量只可能来自
    // 统计回绕或数据源写入异常，把它显示出来等于说谎。其余（阈值、后缀、小数位、
    // `12.00M` 这种保留尾零）一律照搬。
    let n = n.max(0);
    let value = n as f64;
    if n >= 1_000_000_000 {
        return format!("{:.2}B", value / 1_000_000_000.0);
    }
    if n >= 1_000_000 {
        return format!("{:.2}M", value / 1_000_000.0);
    }
    if n >= 10_000 {
        return format!("{:.1}k", value / 1_000.0);
    }
    format!("{n}")
}

/// 本地时间的分量 `(年, 月, 日, 时, 分, 秒)`。审计报告与预估都要按**用户的钟表**说话，
/// 所以只在这一处读本地时区，别处不许再各写一遍（时区一分散就会有人忘掉偏移）。
pub fn local_time_parts(now_ms: i64) -> Option<(i32, i32, i32, i32, i32, i32)> {
    let tm = crate::localclock::local_time(now_ms)?;
    Some((
        tm.tm_year + 1900,
        tm.tm_mon + 1,
        tm.tm_mday,
        tm.tm_hour,
        tm.tm_min,
        tm.tm_sec,
    ))
}

#[cfg(test)]
mod compact_tests {
    use super::compact;

    /// 阈值、后缀与小数位照搬 Swift `TokenUsage.compact`。
    ///
    /// **这一轮修的是一个真实的分歧**：Rust 侧曾另有一份 `engine::compact`
    /// （1000 就打 `k`、十亿用 `G`、还剥尾零），而 Swift 全仓只有这一个函数，
    /// 界面上所有 token 文本（卡片、悬停、热力图、详情页、CLI）都走它。
    /// 两份实现同时存在时，「同一份用量在两处显示不同」只是时间问题——
    /// 而它当时已经用在一句 Swift 也用参考函数构造的告警里。
    #[test]
    fn thresholds_and_suffixes_match_the_swift_reference() {
        assert_eq!(compact(0), "0");
        assert_eq!(compact(999), "999");
        assert_eq!(
            compact(9_999),
            "9999",
            "一万以下不打 k（旧实现从 1000 就打）"
        );
        assert_eq!(compact(10_000), "10.0k");
        assert_eq!(compact(820_000), "820.0k");
        assert_eq!(compact(1_000_000), "1.00M");
        assert_eq!(
            compact(12_000_000),
            "12.00M",
            "M 固定两位小数（Swift 保留 .00；旧实现会剥成 12M）"
        );
        assert_eq!(compact(1_000_000_000), "1.00B", "十亿是 B 不是 G");
        assert_eq!(compact(2_500_000_000), "2.50B");
    }

    #[test]
    fn the_unit_only_ever_goes_up_as_the_number_grows() {
        let seq = [
            0i64,
            999,
            9_999,
            10_000,
            999_999,
            1_000_000,
            12_345_678,
            1_000_000_000,
        ];
        let rank = |unit: char| match unit {
            'B' => 3,
            'M' => 2,
            'k' => 1,
            _ => 0,
        };
        let mut previous = 0;
        for value in seq {
            let text = compact(value);
            let unit = text
                .chars()
                .rev()
                .find(|c| c.is_ascii_alphabetic())
                .unwrap_or(' ');
            assert!(
                rank(unit) >= previous,
                "量级倒退了：{value} → {text}（上一个量级 {previous}）"
            );
            previous = rank(unit);
            assert!(!text.trim().is_empty());
            assert!(text.len() <= 8, "compact({value}) = {text:?} 过长");
        }
    }

    /// 唯一的**有意差异**：负数显示 0。Swift 原样打 `-1`，但负用量只可能来自统计回绕
    /// 或数据源写入异常，显示出来等于说谎。
    #[test]
    fn a_negative_reading_shows_zero_instead_of_a_negative_number() {
        assert_eq!(compact(-1), "0");
        assert_eq!(compact(-999_999), "0");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn budget_record(id: &str, timestamp: &str) -> String {
        format!("{}\n", codex_record_at(140, 30, 40, id, timestamp))
    }

    #[test]
    fn byte_budget_preserves_reports_across_eviction_and_append() {
        let sandbox = crate::testutil::Sandbox::new("token-byte-budget");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let header = concat!(
            "{\"type\":\"session_meta\",\"payload\":{\"id\":\"thread-one\",\"session_id\":\"session-one\",\"model_provider\":\"fixture-provider\"}}\n",
            "{\"type\":\"turn_context\",\"payload\":{\"turn_id\":\"turn-one\",\"model\":\"fixture-model\"}}\n"
        );
        for file in 0..12 {
            let mut body = header.to_owned();
            for row in 0..50 {
                let mut record: Value = serde_json::from_str(&budget_record(
                    &format!("response-{file}-{row}"),
                    &timestamp,
                ))
                .unwrap();
                record["payload"]["thread_id"] = "thread-one".into();
                record["payload"]["session_id"] = "session-one".into();
                record["payload"]["turn_id"] = "turn-one".into();
                body.push_str(&format!("{record}\n"));
            }
            fs::write(sandbox.path().join(format!("{file}.jsonl")), body).unwrap();
        }
        let profile = one_root_profile("byte-budget", &sandbox.path().to_string_lossy());
        let mut monitor = TokenUsageMonitor::new();
        monitor.cache_budget = 64 * 1024;
        for _ in 0..2 {
            let report = monitor.monitor(&profile);
            assert_eq!(
                (report.usage.tokens24h, report.usage.tokens_total),
                (90_000, 90_000)
            );
            assert_eq!(sum_hourly(&report), 90_000);
            assert_eq!(
                report.models_total.iter().map(|m| m.tokens).sum::<i64>(),
                90_000
            );
            assert_eq!(
                (
                    report.context24h.matched_tokens,
                    report.context24h.unmatched_tokens
                ),
                (90_000, 0)
            );
            assert!(
                monitor.cache_charge() <= monitor.cache_budget,
                "retained cache charge {} exceeds budget {}",
                monitor.cache_charge(),
                monitor.cache_budget
            );
            assert!(
                monitor.states.len() < 12,
                "byte budget must apply below the file-count limit"
            );
        }
        use std::io::Write;
        let path = sandbox.path().join("0.jsonl");
        let mut append = fs::OpenOptions::new().append(true).open(path).unwrap();
        write!(
            append,
            "{}{}",
            budget_record("response-0-0", &timestamp),
            budget_record("new-response", &timestamp)
        )
        .unwrap();
        let report = monitor.monitor(&profile);
        assert_eq!(
            (report.usage.tokens24h, report.usage.tokens_total),
            (90_150, 90_150)
        );
        assert_eq!(sum_hourly(&report), 90_150);
        assert!(monitor.cache_charge() <= monitor.cache_budget);
    }

    #[test]
    fn byte_budget_does_not_retain_an_oversized_file_after_reporting() {
        let sandbox = crate::testutil::Sandbox::new("token-oversized-cache");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let body: String = (0..4)
            .map(|i| budget_record(&format!("{i}-{}", "x".repeat(32_768)), &timestamp))
            .collect();
        fs::write(sandbox.path().join("large.jsonl"), body).unwrap();
        let profile = one_root_profile("oversized", &sandbox.path().to_string_lossy());
        let mut monitor = TokenUsageMonitor::new();
        monitor.cache_budget = 64 * 1024;
        for _ in 0..2 {
            let report = monitor.monitor(&profile);
            assert_eq!(
                (report.usage.tokens24h, report.usage.tokens_total),
                (600, 600)
            );
            assert_eq!(sum_hourly(&report), 600);
            assert_eq!(
                report.models_total.iter().map(|m| m.tokens).sum::<i64>(),
                600
            );
            assert!(
                monitor.states.is_empty(),
                "a large in-flight file must not remain cached"
            );
            assert_eq!(monitor.cache_charge(), 0);
            assert_eq!(monitor.range_totals(&profile, 86_400_000, now_ms()).0, 600);
            assert_eq!(monitor.cache_charge(), 0);
        }
    }

    #[test]
    fn byte_budget_lru_counts_unchanged_file_hits() {
        let sandbox = crate::testutil::Sandbox::new("token-cache-lru");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let paths: Vec<PathBuf> = ["a", "b", "c"]
            .into_iter()
            .map(|name| {
                let path = sandbox.path().join(format!("{name}.jsonl"));
                fs::write(
                    &path,
                    budget_record(&format!("{name}-{}", "x".repeat(8192)), &timestamp),
                )
                .unwrap();
                path
            })
            .collect();
        let mut monitor = TokenUsageMonitor::new();
        monitor.parse_file(&paths[0], 0);
        monitor.parse_file(&paths[1], 0);
        monitor.cache_budget =
            monitor.cache_charge() + monitor.states[paths[0].to_str().unwrap()].retained_charge / 2;
        monitor.parse_file(&paths[0], 0); // Warm metadata hit is still a real cache access.
        monitor.parse_file(&paths[2], 0);
        assert!(monitor.states.contains_key(paths[0].to_str().unwrap()));
        assert!(!monitor.states.contains_key(paths[1].to_str().unwrap()));
        assert!(monitor.states.contains_key(paths[2].to_str().unwrap()));
        assert!(monitor.cache_charge() <= monitor.cache_budget);
    }

    #[test]
    fn folded_files_release_unused_dedup_capacity() {
        let sandbox = crate::testutil::Sandbox::new("token-folded-capacity");
        let path = sandbox.path().join("folded.jsonl");
        let body: String = (0..4)
            .map(|i| budget_record(&format!("old-{i}"), "2020-01-01T00:00:00.000Z"))
            .collect();
        fs::write(&path, body).unwrap();
        let mut monitor = TokenUsageMonitor::new();
        assert_eq!(monitor.parse_file(&path, 0).2, 600);
        let cache = monitor.diagnostic_cache();
        assert_eq!((cache.entries, cache.dedup_keys), (0, 0));
        assert_eq!(
            cache.dedup_capacity, 0,
            "folded files always rebuild; empty buckets have no cross-tick use"
        );
        use std::io::Write;
        write!(
            fs::OpenOptions::new().append(true).open(path).unwrap(),
            "{}{}",
            budget_record("old-0", "2020-01-01T00:00:00.000Z"),
            budget_record("new", &iso_utc_from_ms(now_ms() - 60_000))
        )
        .unwrap();
        let profile = one_root_profile("folded-capacity", &sandbox.path().to_string_lossy());
        let report = monitor.monitor(&profile);
        assert_eq!(
            (report.usage.tokens24h, report.usage.tokens_total),
            (150, 750)
        );
        assert_eq!(monitor.diagnostic_cache().dedup_capacity, 0);
    }

    #[test]
    fn byte_budget_accounting_matches_owned_states_after_rewrite_and_eviction() {
        let sandbox = crate::testutil::Sandbox::new("token-budget-accounting");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let mut monitor = TokenUsageMonitor::new();
        monitor.cache_budget = 32 * 1024;
        for round in 0..3 {
            for file in 0..8 {
                let path = sandbox.path().join(format!("{file}.jsonl"));
                let body: String = (0..(file + round + 1))
                    .map(|row| {
                        budget_record(&format!("{file}-{row}-{}", "x".repeat(512)), &timestamp)
                    })
                    .collect();
                fs::write(&path, body).unwrap();
                monitor.parse_file(&path, 0);
                monitor.trim_cache(None);
                assert_eq!(
                    monitor.charged_payload,
                    monitor
                        .states
                        .iter()
                        .map(|(key, state)| state.payload_charge(key.capacity()))
                        .sum::<usize>()
                );
                assert!(monitor.cache_charge() <= monitor.cache_budget);
            }
        }
    }

    #[test]
    fn byte_budget_charges_shared_context_once_per_file() {
        let fact = Arc::new(Fact {
            provider: Some("fixture-provider".into()),
            requested_model: Some("fixture-model".into()),
        });
        let entries = || {
            (0..100)
                .map(|_| Entry {
                    ts: 0,
                    model: "fixture".into(),
                    tokens: 1,
                    cost: 0.0,
                    context: None,
                    identity: None,
                })
                .collect::<Vec<_>>()
        };
        let plain = FileState {
            entries: entries(),
            ..Default::default()
        };
        let mut shared = FileState {
            entries: entries(),
            ..Default::default()
        };
        for entry in &mut shared.entries {
            entry.context = Some(fact.clone());
        }
        assert_eq!(
            shared.payload_charge(0) - plain.payload_charge(0),
            fact.cache_charge()
        );
    }

    #[test]
    fn byte_budget_transient_file_does_not_flush_warm_files() {
        let sandbox = crate::testutil::Sandbox::new("token-transient-cache");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let small = sandbox.path().join("small.jsonl");
        let large = sandbox.path().join("large.jsonl");
        fs::write(&small, budget_record("small", &timestamp)).unwrap();
        fs::write(&large, budget_record(&"x".repeat(131_072), &timestamp)).unwrap();
        let mut monitor = TokenUsageMonitor::new();
        monitor.cache_budget = 64 * 1024;
        assert_eq!(monitor.parse_file(&small, 0).2, 150);
        assert_eq!(monitor.parse_file(&large, 0).2, 150);
        monitor.trim_cache(None);
        assert!(
            monitor.states.contains_key(small.to_str().unwrap()),
            "a transient oversized file must not evict the warm working set"
        );
        assert!(!monitor.states.contains_key(large.to_str().unwrap()));
        assert!(monitor.cache_charge() <= monitor.cache_budget);
    }

    #[test]
    fn repeated_model_names_share_retained_storage_including_append() {
        let sandbox = crate::testutil::Sandbox::new("token-shared-model");
        let path = sandbox.path().join("session.jsonl");
        let timestamp = iso_utc_from_ms(now_ms() - 60_000);
        let model = format!("fixture-{}", "m".repeat(1024));
        let claude = |id: &str| {
            serde_json::json!({"timestamp": timestamp, "id": id,
            "message": {"model": model, "usage": {"input_tokens": 110, "output_tokens": 40}}})
            .to_string()
        };
        fs::write(&path, format!("{}\n{}\n", claude("a"), claude("b"))).unwrap();
        let mut monitor = TokenUsageMonitor::new();
        assert_eq!(monitor.parse_file(&path, 0).2, 300);
        let state = &monitor.states[path.to_str().unwrap()];
        assert_eq!(
            state.entries[0].model.as_ptr(),
            state.entries[1].model.as_ptr(),
            "the same model label needs one retained allocation per file"
        );
        let mut monitor = TokenUsageMonitor::new();
        fs::write(&path, budget_record("a", &timestamp)).unwrap();
        assert_eq!(monitor.parse_file(&path, 0).2, 150);
        use std::io::Write;
        write!(
            fs::OpenOptions::new().append(true).open(&path).unwrap(),
            "{}",
            budget_record("b", &timestamp)
        )
        .unwrap();
        assert_eq!(monitor.parse_file(&path, 0).2, 300);
        let state = &monitor.states[path.to_str().unwrap()];
        assert_eq!(
            state.entries[0].model.as_ptr(),
            state.entries[1].model.as_ptr(),
            "incremental append must reuse the retained model allocation too"
        );
    }

    #[test]
    fn cache_pressure_keeps_the_file_being_reported() {
        let sandbox = crate::testutil::Sandbox::new("token-cache-pressure");
        let mut monitor = TokenUsageMonitor::new();
        for index in 0..8001 {
            let key = sandbox.path().join(format!("{index}.jsonl"));
            monitor
                .states
                .insert(key.to_string_lossy().into_owned(), FileState::default());
        }
        // Choose the first eviction candidate from this exact map. Updating an
        // existing state does not change its bucket, making the old failure deterministic.
        let key = monitor.states.keys().next().unwrap().clone();
        let path = PathBuf::from(&key);
        fs::write(&path, format!("{}\n", claude_line("cache-pressure-model"))).unwrap();
        let first = monitor.parse_file(&path, 0);
        assert_eq!(
            (first.0, first.2),
            (4000, 4000),
            "cache eviction must not turn a parsed file into zero usage"
        );
        assert_eq!(first.4["cache-pressure-model"].0, 4000);
        assert!(monitor.states.len() <= 8000);
        assert_eq!(
            monitor.parse_file(&path, 0).2,
            4000,
            "the unchanged warm read must retain the same total"
        );
        use std::io::Write;
        writeln!(
            fs::OpenOptions::new().append(true).open(&path).unwrap(),
            "{}",
            claude_line("cache-pressure-model")
        )
        .unwrap();
        assert_eq!(
            monitor.parse_file(&path, 0).2,
            8000,
            "append must extend the retained state without losing or duplicating usage"
        );
    }

    #[test]
    fn cache_pressure_preserves_complete_report_across_files() {
        let sandbox = crate::testutil::Sandbox::new("token-report-cache-pressure");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let header = concat!(
            "{\"type\":\"session_meta\",\"payload\":{\"id\":\"thread-one\",\"session_id\":\"session-one\",\"model_provider\":\"fixture-provider\"}}\n",
            "{\"type\":\"turn_context\",\"payload\":{\"turn_id\":\"turn-one\",\"model\":\"fixture-model\"}}\n"
        );
        for index in 0..8001 {
            let mut record: Value = serde_json::from_str(&codex_record_at(
                150,
                0,
                0,
                &format!("response-{index}"),
                &timestamp,
            ))
            .unwrap();
            record["payload"]["thread_id"] = "thread-one".into();
            record["payload"]["session_id"] = "session-one".into();
            record["payload"]["turn_id"] = "turn-one".into();
            fs::write(
                sandbox.path().join(format!("{index}.jsonl")),
                format!("{header}{record}\n"),
            )
            .unwrap();
        }
        let profile = one_root_profile("cache-pressure", &sandbox.path().to_string_lossy());
        let mut monitor = TokenUsageMonitor::new();
        for _ in 0..2 {
            let report = monitor.monitor(&profile);
            assert_eq!(
                (report.usage.tokens24h, report.usage.tokens_total),
                (1_200_150, 1_200_150)
            );
            assert_eq!(
                report.models24h.iter().map(|m| m.tokens).sum::<i64>(),
                1_200_150
            );
            assert_eq!(
                report.models_total.iter().map(|m| m.tokens).sum::<i64>(),
                1_200_150
            );
            assert_eq!(
                report
                    .hourly30d
                    .iter()
                    .map(|(_, tokens)| tokens)
                    .sum::<i64>(),
                1_200_150,
                "charts cannot depend on which files remain cached at the end of the scan"
            );
            assert_eq!(
                (
                    report.context24h.matched_tokens,
                    report.context24h.unmatched_tokens
                ),
                (1_200_150, 0)
            );
            assert!(monitor.states.len() <= 8000);
        }
    }

    /// Claude 方言的一行：3000 输入 + 1000 输出 = 净 4000 tokens
    fn claude_line(model: &str) -> String {
        format!(
            r#"{{"message":{{"model":"{model}","usage":{{"input_tokens":3000,"output_tokens":1000}}}}}}"#
        )
    }

    #[test]
    fn minimax_ledger_excludes_reads_includes_writes_and_preserves_ranges_models_and_buckets() {
        let sandbox = crate::testutil::Sandbox::new("minimax-tokens");
        let path = sandbox.path().join("runtime.sqlite");
        let connection = rusqlite::Connection::open(&path).unwrap();
        connection.execute_batch("CREATE TABLE local_runtime_token_usage(ts INTEGER,input_tokens INTEGER,output_tokens INTEGER,reasoning_tokens INTEGER,cache_read_tokens INTEGER,cache_write_tokens INTEGER,cost_usd REAL,model TEXT);").unwrap();
        let now = now_ms();
        connection.execute("INSERT INTO local_runtime_token_usage VALUES(?1,100,20,5,10000,20000,0.25,'fixture-new')",[now]).unwrap();
        connection.execute("INSERT INTO local_runtime_token_usage VALUES(?1,200,30,0,10000,20000,0.75,'fixture-old')",[now-172800000]).unwrap();
        let mut profile = crate::registry::builtin()
            .into_iter()
            .find(|p| p.id == "minimaxcode")
            .unwrap();
        profile.session_database.as_mut().unwrap().path = path.to_string_lossy().into();
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(report.usage.tokens24h, 20125);
        assert_eq!(report.usage.tokens_total, 40355);
        assert_eq!(report.models24h.len(), 1);
        assert_eq!(report.models_total.len(), 2);
        assert_eq!(report.hourly30d.iter().map(|(_, t)| t).sum::<i64>(), 40355);
        assert_eq!(monitor.range_totals(&profile, 86400000, now).0, 20125);
        assert_eq!(monitor.range_totals(&profile, 604800000, now).0, 40355);
    }

    #[test]
    fn claude_content_blocks_and_stream_updates_count_one_complete_call() {
        let sandbox = crate::testutil::Sandbox::new("claude-call-identity");
        let path = sandbox.path().join("calls.jsonl");
        let record = |uuid: &str, output: i64| {
            format!(
                r#"{{"uuid":"{uuid}","timestamp":"2026-10-02T00:00:00Z","message":{{"id":"msg-one","model":"claude-test","usage":{{"input_tokens":100,"output_tokens":{output}}}}}}}"#
            )
        };
        fs::write(
            &path,
            format!("{}\n{}\n", record("block-1", 10), record("block-2", 30)),
        )
        .unwrap();
        let mut monitor = TokenUsageMonitor::new();
        assert_eq!(monitor.parse_file(&path, 0).2, 130);
        use std::io::Write;
        writeln!(
            fs::OpenOptions::new().append(true).open(&path).unwrap(),
            "{}",
            record("block-3", 50)
        )
        .unwrap();
        assert_eq!(monitor.parse_file(&path, 0).2, 150);
        assert_eq!(monitor.parse_file(&path, 0).2, 150);
    }

    #[test]
    fn workbuddy_provider_arrays_and_completed_calls_use_exclusive_input() {
        let doc = r#"{"id":"call-1","type":"message","role":"assistant","status":"completed","completedAt":"2026-10-02T00:00:00Z","providerData":{"requestModelId":"fixture","usage":{"inputTokens":1000,"outputTokens":50,"inputTokensDetails":[{"cached_tokens":900}]},"rawUsage":{"prompt_cache_miss_tokens":0}}}"#;
        assert_eq!(parse_usage_line(doc).unwrap().tokens, 150);
        assert!(parse_usage_line(&doc.replace("completed", "in_progress")).is_none());
        let function = doc
            .replace("\"type\":\"message\"", "\"type\":\"function_call\"")
            .replace("\"status\":\"completed\"", "\"status\":\"in_progress\"");
        assert_eq!(parse_usage_line(&function).unwrap().tokens, 150);
    }

    #[test]
    fn zcode_canonical_database_replaces_mirror_and_preserves_periods() {
        let sandbox = crate::testutil::Sandbox::new("zcode-canonical-usage");
        let db = sandbox.path().join("db.sqlite");
        let c = rusqlite::Connection::open(&db).unwrap();
        c.execute_batch("CREATE TABLE message(id TEXT,time_created INTEGER,data TEXT);")
            .unwrap();
        let now = now_ms();
        c.execute("INSERT INTO message VALUES('new',?1,?2)",rusqlite::params![now,r#"{"role":"assistant","modelID":"new","tokens":{"input":1000,"output":100,"reasoning":60,"cache":{"read":900}}}"#]).unwrap();
        c.execute(
            "INSERT INTO message VALUES('old',?1,?2)",
            rusqlite::params![
                now - 172800000,
                r#"{"role":"assistant","modelID":"old","tokens":{"input":200,"output":30}}"#
            ],
        )
        .unwrap();
        assert_eq!(
            c.query_row("SELECT COUNT(*) FROM message", [], |r| r.get::<_, i64>(0))
                .unwrap(),
            2
        );
        assert_eq!(
            c.query_row(
                "SELECT COUNT(*) FROM message WHERE json_valid(data)",
                [],
                |r| r.get::<_, i64>(0)
            )
            .unwrap(),
            2
        );
        assert_eq!(
            query_inclusive_messages(&db.to_string_lossy(), now - 86400000)
                .unwrap()
                .tokens_total,
            430
        );
        fs::write(
            sandbox.path().join("mirror.jsonl"),
            format!("{}\n", claude_line("mirror")),
        )
        .unwrap();
        let mut p = one_root_profile("fixture", &sandbox.path().to_string_lossy());
        p.token_roots.insert(0, db.to_string_lossy().into());
        let mut m = TokenUsageMonitor::new();
        let r = m.monitor(&p);
        assert_eq!(r.usage.tokens24h, 200);
        assert_eq!(r.usage.tokens_total, 430);
        assert_eq!(r.models24h.len(), 1);
        assert_eq!(r.models_total.len(), 2);
        assert_eq!(r.hourly30d.iter().map(|(_, t)| t).sum::<i64>(), 430);
        assert_eq!(m.range_totals(&p, 86400000, now).0, 200);
    }

    #[test]
    fn cumulative_models_include_folded_jsonl_history() {
        let sandbox = crate::testutil::Sandbox::new("models-history");
        fs::write(sandbox.path().join("history.jsonl"),"{\"timestamp\":\"2020-01-01T00:00:00Z\",\"message\":{\"model\":\"historic\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20}}}\n").unwrap();
        let r = TokenUsageMonitor::new().monitor(&one_root_profile(
            "fixture",
            &sandbox.path().to_string_lossy(),
        ));
        assert_eq!(r.usage.tokens_total, 120);
        assert!(r.models24h.is_empty());
        assert_eq!(r.models_total[0].tokens, 120);
        assert_eq!(r.models_total[0].model, "historic");
    }

    #[test]
    #[ignore = "Opt-in local counters only comparison; never prints session text"]
    fn local_vibe_reference_totals_match_runtime_reader() {
        let path =
            std::env::var("AGENTISLAND_TOKEN_REFERENCE").expect("counter reference path required");
        let expected: Value = serde_json::from_str(&fs::read_to_string(path).unwrap()).unwrap();
        for p in crate::registry::builtin() {
            if let Some(total) = expected.get(&p.id).and_then(Value::as_i64) {
                let report = TokenUsageMonitor::new().monitor(&p);
                assert_eq!(
                    report.usage.tokens_total, total,
                    "{} counter contract",
                    p.id
                );
                println!("{}: counters match", p.id);
            }
        }
    }

    #[test]
    fn cost_comes_from_the_shared_estimator() {
        let parsed = parse_usage_line(&claude_line("claude-3-7-sonnet")).expect("应解析出用量");
        assert_eq!(parsed.tokens, 4000);
        // 3:1 混合价 = (3*3 + 15)/4 = 6.0 美元/百万 → 4000 tokens = $0.024
        assert!((parsed.cost - 0.024).abs() < 1e-12, "cost={}", parsed.cost);
    }

    #[test]
    fn unknown_model_gets_no_invented_cost() {
        // 旧实现对任何非 claude 模型兜底 (1.25,10.0)，于是编出一个成本
        let parsed = parse_usage_line(&claude_line("some-local-finetune")).expect("应解析出用量");
        assert_eq!(parsed.cost, 0.0, "费率表里没有的模型不许编成本");
        assert_eq!(parsed.tokens, 4000, "用量照记，只是不报钱数");
    }

    #[test]
    fn glm_is_not_priced_on_either_side() {
        // 23 号对照表点名过：旧 Rust 给 glm 编了 (0.55,2.0)，而 Swift 表里没有这一条
        let parsed = parse_usage_line(&claude_line("glm-4")).expect("应解析出用量");
        assert_eq!(parsed.cost, 0.0);
    }

    // ── JSONL 净口径与去重（对齐 StructuredTokenUsageIndex）────────────────────

    #[test]
    fn optimization_regression_hourly_chart_does_not_include_other_agents() {
        let a = crate::testutil::Sandbox::new("hourly-agent-a");
        let b = crate::testutil::Sandbox::new("hourly-agent-b");
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        std::fs::write(
            a.path().join("a.jsonl"),
            format!("{}\n", codex_record_at(150, 0, 0, "a", &timestamp)),
        )
        .unwrap();
        std::fs::write(
            b.path().join("b.jsonl"),
            format!("{}\n", codex_record_at(20, 0, 0, "b", &timestamp)),
        )
        .unwrap();
        let mut monitor = TokenUsageMonitor::new();
        let first = one_root_profile("a", &a.path().to_string_lossy());
        let second = one_root_profile("b", &b.path().to_string_lossy());
        assert_eq!(sum_hourly(&monitor.monitor(&first)), 150);
        assert_eq!(
            sum_hourly(&monitor.monitor(&second)),
            20,
            "an agent chart must only use its own source files"
        );
        assert_eq!(
            sum_hourly(&monitor.monitor(&first)),
            150,
            "cache reuse cannot contaminate the original agent"
        );
    }

    #[test]
    fn optimization_regression_overlapping_roots_do_not_double_count() {
        let sandbox = crate::testutil::Sandbox::new("overlap-token-roots");
        std::fs::create_dir_all(sandbox.path().join("nested")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        std::fs::write(
            sandbox.path().join("nested/a.jsonl"),
            format!("{}\n", codex_record_at(150, 0, 0, "a", &timestamp)),
        )
        .unwrap();
        let mut profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        profile
            .token_roots
            .push(sandbox.path().join("nested").to_string_lossy().into_owned());
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(
            report.usage.tokens24h, 150,
            "one physical source reached through two roots must not be counted twice"
        );
        // 周期口径走的是另一条枚举路径，必须同样去重，否则同一份明细会在
        // 「24h」与「上一周期」两个出口给出两个数。
        let (range_tokens, _) = monitor.range_totals(&profile, 86_400_000, now_ms());
        assert_eq!(
            range_tokens, 150,
            "range totals must reuse the same path deduplication as the 24h report"
        );
    }

    /// Codex 跨文件归并：同一个 `response_id` 出现在两份文件里只算一份。
    ///
    /// 这是五个来源里唯一做了跨文件归并的方言——上游协议（固定提交 b6e8a2e）承诺
    /// response_id 是「一次 Responses API completion 的精确用量」，且明言
    /// not accumulated / estimated / replayed；本机 7955 条记录 7955 个不同 id 印证。
    ///
    /// 其余方言（Claude / ZCode / WorkBuddy）**刻意不归并**：它们的 id 字段本机取证
    /// 都不能证明是调用级身份，强行归并会把两次真实请求合并成一次（静默少计），
    /// 比重复多计更坏。见 `cross_file_duplicate_responses_of_unverified_identities_are_counted_per_source`。
    /// 尝试账目对账：同一响应被重抄/重试时，**用量只计一次，次数照实记**。
    ///
    /// 恒等式 `requests + duplicates == records` 就是「不双计」的可核对形式：
    /// 少了它，重试在账本上等于没发生，用户看到的请求数永远等于尝试数。
    #[test]
    fn attempts_are_counted_even_when_duplicates_are_not_billed() {
        let sandbox = crate::testutil::Sandbox::new("attempt-ledger");
        std::fs::create_dir_all(sandbox.path().join("a")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        // 同一响应 id 两行（resume/重试）：用量一次，尝试两次
        let body = format!(
            "{}\n{}\n",
            codex_record_at(150, 0, 0, "shared-response", &timestamp),
            codex_record_at(150, 0, 0, "shared-response", &timestamp)
        );
        std::fs::write(sandbox.path().join("a/one.jsonl"), &body).unwrap();
        let profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(report.usage.tokens24h, 150, "重复响应不许重复计费");
        let ledger = monitor.attempt_ledger();
        assert_eq!(ledger.records, 2, "两行记录 = 两次尝试");
        assert_eq!(ledger.requests, 1, "同一响应 id 只算一次请求");
        assert_eq!(ledger.duplicates, 1);
        assert_eq!(
            ledger.requests + ledger.duplicates,
            ledger.records,
            "请求 + 重复必须等于记录总数"
        );
    }

    /// 上一个用例的对照：新响应 id 不该被算成重复。
    #[test]
    fn a_second_distinct_response_is_a_new_request_not_a_duplicate() {
        let sandbox = crate::testutil::Sandbox::new("attempt-ledger-distinct");
        std::fs::create_dir_all(sandbox.path().join("a")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let body = format!(
            "{}\n{}\n",
            codex_record_at(150, 0, 0, "response-one", &timestamp),
            codex_record_at(200, 0, 0, "response-two", &timestamp)
        );
        std::fs::write(sandbox.path().join("a/one.jsonl"), &body).unwrap();
        let profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(report.usage.tokens24h, 350);
        let ledger = monitor.attempt_ledger();
        assert_eq!(
            (ledger.records, ledger.requests, ledger.duplicates),
            (2, 2, 0)
        );
    }

    #[test]
    fn cross_file_duplicate_codex_responses_are_counted_once() {
        let sandbox = crate::testutil::Sandbox::new("cross-file-merge");
        std::fs::create_dir_all(sandbox.path().join("a")).unwrap();
        std::fs::create_dir_all(sandbox.path().join("b")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let body = format!(
            "{}\n",
            codex_record_at(150, 0, 0, "shared-response", &timestamp)
        );
        std::fs::write(sandbox.path().join("a/one.jsonl"), &body).unwrap();
        std::fs::write(sandbox.path().join("b/two.jsonl"), &body).unwrap();
        let profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(
            report.usage.tokens24h, 150,
            "one response copied into two files is one call, not two"
        );
        // 索引只在**一轮完整扫描内**有意义，诊断报的是最近一次枚举的状态
        assert_eq!(
            monitor.diagnostic_cache().cross_file_keys,
            1,
            "the merge index holds exactly the one merged response identity"
        );
        // 周期口径走另一条枚举路径，从空索引重扫，必须给出同一个数
        let (range_tokens, _) = monitor.range_totals(&profile, 86_400_000, now_ms());
        assert_eq!(
            range_tokens, 150,
            "range totals must reuse the same cross-file merge as the 24h report"
        );
    }

    /// 未取证身份**不得**被顺手归并。三个方言各自的 id 字段都被本机取证否掉了
    /// 「一次计费调用」这个解释，所以跨文件出现仍各算一份。
    #[test]
    fn cross_file_duplicate_responses_of_unverified_identities_are_counted_per_source() {
        let sandbox = crate::testutil::Sandbox::new("cross-file-unverified");
        std::fs::create_dir_all(sandbox.path().join("a")).unwrap();
        std::fs::create_dir_all(sandbox.path().join("b")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        // WorkBuddy：`doc.id` 唯一，但同一 conversationRequestId 下挂着几十上百行
        // usage（本机最多 131 行）——它是行身份，不是调用身份。
        let workbuddy = format!(
            r#"{{"id":"shared-row","type":"message","role":"assistant","status":"completed","completedAt":"{timestamp}","providerData":{{"requestModelId":"fixture","usage":{{"inputTokens":1000,"outputTokens":50,"inputTokensDetails":[{{"cached_tokens":900}}]}},"rawUsage":{{"prompt_cache_miss_tokens":0}}}}}}"#
        );
        std::fs::write(sandbox.path().join("a/one.jsonl"), format!("{workbuddy}\n")).unwrap();
        std::fs::write(sandbox.path().join("b/two.jsonl"), format!("{workbuddy}\n")).unwrap();
        let profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        let report = TokenUsageMonitor::new().monitor(&profile);
        assert_eq!(
            report.usage.tokens24h, 300,
            "an unverified identity stays per-file: over-counting is safer than silent under-counting"
        );
    }

    /// 归并必须只对**同一次实际请求**生效：两个不同 response_id 的独立请求
    /// 即使在两份文件里也必须各算一份。这是防「把索引写成宽匹配」的回归。
    #[test]
    fn independent_codex_requests_across_files_are_not_merged() {
        let sandbox = crate::testutil::Sandbox::new("cross-file-independent");
        std::fs::create_dir_all(sandbox.path().join("a")).unwrap();
        std::fs::create_dir_all(sandbox.path().join("b")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        std::fs::write(
            sandbox.path().join("a/one.jsonl"),
            format!("{}\n", codex_record_at(150, 0, 0, "resp-a", &timestamp)),
        )
        .unwrap();
        std::fs::write(
            sandbox.path().join("b/two.jsonl"),
            format!("{}\n", codex_record_at(150, 0, 0, "resp-b", &timestamp)),
        )
        .unwrap();
        let profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        let report = TokenUsageMonitor::new().monitor(&profile);
        assert_eq!(
            report.usage.tokens24h, 300,
            "two real requests stay two calls even when spread across files"
        );
    }

    /// 同一响应在**同一份文件**里抄第二遍（resume/fork 的常见形状）仍只算一份：
    /// 跨文件归并没有削弱文件内去重。
    #[test]
    fn same_file_duplicate_codex_response_is_counted_once() {
        let sandbox = crate::testutil::Sandbox::new("same-file-duplicate");
        std::fs::create_dir_all(sandbox.path().join("a")).unwrap();
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let record = codex_record_at(150, 0, 0, "resp-1", &timestamp);
        std::fs::write(
            sandbox.path().join("a/one.jsonl"),
            format!("{record}\n{record}\n"),
        )
        .unwrap();
        let profile = one_root_profile("a", &sandbox.path().to_string_lossy());
        let report = TokenUsageMonitor::new().monitor(&profile);
        assert_eq!(report.usage.tokens24h, 150);
    }

    fn assert_merged_report(report: &TokenReport, recent: i64, total: i64, matched: i64) {
        assert_eq!(
            (report.usage.tokens24h, report.usage.tokens_total),
            (recent, total)
        );
        assert_eq!(sum_hourly(report), recent);
        assert_eq!(
            report.models24h.iter().map(|m| m.tokens).sum::<i64>(),
            recent
        );
        assert_eq!(
            report.models_total.iter().map(|m| m.tokens).sum::<i64>(),
            total
        );
        assert_eq!(
            report.models24h.iter().map(|m| m.cost).sum::<f64>(),
            report.usage.cost24h
        );
        assert_eq!(
            report.models_total.iter().map(|m| m.cost).sum::<f64>(),
            report.usage.cost_total
        );
        assert_eq!(
            (
                report.context24h.matched_tokens,
                report.context24h.unmatched_tokens
            ),
            (matched, recent - matched)
        );
        assert_eq!(
            report
                .context24h
                .rows
                .iter()
                .map(|row| row.tokens)
                .sum::<i64>()
                + report.context24h.other_matched_tokens,
            matched
        );
    }

    fn two_copy_profile(sandbox: &crate::testutil::Sandbox) -> crate::models::AgentProfile {
        for dir in ["a", "b"] {
            fs::create_dir_all(sandbox.path().join(dir)).unwrap();
        }
        let mut profile = one_root_profile("copies", &sandbox.path().join("a").to_string_lossy());
        profile
            .token_roots
            .push(sandbox.path().join("b").to_string_lossy().into_owned());
        profile
    }

    fn contextual_codex_record(id: &str, timestamp: &str, provider: &str) -> String {
        let mut record: Value =
            serde_json::from_str(&codex_record_at(140, 30, 40, id, timestamp)).unwrap();
        record["payload"]["thread_id"] = "thread-one".into();
        record["payload"]["session_id"] = "session-one".into();
        record["payload"]["turn_id"] = "turn-one".into();
        format!(concat!(
            "{{\"type\":\"session_meta\",\"payload\":{{\"id\":\"thread-one\",\"session_id\":\"session-one\",\"model_provider\":\"{}\"}}}}\n",
            "{{\"type\":\"turn_context\",\"payload\":{{\"turn_id\":\"turn-one\",\"model\":\"fixture-model\"}}}}\n",
            "{}\n"), provider, record)
    }

    #[test]
    fn cross_file_merge_rebuilds_independently_warmed_profiles_and_entrypoints() {
        let sandbox = crate::testutil::Sandbox::new("merge-warm-profiles");
        let mut profile = two_copy_profile(&sandbox);
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        for dir in ["a", "b"] {
            fs::write(
                sandbox.path().join(dir).join("copy.jsonl"),
                contextual_codex_record("shared", &timestamp, "fixture-provider"),
            )
            .unwrap();
        }
        let mut monitor = TokenUsageMonitor::new();
        for root in &profile.token_roots {
            let single = one_root_profile("single", root);
            assert_merged_report(&monitor.monitor(&single), 150, 150, 150);
        }
        for _ in 0..3 {
            assert_merged_report(&monitor.monitor(&profile), 150, 150, 150);
            assert_eq!(
                monitor.range_totals(&profile, 86_400_000, now_ms()),
                (150, 0.0)
            );
            profile.token_roots.reverse();
        }
    }

    #[test]
    fn cross_file_merge_preserves_append_eviction_and_surviving_copy() {
        use std::io::Write;
        for budget in [CACHE_BUDGET_BYTES, 0] {
            let sandbox = crate::testutil::Sandbox::new("merge-append-evict");
            let mut profile = two_copy_profile(&sandbox);
            let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
            let body = contextual_codex_record("shared", &timestamp, "fixture-provider");
            let first = sandbox.path().join("a/copy.jsonl");
            let second = sandbox.path().join("b/copy.jsonl");
            fs::write(&first, &body).unwrap();
            fs::write(&second, &body).unwrap();
            let mut monitor = TokenUsageMonitor::new();
            monitor.cache_budget = budget;
            assert_merged_report(&monitor.monitor(&profile), 150, 150, 150);
            // 第二份之前可能完全被过滤；追加副本与新调用必须同时正确处理。
            write!(
                fs::OpenOptions::new().append(true).open(&second).unwrap(),
                "{}{}",
                body,
                contextual_codex_record("new", &timestamp, "fixture-provider")
            )
            .unwrap();
            for _ in 0..2 {
                assert_merged_report(&monitor.monitor(&profile), 300, 300, 300);
                assert_eq!(
                    monitor.range_totals(&profile, 86_400_000, now_ms()),
                    (300, 0.0)
                );
                profile.token_roots.reverse();
            }
            fs::remove_file(first).unwrap();
            assert_merged_report(&monitor.monitor(&profile), 300, 300, 300);
            assert!(monitor.cache_charge() <= monitor.cache_budget);
        }
    }

    #[test]
    fn cross_file_merge_restores_filtered_copy_when_owner_disappears() {
        let sandbox = crate::testutil::Sandbox::new("merge-owner-removal");
        let profile = two_copy_profile(&sandbox);
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        for dir in ["a", "b"] {
            fs::write(
                sandbox.path().join(dir).join("copy.jsonl"),
                budget_record("shared", &timestamp),
            )
            .unwrap();
        }
        let mut monitor = TokenUsageMonitor::new();
        assert_merged_report(&monitor.monitor(&profile), 150, 150, 0);
        fs::remove_file(sandbox.path().join("a/copy.jsonl")).unwrap();
        assert_merged_report(&monitor.monitor(&profile), 150, 150, 0);
        assert_eq!(
            monitor.range_totals(&profile, 86_400_000, now_ms()),
            (150, 0.0)
        );
    }

    #[test]
    fn cross_file_merge_replays_folded_identities_before_append_and_range() {
        use std::io::Write;
        let sandbox = crate::testutil::Sandbox::new("merge-folded-replay");
        let mut profile = two_copy_profile(&sandbox);
        let old = iso_utc_from_ms(now_ms() - RETENTION_MS - 86_400_000);
        let recent = iso_utc_from_ms(now_ms() - 3_600_000);
        for dir in ["a", "b"] {
            fs::write(
                sandbox.path().join(dir).join("copy.jsonl"),
                budget_record("old-shared", &old),
            )
            .unwrap();
        }
        let mut monitor = TokenUsageMonitor::new();
        assert_merged_report(&monitor.monitor(&profile), 0, 150, 0);
        // 已折入的身份也必须重放；副本的新尾段不能把它再次计入累计。
        write!(
            fs::OpenOptions::new()
                .append(true)
                .open(sandbox.path().join("b/copy.jsonl"))
                .unwrap(),
            "{}{}",
            budget_record("old-shared", &old),
            budget_record("new", &recent)
        )
        .unwrap();
        for _ in 0..3 {
            assert_merged_report(&monitor.monitor(&profile), 150, 300, 0);
            assert_eq!(
                monitor.range_totals(&profile, 86_400_000, now_ms()),
                (150, 0.0)
            );
            profile.token_roots.reverse();
        }
    }

    #[test]
    fn cross_file_merge_context_conflicts_are_unknown_after_eviction() {
        let sandbox = crate::testutil::Sandbox::new("merge-context-conflict");
        let mut profile = two_copy_profile(&sandbox);
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        fs::write(
            sandbox.path().join("a/copy.jsonl"),
            contextual_codex_record("shared", &timestamp, "provider-a"),
        )
        .unwrap();
        fs::write(
            sandbox.path().join("b/copy.jsonl"),
            contextual_codex_record("shared", &timestamp, "provider-b"),
        )
        .unwrap();
        let mut monitor = TokenUsageMonitor::new();
        monitor.cache_budget = 0;
        for _ in 0..2 {
            assert_merged_report(&monitor.monitor(&profile), 150, 150, 0);
            assert!(monitor.states.is_empty());
            profile.token_roots.reverse();
        }
    }

    #[test]
    fn cross_file_merge_keeps_unverified_dialects_costs_and_missing_ids_per_file() {
        let sandbox = crate::testutil::Sandbox::new("merge-unverified-cost");
        let mut profile = two_copy_profile(&sandbox);
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        let claude = serde_json::json!({"timestamp": timestamp, "message": {
            "id": "claude-row", "model": "claude-3-7-sonnet", "usage": {
                "input_tokens": 110, "output_tokens": 40, "cache_read_input_tokens": 30
            }
        }});
        let zcode = serde_json::json!({"timestamp": timestamp, "requestId": "zcode-row",
            "response": {"usage": {"inputTokens": 140, "cacheReadTokens": 30, "outputTokens": 40}}});
        let mut missing: Value =
            serde_json::from_str(&codex_record_at(140, 30, 40, "unused", &timestamp)).unwrap();
        missing["payload"]
            .as_object_mut()
            .unwrap()
            .remove("response_id");
        let body = format!(
            "{}{claude}\n{zcode}\n{missing}\n",
            contextual_codex_record("shared", &timestamp, "fixture-provider")
        );
        for dir in ["a", "b"] {
            fs::write(sandbox.path().join(dir).join("copy.jsonl"), &body).unwrap();
        }
        let mut monitor = TokenUsageMonitor::new();
        let expected_cost = 2.0 * cost::estimate_cost("claude-3-7-sonnet", 150).unwrap();
        assert!(expected_cost > 0.0);
        for _ in 0..3 {
            let report = monitor.monitor(&profile);
            assert_merged_report(&report, 1050, 1050, 150);
            assert!((report.usage.cost24h - expected_cost).abs() < 1e-12);
            assert_eq!(report.usage.cost_total, report.usage.cost24h);
            assert!(report.usage.cost_estimated);
            let (tokens, cost) = monitor.range_totals(&profile, 86_400_000, now_ms());
            assert_eq!(tokens, 1050);
            assert!((cost - expected_cost).abs() < 1e-12);
            profile.token_roots.reverse();
        }
    }

    #[test]
    fn cross_file_scan_releases_keys_and_buckets_after_each_entrypoint() {
        let sandbox = crate::testutil::Sandbox::new("merge-scan-lifetime");
        let profile = two_copy_profile(&sandbox);
        let timestamp = iso_utc_from_ms(now_ms() - 3_600_000);
        fs::write(
            sandbox.path().join("a/copy.jsonl"),
            budget_record(&"x".repeat(131_072), &timestamp),
        )
        .unwrap();
        let mut monitor = TokenUsageMonitor::new();
        monitor.cache_budget = 0;
        for _ in 0..2 {
            assert_merged_report(&monitor.monitor(&profile), 150, 150, 0);
            assert_eq!(monitor.diagnostic_cache().cross_file_keys, 1);
            assert_eq!(
                monitor.scan_index.capacity(),
                0,
                "scan buckets must not survive reporting"
            );
            assert_eq!(monitor.cache_charge(), 0);
            assert_eq!(
                monitor.range_totals(&profile, 86_400_000, now_ms()),
                (150, 0.0)
            );
            assert_eq!(monitor.scan_index.capacity(), 0);
        }
    }

    fn codex_record(input: i64, cached: i64, output: i64, response_id: &str) -> String {
        codex_record_at(
            input,
            cached,
            output,
            response_id,
            "2020-01-01T00:00:00.000Z",
        )
    }

    fn codex_record_at(
        input: i64,
        cached: i64,
        output: i64,
        response_id: &str,
        iso: &str,
    ) -> String {
        format!(
            r#"{{"type":"token_usage_record","timestamp":"{iso}","payload":{{"response_id":"{response_id}","usage":{{"input_tokens":{input},"cached_input_tokens":{cached},"output_tokens":{output},"cache_write_input_tokens":0}}}}}}"#
        )
    }

    /// 沙箱取名带**序号**：`as_nanos()` 在 macOS 上分辨率很粗，并行用例会撞名，
    /// 于是两个用例共用一个目录、先结束的把另一个的文件删掉（表现为「偶发挂几条」）。
    static NEXT_SANDBOX: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);

    pub(super) fn temp_dir(tag: &str) -> std::path::PathBuf {
        let serial = NEXT_SANDBOX.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
        let dir = std::env::temp_dir().join(format!(
            "agentisland-tokens-{tag}-{}-{}-{serial}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn sum_hourly(report: &TokenReport) -> i64 {
        report.hourly30d.iter().map(|(_, v)| *v).sum()
    }

    fn one_root_profile(id: &str, root: &str) -> crate::models::AgentProfile {
        crate::models::AgentProfile {
            bundle_ids: vec![],
            id: id.into(),
            name: "Fixture".into(),
            glyph: String::new(),
            emoji: String::new(),
            process_names: vec![],
            cmdline_hints: vec![],
            path_excludes: vec![],
            path_contains: vec![],
            cpu_floor: None,
            session_dirs: vec![],
            token_roots: vec![root.to_string()],
            token_alert_floor: None,
            session_dialect: crate::models::SessionDialect::GenericTail,
            session_database: None,
            category: "assistant".into(),
        }
    }

    #[test]
    fn net_tokens_exclude_cache_hits_like_swift() {
        // 本机真实一行的数值（codex）：input 43449 / cached 41728 / output 200。
        // Swift 口径 = max(input-cached,0)+output = 1921；
        // 旧 Rust 口径 = input+output+cache_write = 43649（虚高 23 倍，整批 29 倍）。
        let parsed =
            parse_usage_line(&codex_record(43_449, 41_728, 200, "resp-1")).expect("应解析");
        assert_eq!(parsed.tokens, 1_921, "缓存命中的上下文不许当新输入全额计");
        assert_ne!(parsed.tokens, 43_649, "43649 是被修掉的那个数");
        // 缓存命中比输入还多时下限为 0，不许出现负数
        let clamped = parse_usage_line(&codex_record(100, 9_999, 40, "resp-2")).expect("应解析");
        assert_eq!(clamped.tokens, 40);
    }

    #[test]
    fn codex_reads_only_the_token_usage_record_family() {
        // 同一份日志里两族并存（本机 26 份里 21 份两者都有）：只认一族，否则同一笔用量计两遍
        let other_family = r#"{"type":"event_msg","timestamp":"2020-01-01T00:00:00.000Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":50}}}}"#;
        assert!(
            parse_usage_line(other_family).is_none(),
            "另一族不得再被计入"
        );

        let parsed = parse_usage_line(&codex_record(1_000, 900, 50, "resp-7")).expect("应解析");
        assert_eq!(parsed.tokens, 150);
        assert_eq!(
            parsed.id.as_deref(),
            Some("resp-7"),
            "去重键取自 payload.response_id"
        );
        // 这一族记录里没有模型名：落 unknown，不许编一个
        assert_eq!(parsed.model, "unknown");
    }

    #[test]
    fn anthropic_uses_its_own_cache_key_and_falls_back_to_uuid() {
        let line = r#"{"id":"msg_1","timestamp":"2020-01-01T00:00:00.000Z","message":{"model":"claude-3-7-sonnet","usage":{"input_tokens":5000,"cache_read_input_tokens":4800,"cache_creation_input_tokens":700,"output_tokens":120}}}"#;
        let parsed = parse_usage_line(line).expect("应解析");
        // Fresh input 5000 + cache creation 700 + output 120; cache reads are separate.
        assert_eq!(parsed.tokens, 5_820);
        assert_eq!(parsed.id.as_deref(), Some("msg_1"));

        let by_uuid = r#"{"uuid":"u-9","timestamp":"2020-01-01T00:00:00.000Z","message":{"usage":{"input_tokens":10,"output_tokens":5}}}"#;
        assert_eq!(
            parse_usage_line(by_uuid).unwrap().id.as_deref(),
            Some("u-9"),
            "没有 id 时用 uuid 兜底"
        );
    }

    #[test]
    fn zcode_rollout_keeps_its_own_shape_and_cache_key() {
        let line = r#"{"requestId":"req-7","completedAt":"2020-01-01T00:00:00.000Z","model":{"modelId":"glm-4"},"response":{"responseId":"r1","usage":{"inputTokens":900,"cacheReadTokens":850,"outputTokens":30,"cacheWriteTokens":10}}}"#;
        let parsed = parse_usage_line(line).expect("应解析");
        // (900-850) + 30 = 80；cacheWrite 不进净消耗
        assert_eq!(parsed.tokens, 80);
        assert_eq!(parsed.id.as_deref(), Some("req-7"));
        assert_eq!(parsed.model, "glm-4");
    }

    #[test]
    fn lines_without_a_usage_marker_are_skipped_without_panicking() {
        // 日志里 99% 以上是对话正文：不含 "usage" 的行直接跳过
        assert!(parse_usage_line(r#"{"type":"message","text":"hello world"}"#).is_none());
        assert!(parse_usage_line("not json at all").is_none());
        assert!(parse_usage_line("").is_none());
    }

    #[test]
    fn duplicate_responses_in_one_file_are_counted_once() {
        // resume/fork 会把同一响应在同一份文件里抄第二遍：靠记录自带的 id 去重
        let dir = temp_dir("dedup");
        let a = codex_record(1_000, 900, 50, "resp-A"); // 净 150
        let b = codex_record(2_000, 1_900, 100, "resp-B"); // 净 200
        std::fs::write(dir.join("session.jsonl"), format!("{a}\n{a}\n{b}\n")).unwrap();

        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&one_root_profile("dedup", &dir.to_string_lossy()));
        assert_eq!(
            report.usage.tokens_total, 350,
            "同一 response_id 抄两遍只算一次"
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    // ── 保留窗口 / 折入 / 上限（对齐 StructuredTokenUsageIndex 的保留口径）──────

    #[test]
    fn rewriting_a_file_does_not_double_count_its_usage() {
        // 旧实现用「累加器 + 只在 size 变小时重置游标」：文件被整体重写后会把同一批用量
        // 再加一遍（这里是 150+110=260），而正确答案是「按现在这一份算，110」。
        let dir = temp_dir("rewrite");
        let file = dir.join("session.jsonl");
        std::fs::write(
            &file,
            format!("{}\n", codex_record(10_000, 9_000, 1_000, "old-long-id")),
        )
        .unwrap();
        let mut monitor = TokenUsageMonitor::new();
        let profile = one_root_profile("rewrite", &dir.to_string_lossy());
        assert_eq!(monitor.monitor(&profile).usage.tokens_total, 2_000);

        // 截短并换内容（size 变小）
        std::fs::write(&file, format!("{}\n", codex_record(200, 100, 10, "b"))).unwrap();
        assert_eq!(
            monitor.monitor(&profile).usage.tokens_total,
            110,
            "整体重写后应按现在这一份算，而不是把旧的也留着"
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn a_same_size_in_place_rewrite_is_still_detected() {
        // 日志轮转/备份恢复会出现「等长但内容换过」：只看 size 的判定会一直用旧值
        let dir = temp_dir("same-size");
        let file = dir.join("session.jsonl");
        let profile = one_root_profile("same-size", &dir.to_string_lossy());
        let first = format!("{}\n", codex_record(1_000, 900, 50, "aaaa")); // 净 150
        std::fs::write(&file, &first).unwrap();
        let mut monitor = TokenUsageMonitor::new();
        assert_eq!(monitor.monitor(&profile).usage.tokens_total, 150);

        std::thread::sleep(std::time::Duration::from_millis(10));
        let second = format!("{}\n", codex_record(1_000, 900, 60, "cccc")); // 净 160，**等长**
        assert_eq!(second.len(), first.len(), "前置不成立：两份内容必须等长");
        std::fs::write(&file, &second).unwrap();
        assert_eq!(
            monitor.monitor(&profile).usage.tokens_total,
            160,
            "等长原地重写必须靠 mtime/inode 发现，不能只看大小"
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn detail_window_covers_the_whole_thirty_day_chart() {
        // 旧实现只留 7 天明细，于是 30 天的逐小时桶实际只画得出一周。
        // 这里放 29 天前 / 8 天前 / 刚刚三条：三条都必须在 30 天桶里。
        let dir = temp_dir("window");
        let now = now_ms();
        let day = 86_400_000i64;
        let lines = [
            codex_record_at(1_000, 900, 50, "d29", &iso_utc_from_ms(now - 29 * day)),
            codex_record_at(1_000, 900, 50, "d8", &iso_utc_from_ms(now - 8 * day)),
            codex_record_at(1_000, 900, 50, "d0", &iso_utc_from_ms(now - 60_000)),
        ]
        .join("\n");
        std::fs::write(dir.join("session.jsonl"), format!("{lines}\n")).unwrap();

        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&one_root_profile("window", &dir.to_string_lossy()));
        assert_eq!(report.usage.tokens_total, 450, "三条都要进累计");
        assert_eq!(
            sum_hourly(&report),
            450,
            "29 天前与 8 天前那两条也得画得出来"
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn folding_out_of_window_detail_is_conservative() {
        // ADR 0007 的核心不变式：折的是明细，不是数字。掉出窗口的那条只进累计、不进图表。
        let dir = temp_dir("fold");
        let now = now_ms();
        let lines = [
            codex_record(1_000, 900, 50, "ancient"), // 2020-01-01，必然掉出 70 天窗口 → 净 150
            codex_record_at(1_000, 900, 50, "recent", &iso_utc_from_ms(now - 60_000)), // 净 150
        ]
        .join("\n");
        std::fs::write(dir.join("session.jsonl"), format!("{lines}\n")).unwrap();

        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&one_root_profile("fold", &dir.to_string_lossy()));
        assert_eq!(
            report.usage.tokens_total, 300,
            "折入保和：掉出窗口的那条仍计累计"
        );
        assert_eq!(sum_hourly(&report), 150, "图表只画窗口内的那条");
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn per_file_detail_cap_trims_the_oldest_without_touching_totals() {
        // 单文件明细硬上限：触顶折掉最早的，累计一条不少。
        // 期望值**写字面量**而不是引用 `MAX_DETAIL_PER_FILE`：写成常量的话，改常量时期望跟着变，
        // 这条用例就永远绿——反向验证时它确实没红，才改成现在这样（20_000 是定案口径）。
        const CAP: i64 = 20_000;
        const LINES: i64 = CAP + 1;
        let dir = temp_dir("cap");
        let now = now_ms();
        let mut body = String::new();
        for i in 0..LINES {
            body.push_str(&codex_record_at(
                1_000,
                900,
                50,
                &format!("r{i}"),
                &iso_utc_from_ms(now - 60_000 + i),
            ));
            body.push('\n');
        }
        std::fs::write(dir.join("session.jsonl"), body).unwrap();

        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&one_root_profile("cap", &dir.to_string_lossy()));
        let per = 150i64;
        assert_eq!(report.usage.tokens_total, per * LINES, "累计不受上限影响");
        assert_eq!(
            sum_hourly(&report),
            per * CAP,
            "明细被裁到上限，图表少画最早那一条（改成 20_000 以外就红了）"
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    // ── SQLite 明细源 ────────────────────────────────────────────────────────

    fn temp_db(name: &str) -> String {
        let stamp = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        std::env::temp_dir()
            .join(format!(
                "agentisland-tokens-{}-{stamp}-{name}",
                std::process::id()
            ))
            .to_string_lossy()
            .to_string()
    }

    fn seed(path: &str, statements: &[&str]) {
        let connection = rusqlite::Connection::open(path).unwrap();
        for sql in statements {
            connection.execute_batch(sql).unwrap();
        }
    }

    #[test]
    fn iso_formatter_matches_the_shape_swift_uses_for_dim_comparisons() {
        // dim 的 createdAt 是带毫秒的 ISO8601，SQL 里靠字典序比较——形状必须一致，
        // 否则窗口会静默错位（少一天/多一天都不会报错）
        assert_eq!(iso_utc_from_ms(0), "1970-01-01T00:00:00.000Z");
        assert_eq!(iso_utc_from_ms(1_000), "1970-01-01T00:00:01.000Z");
        assert_eq!(iso_utc_from_ms(-1), "1969-12-31T23:59:59.999Z");
        // 与自家的 `parse_iso_ms` 往返：注意它**不解析小数秒**（既有行为），
        // 所以往返后毫秒位是 000；本函数则一律输出三位小数，与 Swift 带毫秒的
        // isoFormatter 同形——dim 的 createdAt 靠字典序比较，形状必须一致。
        let sample = "2026-09-27T02:43:12Z";
        let ms = parse_iso_ms(sample).expect("应能解析");
        assert_eq!(iso_utc_from_ms(ms), "2026-09-27T02:43:12.000Z");
        assert_eq!(
            parse_iso_ms(&iso_utc_from_ms(ms)),
            Some(ms),
            "秒级必须往返一致"
        );
        // 闰年与月末边界（civil_from_days 是自写算法，这里钉住两处易错点）
        assert_eq!(
            iso_utc_from_ms(parse_iso_ms("2024-02-29T12:00:00Z").unwrap()),
            "2024-02-29T12:00:00.000Z"
        );
        assert_eq!(
            iso_utc_from_ms(parse_iso_ms("2026-12-31T23:59:59Z").unwrap()),
            "2026-12-31T23:59:59.000Z"
        );
    }

    #[test]
    fn open_code_source_applies_swift_net_rule_and_role_filter() {
        let path = temp_db("oc.db");
        seed(
            &path,
            &[
                "CREATE TABLE message (session_id TEXT, data TEXT, time_created INTEGER)",
                // assistant：10 + 20 + 5 = 35；cache.read 999 **不计**
                r#"INSERT INTO message VALUES ('s1', '{"role":"assistant","modelID":"oc1","tokens":{"input":10,"output":20,"reasoning":5,"cache":{"read":999}},"cost":0.5}', 1000)"#,
                // user 行整条不计（五万 token 也不能进账）
                r#"INSERT INTO message VALUES ('s1', '{"role":"user","modelID":"oc1","tokens":{"input":50000},"cost":9.9}', 1000)"#,
                // 24h 窗口外的 assistant 行：只进累计
                r#"INSERT INTO message VALUES ('s2', '{"role":"assistant","modelID":"oc2","tokens":{"input":200,"output":0,"reasoning":0},"cost":2.0}', 0)"#,
            ],
        );
        let part = query_open_code(&path, 500).expect("正常库应读到");
        assert_eq!(part.tokens_total, 235, "累计 = 35 + 200;user 行不计");
        assert_eq!(part.tokens24, 35, "24h 只算窗口内的 assistant 行");
        assert!(
            (part.cost_total - 2.5).abs() < 1e-9,
            "cost={}",
            part.cost_total
        );
        assert!((part.cost24 - 0.5).abs() < 1e-9);
        assert!(!part.cost_estimated, "SQLite 的成本是记录值，不是估价");
        assert_eq!(part.models.len(), 2);
        assert_eq!(part.models[0].model, "oc2", "按 token 降序");
        assert_eq!(part.models[0].tokens, 200);
        let oc1 = part
            .models
            .iter()
            .find(|m| m.model == "oc1")
            .expect("应有 oc1");
        assert_eq!(oc1.tokens, 35);
        assert!(!oc1.cost_estimated);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn the_current_open_code_schema_reads_the_same_numbers_as_the_legacy_one() {
        // 同一份数据、两种表名，读出来的数必须**逐项相同**。
        // 写死 `FROM message` 时当前版本会安静地返回零——那在界面上与
        // 「这个 Agent 真的没用过」长得一模一样，所以这条要钉住。
        let rows = [
            r#"INSERT INTO {T} VALUES ('s1', '{"role":"assistant","modelID":"oc1","tokens":{"input":10,"output":20,"reasoning":5},"cost":0.5}', 1000)"#,
            r#"INSERT INTO {T} VALUES ('s2', '{"role":"user","modelID":"oc1","tokens":{"input":50000},"cost":9.9}', 1000)"#,
        ];

        let legacy = temp_db("legacy-oc.db");
        seed(
            &legacy,
            &[
                "CREATE TABLE message (session_id TEXT, data TEXT, time_created INTEGER)",
                &rows[0].replace("{T}", "message"),
                &rows[1].replace("{T}", "message"),
            ],
        );
        let current = temp_db("current-oc.db");
        seed(
            &current,
            &[
                "CREATE TABLE session_message (session_id TEXT, data TEXT, time_created INTEGER)",
                &rows[0].replace("{T}", "session_message"),
                &rows[1].replace("{T}", "session_message"),
            ],
        );

        let legacy_part = query_open_code(&legacy, 500).expect("老 schema 应读到");
        let current_part = query_open_code(&current, 500).expect("当前 schema 也应读到");
        assert_eq!(current_part.tokens_total, legacy_part.tokens_total);
        assert_eq!(current_part.tokens24, legacy_part.tokens24);
        assert_eq!(current_part.cost_total, legacy_part.cost_total);
        assert_eq!(current_part.models.len(), legacy_part.models.len());
        assert_eq!(
            (current_part.tokens_total, current_part.tokens24),
            (35, 35),
            "assistant 35 计入、user 行不计"
        );
        let _ = std::fs::remove_file(&legacy);
        let _ = std::fs::remove_file(&current);
    }

    #[test]
    fn a_database_without_the_message_table_is_reported_as_unreadable() {
        // 认不出来要明说「读不到」，而不是给一个全是零的统计——那会被当成「真的零用量」。
        let path = temp_db("not-oc.db");
        seed(&path, &["CREATE TABLE kv (k TEXT)"]);
        assert!(query_open_code(&path, 500).is_none());
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn dim_source_subtracts_cache_reads_and_floors_at_zero() {
        let path = temp_db("dim.sqlite");
        seed(&path, &[
            "CREATE TABLE usage_ledger (createdAt TEXT, modelId TEXT, usage TEXT, cost REAL, sessionId TEXT)",
            // (100 - 40) + 50 = 110
            r#"INSERT INTO usage_ledger VALUES ('2026-09-27T00:00:00.000Z', 'm1', '{"promptTokens":100,"cacheReadTokens":40,"completionTokens":50}', 0.10, 's')"#,
            // 缓存命中比 prompt 还多：max(1200-1000,0) = 0，**不许变成负数**
            r#"INSERT INTO usage_ledger VALUES ('2026-09-27T00:00:00.000Z', 'm1', '{"promptTokens":1000,"cacheReadTokens":1200,"completionTokens":0}', 0.05, 's')"#,
            // 窗口外：只进累计
            r#"INSERT INTO usage_ledger VALUES ('2020-01-01T00:00:00.000Z', 'm2', '{"promptTokens":500,"completionTokens":0}', 1.00, 's')"#,
        ]);
        let cutoff = parse_iso_ms("2026-01-01T00:00:00.000Z").unwrap();
        let part = query_dim_tasks(&path, cutoff).expect("正常库应读到");
        assert_eq!(part.tokens_total, 610, "110 + 0 + 500");
        assert_eq!(part.tokens24, 110, "窗口内两行：110 + 0");
        assert!(!part.cost_estimated);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn real_typed_token_columns_do_not_erase_the_whole_statistic() {
        // 一列里只要有一行是 REAL，SUM 就整体变浮点。若直接按 i64 取值会当场失败并让
        // 整份统计消失——正是 Swift 侧「经 Double 中转」防的那件事。
        let path = temp_db("real.db");
        seed(
            &path,
            &[
                "CREATE TABLE message (session_id TEXT, data TEXT, time_created INTEGER)",
                r#"INSERT INTO message VALUES ('s', '{"role":"assistant","modelID":"oc1","tokens":{"input":10,"output":0.0,"reasoning":0},"cost":0.5}', 1000)"#,
                r#"INSERT INTO message VALUES ('s', '{"role":"assistant","modelID":"oc1","tokens":{"input":20,"output":0.0,"reasoning":0},"cost":0.5}', 1000)"#,
            ],
        );
        let part = query_open_code(&path, 0).expect("REAL 列也要读得到，而不是整份消失");
        assert_eq!(part.tokens_total, 30);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn missing_and_drifted_databases_read_as_nothing_without_panicking() {
        let missing = temp_db("gone.db");
        assert!(query_open_code(&missing, 0).is_none());
        assert!(query_dim_tasks(&missing, 0).is_none());

        // 表形漂移（第三方升级换表）：同样算「读不到」，不许当成空库、也不许 panic
        let drift = temp_db("drift.db");
        seed(&drift, &["CREATE TABLE unrelated (a TEXT)"]);
        assert!(query_open_code(&drift, 0).is_none());
        assert!(query_dim_tasks(&drift, 0).is_none());
        let _ = std::fs::remove_file(&drift);
    }

    #[test]
    fn monitor_merges_the_sqlite_source_and_keeps_recorded_cost_unmarked() {
        // 端到端：档案声明了 OpenCode 库 → monitor() 的 TokenReport 必须带上它，
        // 且成本保持「记录值」（不置 cost_estimated），模型拆分也要出来。
        let path = temp_db("e2e.db");
        // time_created 用「现在」：24h 口径才有意义（用绝对小数字会落在 1970 年）
        seed(
            &path,
            &[&format!(
                "CREATE TABLE message (session_id TEXT, data TEXT, time_created INTEGER); \
             INSERT INTO message VALUES ('s', '{{\"role\":\"assistant\",\"modelID\":\"oc1\",\
             \"tokens\":{{\"input\":100,\"output\":200,\"reasoning\":300}},\"cost\":1.25}}', {});",
                now_ms()
            )],
        );
        let profile = crate::models::AgentProfile {
            bundle_ids: vec![],
            id: "fixture".into(),
            name: "Fixture".into(),
            glyph: String::new(),
            emoji: String::new(),
            process_names: vec![],
            cmdline_hints: vec![],
            path_excludes: vec![],
            path_contains: vec![],
            cpu_floor: None,
            session_dirs: vec![],
            token_roots: vec![],
            token_alert_floor: None,
            session_dialect: crate::models::SessionDialect::GenericTail,
            session_database: Some(crate::models::SessionDatabase {
                path: path.clone(),
                schema: SessionSchema::OpenCode,
                status_sql: None,
            }),
            category: "assistant".into(),
        };
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(report.usage.tokens_total, 600);
        assert_eq!(report.usage.tokens24h, 600, "刚写入的行应在 24h 窗口内");
        assert!((report.usage.cost_total - 1.25).abs() < 1e-9);
        assert!(!report.usage.cost_estimated, "记录成本不许被标成估价");
        assert_eq!(report.models24h.len(), 1);
        assert_eq!(report.models24h[0].model, "oc1");
        assert!(!report.models24h[0].cost_estimated);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn jsonl_cost_stays_marked_as_an_estimate() {
        // 同一份 TokenReport 里两种成本来源必须分得开：JSONL 是估的、SQLite 是记录的。
        // 上一版靠「非零即估价」这条等价关系，SQLite 一进来它就不成立了。
        let dir = std::env::temp_dir().join(format!(
            "agentisland-tokens-jsonl-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(
            dir.join("session.jsonl"),
            format!("{}\n", claude_line("claude-3-7-sonnet")),
        )
        .unwrap();
        let profile = crate::models::AgentProfile {
            bundle_ids: vec![],
            id: "jsonl-fixture".into(),
            name: "J".into(),
            glyph: String::new(),
            emoji: String::new(),
            process_names: vec![],
            cmdline_hints: vec![],
            path_excludes: vec![],
            path_contains: vec![],
            cpu_floor: None,
            session_dirs: vec![],
            token_roots: vec![dir.to_string_lossy().to_string()],
            token_alert_floor: None,
            session_dialect: crate::models::SessionDialect::GenericTail,
            session_database: None,
            category: "assistant".into(),
        };
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(report.usage.tokens_total, 4000);
        assert!(
            report.usage.cost_estimated,
            "JSONL 的成本是估出来的，必须带标记"
        );
        assert_eq!(report.models24h.len(), 1);
        assert!(report.models24h[0].cost_estimated, "按模型那一层也要带标记");
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn status_index_schema_contributes_no_tokens() {
        // 状态索引只回答「最新一条状态」：它不是缺数据，是没这个概念——
        // 因此即便库存在、能打开，也不该贡献任何 token
        let path = temp_db("status.db");
        seed(
            &path,
            &["CREATE TABLE tasks (id TEXT, task_status TEXT, updated_at TEXT)"],
        );
        let profile = crate::models::AgentProfile {
            bundle_ids: vec![],
            id: "zcode-fixture".into(),
            name: "Z".into(),
            glyph: String::new(),
            emoji: String::new(),
            process_names: vec![],
            cmdline_hints: vec![],
            path_excludes: vec![],
            path_contains: vec![],
            cpu_floor: None,
            session_dirs: vec![],
            token_roots: vec![],
            token_alert_floor: None,
            session_dialect: crate::models::SessionDialect::GenericTail,
            session_database: Some(crate::models::SessionDatabase {
                path: path.clone(),
                schema: SessionSchema::StatusIndex,
                status_sql: None,
            }),
            category: "assistant".into(),
        };
        let mut monitor = TokenUsageMonitor::new();
        let report = monitor.monitor(&profile);
        assert_eq!(report.usage.tokens_total, 0);
        assert_eq!(report.usage.cost_total, 0.0);
        assert!(report.models24h.is_empty());
        let _ = std::fs::remove_file(&path);
    }
}

#[cfg(test)]
mod range_tests {
    use super::*;
    use crate::models::AgentProfile;

    /// 带时间戳的 Claude 方言一行（4000 净 tokens ⇒ $0.024）
    fn line_at(iso: &str) -> String {
        format!(
            r#"{{"timestamp":"{iso}","id":"msg-{iso}","message":{{"model":"claude-3-7-sonnet","usage":{{"input_tokens":3000,"output_tokens":1000}}}}}}"#
        )
    }

    /// 复用 `tests::temp_dir`（**一处实现**：沙箱命名要带序号这件事只能有一个地方知道）
    fn temp_dir(tag: &str) -> std::path::PathBuf {
        super::tests::temp_dir(tag)
    }

    /// 把本地时间的分量写成 ISO 串。**它按 UTC 解析，所以与实际时刻最多差一个时区**
    /// （≤14h）——本用例的间距是 1 小时与 14 天，这点偏差不影响任何一条断言。
    /// 之所以不写固定字面量：`parse_file` 用**真实时钟**算 70 天明细保留窗口，
    /// 夹具时间戳离真实 now 太远（我第一版放在 8 个月前）会被折进累计、不再逐条保留，
    /// 于是区间查询全返回 0——那不是被测代码的问题，是夹具没贴近现实。
    fn iso_like(ms: i64) -> String {
        let (y, mo, d, h, mi, s) = local_time_parts(ms).expect("本地时间应可用");
        format!("{y:04}-{mo:02}-{d:02}T{h:02}:{mi:02}:{s:02}Z")
    }

    /// 区间合计必须**按传入的 cutoff 分档**：同一份明细里，24h / 7d / 30d 要给出不同的数。
    #[test]
    fn the_range_cutoff_actually_separates_recent_from_old_detail() {
        let dir = temp_dir("cutoff");
        let real_now = now_ms();
        // 相隔 14 天的两条明细，都落在 70 天保留窗口内
        let recent_iso = iso_like(real_now - 3_600_000);
        let old_iso = iso_like(real_now - 14 * 86_400_000);
        std::fs::write(
            dir.join("session.jsonl"),
            format!("{}\n{}\n", line_at(&recent_iso), line_at(&old_iso)),
        )
        .unwrap();

        // 「现在」由用例给（`range_totals` 收 `now` 参数就是为了这个）
        let now = real_now;

        let profile = AgentProfile {
            bundle_ids: vec![],
            id: "fixture".into(),
            name: "Fixture".into(),
            glyph: String::new(),
            emoji: String::new(),
            process_names: vec![],
            cmdline_hints: vec![],
            path_excludes: vec![],
            path_contains: vec![],
            cpu_floor: None,
            session_dirs: vec![],
            token_roots: vec![dir.to_string_lossy().to_string()],
            token_alert_floor: None,
            session_dialect: crate::models::SessionDialect::GenericTail,
            session_database: None,
            category: "assistant".into(),
        };

        let mut monitor = TokenUsageMonitor::new();
        let (day_tokens, day_cost) = monitor.range_totals(&profile, 24 * 3_600_000, now);
        assert_eq!(day_tokens, 4_000, "24h 档只该含 1 小时前那条");
        assert!(day_cost > 0.0, "成本也要随区间缩放：{day_cost}");

        let (week_tokens, _) = monitor.range_totals(&profile, 7 * 86_400_000, now);
        assert_eq!(
            week_tokens, 4_000,
            "7 天档仍只含最近那条（另一条是 14 天前）"
        );

        let (month_tokens, month_cost) = monitor.range_totals(&profile, 30 * 86_400_000, now);
        assert_eq!(month_tokens, 8_000, "30 天档两条都在");
        assert!(
            (month_cost - day_cost * 2.0).abs() < 1e-9,
            "两条同价 ⇒ 30 天应是 24h 的两倍：{month_cost} vs {day_cost}"
        );

        // 换档不重读文件：同一台 monitor 再查一次 24h，结果必须一致
        let (again, _) = monitor.range_totals(&profile, 24 * 3_600_000, now);
        assert_eq!(again, day_tokens, "重复查询（命中缓存）结果必须一致");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn a_profile_without_readable_roots_reports_zero_instead_of_panicking() {
        let profile = AgentProfile {
            bundle_ids: vec![],
            id: "empty".into(),
            name: "Empty".into(),
            glyph: String::new(),
            emoji: String::new(),
            process_names: vec![],
            cmdline_hints: vec![],
            path_excludes: vec![],
            path_contains: vec![],
            cpu_floor: None,
            session_dirs: vec![],
            token_roots: vec!["/nonexistent/agentisland-range".into()],
            token_alert_floor: None,
            session_dialect: crate::models::SessionDialect::GenericTail,
            session_database: None,
            category: "assistant".into(),
        };
        let mut monitor = TokenUsageMonitor::new();
        assert_eq!(
            monitor.range_totals(&profile, 24 * 3_600_000, now_ms()),
            (0, 0.0)
        );
    }
}

/// ISO 时间戳解析。这一条喂的是**新鲜度判定**——`probe_zcode` 用它算
/// 「这次请求是不是 3 分钟内完成的」，而 `for_each_complete_line` 之外
/// 各处也在用它分桶。算错的后果不是数字难看，是**一份几小时前的会话
/// 被判成正在活动**（或反过来）。
#[cfg(test)]
mod iso_parsing_tests {
    use super::*;

    #[test]
    fn a_known_timestamp_lands_on_the_expected_millisecond() {
        // 2026-09-24T12:34:56.789Z ⇒ 1790214896789
        let ms = parse_iso_ms("2026-09-24T12:34:56.789Z").expect("应当解析得出来");
        // 不写死期望值（那需要另一次可信换算），而是**自洽**地钉：
        // 时分秒各自换算后与整体求和必须一致
        let expect =
            days_from_civil(2026, 9, 24) * 86_400_000 + 12 * 3_600_000 + 34 * 60_000 + 56 * 1_000;
        assert_eq!(ms, expect);
        // 毫秒位被丢掉了：这条解析只到秒，而调用方需要的是「新鲜度」不是「精确时刻」
        assert_eq!(ms % 1_000, 0);
    }

    /// 形状要能吃下：带 Z、不带 Z、带 +00:00、无毫秒、只有时:分。
    ///
    /// 吃不下会怎样：返回 `None`，而 zcode 那条路径把 `None` 折成 `0`
    /// ——一个 1970 年的时间戳让「新鲜度」永远为假，Agent 看起来永远不活跃。
    #[test]
    fn the_shapes_real_agents_write_are_all_accepted() {
        let base = parse_iso_ms("2026-09-24T12:34:56Z").expect("不带 Z 也要认");
        assert_eq!(parse_iso_ms("2026-09-24T12:34:56.789Z"), Some(base));
        assert_eq!(parse_iso_ms("2026-09-24T12:34:56+00:00"), Some(base));
        assert_eq!(parse_iso_ms("2026-09-24T12:34Z"), Some(base - 56_000));
    }

    /// 认不出来就**如实返回 None**，不猜一个值。
    /// 猜出来的 epoch 会把一条记录放进完全错误的桶里，而「没有读数」
    /// 至少是可解释的。
    #[test]
    fn unrecognisable_shapes_return_none_rather_than_a_guess() {
        for bad in [
            "",
            "not a date",
            "2026-09-24",
            "2026-09-24 12:34:56",
            "T12:34:56",
        ] {
            assert_eq!(parse_iso_ms(bad), None, "{bad:?} 不该被猜成某个时刻");
        }
    }

    /// 闰年与月末这两个最常被手写换算搞错，各钉一次。
    #[test]
    fn the_civil_date_conversion_handles_leap_years_and_month_ends() {
        // 2024-02-29 存在，2023-02-29 不存在 ⇒ 后者应当被折进 3 月而不是 2 月
        assert_eq!(
            days_from_civil(2024, 2, 29) - days_from_civil(2024, 2, 28),
            1
        );
        assert_eq!(
            days_from_civil(2024, 3, 1) - days_from_civil(2024, 2, 28),
            2
        );
        // 月末连续：2 月末 → 3 月初只差一天
        assert_eq!(
            days_from_civil(2024, 3, 1) - days_from_civil(2024, 2, 29),
            1
        );
        // 跨年连续
        assert_eq!(
            days_from_civil(2025, 1, 1) - days_from_civil(2024, 12, 31),
            1
        );
        // 世纪闰年：1900 不是闰年，2000 是
        assert_eq!(
            days_from_civil(2000, 3, 1) - days_from_civil(2000, 2, 29),
            1
        );
    }
}

#[cfg(test)]
#[path = "tokens_context_tests.rs"]
mod context_tests;

#[cfg(test)]
#[path = "tokens_projection_tests.rs"]
mod tokens_projection_tests;

#[cfg(test)]
mod go_usage_fixture {
    use super::*;

    #[test]
    fn go_usage_line_fixture() {
        let samples = vec![
            r#"{"timestamp":"2026-06-15T02:00:00.000Z","message":{"id":"msg_1","model":"claude-sonnet-4-20250514","usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":300,"cache_creation_input_tokens":50}}}"#,
            r#"{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_1","usage":{"input_tokens":1200,"cached_input_tokens":500,"output_tokens":100}}}"#,
            r#"{"timestamp":"2026-06-15T02:02:00.000Z","requestId":"req_1","model":{"modelId":"zcode-pro"},"response":{"usage":{"inputTokens":900,"outputTokens":80,"cacheReadTokens":200}}}"#,
        ];
        let rows: Vec<serde_json::Value> = samples
            .into_iter()
            .filter_map(|line| {
                parse_usage_line(line).map(|parsed| {
                    serde_json::json!({
                        "line": line,
                        "tokens": parsed.tokens,
                        "cost": parsed.cost,
                        "model": parsed.model,
                        "id": parsed.id,
                        "crossFile": parsed.cross_file,
                        "revisable": parsed.revisable,
                        "tsMs": parsed.ts_ms,
                    })
                })
            })
            .collect();
        if let Some(path) = std::env::var_os("AGENTISLAND_USAGE_FIXTURE") {
            std::fs::write(path, serde_json::to_string_pretty(&rows).unwrap() + "\n").unwrap();
        }
    }
}
