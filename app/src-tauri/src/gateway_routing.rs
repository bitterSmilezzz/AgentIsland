//! 路由组与候选策略的**确定性判据**（GW-04 首片）。
//!
//! 需求原文：smart/order/rotate/usage/pace/weight、嵌套组、循环/深度边界、
//! 暂停排除、配额与未知值。转发层（GW-03）还没建——与 `gateway_retry` 同一条
//! 理由：**策略语义先于实现定死**，等接入时再定，每个协议适配器都会各定一套。
//!
//! 本模块只做两件事，都是纯函数：
//!
//! 1. **六策略的确定性选择**（`select`）：同样的组状态永远得到同样的候选。
//!    「确定性」是需求原文的第一个词——smart 随机漂移、order 受哈希顺序影响，
//!    都会让同一个请求走不同的门，账目与审计都没法对账。
//! 2. **循环与深度的拒绝**（`validate_group`）：嵌套组按引用名解析，出现环
//!    （直接或间接回到自己）或超过深度上限时**拒绝整份配置**，而不是运行时
//!    栈溢出。拒绝发生在配置加载时——带环的配置一次都不该被跑。
//!
//! 配额与未知值：`usage`/`pace` 依赖配额读数；**读不到就是读不到**（`None`），
//! 不折算成 0（0 会把「不知道」变成「随便用」，与 GW-08 的未知不折叠口径一致）。
//! 暂停（pause）排除在候选之外，但组本身仍合法——暂停是运行态不是配置错。

/// 六种候选策略（需求原文的顺序）。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Strategy {
    /// 按健康度评分选最优；评分相同取**名字序**（不是随机）——确定性优先。
    Smart,
    /// 固定声明顺序，永远第一个可用的。
    Order,
    /// 轮转：上次用过的下一个（按声明序循环）。
    Rotate,
    /// 用量最低者优先；用量未知的不参与该轮比较（见模块注释）。
    Usage,
    /// 节奏（pace）：按每候选已发的请求数配平；计数相同取声明序。
    Pace,
    /// 加权随机——**种子来自轮次号**：同一轮次内确定，跨轮次分布按权重。
    Weight,
}

/// 一个候选（叶子或子组）在组里的声明形态。
#[derive(Debug, Clone, PartialEq)]
pub struct Candidate {
    pub name: String,
    /// Weight 策略的权重；其他策略忽略。`None` = 未声明 = 1。
    pub weight: Option<u32>,
    /// 运行态：被暂停的候选不参与选择（不改变配置合法性）。
    pub paused: bool,
    /// smart 策略的健康度评分（0..=100 分制，对齐 `health.rs`）。
    /// `None` = 尚未观测/未评估（不折算 0 也不折算 100）。
    pub health_score: Option<u8>,
    /// usage 策略的用量读数；`None` = 读不到（不折算 0）。
    pub usage: Option<u64>,
    /// pace 策略的已发请求数；未统计按 0。
    pub issued: u64,
}

/// 选择结果。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Selection {
    /// 选中一个候选。
    Chosen(usize),
    /// 全部被暂停或组为空：如实说「没有候选」，不是错误。
    Exhausted,
}

impl Strategy {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Smart => "smart",
            Self::Order => "order",
            Self::Rotate => "rotate",
            Self::Usage => "usage",
            Self::Pace => "pace",
            Self::Weight => "weight",
        }
    }

    /// 确定性选择。`rotation_index` 是 Rotate/Weight 的轮次状态（调用方持有）。
    pub fn select(self, candidates: &[Candidate], rotation_index: u64) -> Selection {
        let active: Vec<usize> = candidates
            .iter()
            .enumerate()
            .filter(|(_, c)| !c.paused)
            .map(|(i, _)| i)
            .collect();
        if active.is_empty() {
            return Selection::Exhausted;
        }
        let index = match self {
            Self::Order => active[0],
            Self::Smart => {
                // smart 的多维健康度判定（GW-04 真实健康度评分判据）：
                // 1. 已知健康度（0..=100）最高者优先（未知排在已知之后）；
                // 2. 健康度相同，用量（已知且最低）优先；
                // 3. 仍并列取声明序（确定性优先，需求第一个词）。
                let mut best = active[0];
                for &i in &active {
                    let score = candidates[i].health_score;
                    let best_score = candidates[best].health_score;
                    let better = match (score, best_score) {
                        (Some(s), Some(bs)) if s != bs => s > bs,
                        (Some(_), None) => true,  // 已知健康度优于未知
                        (None, Some(_)) => false, // 未知排在已知之后
                        _ => {
                            // 健康度相同或都未知 ⇒ 比用量（已知且最低优先）
                            match (candidates[i].usage, candidates[best].usage) {
                                (Some(u), Some(bu)) if u != bu => u < bu,
                                (Some(_), None) => true,
                                (None, Some(_)) => false,
                                _ => i < best, // 仍并列取声明序
                            }
                        }
                    };
                    if better {
                        best = i;
                    }
                }
                best
            }
            Self::Rotate => active[(rotation_index as usize) % active.len()],
            Self::Usage => active
                .iter()
                .copied()
                .filter(|&i| candidates[i].usage.is_some())
                .min_by_key(|&i| (candidates[i].usage.unwrap(), i))
                .unwrap_or(active[0]),
            Self::Pace => {
                let mut best = active[0];
                for &i in &active {
                    if (candidates[i].issued, i) < (candidates[best].issued, best) {
                        best = i;
                    }
                }
                best
            }
            Self::Weight => {
                // 种子化的加权选择：同轮次确定。跨轮次用轮次号推进种子，
                // 分布按权重（大权重候选占据更大的区间）。
                let total: u64 = active
                    .iter()
                    .map(|&i| candidates[i].weight.unwrap_or(1) as u64)
                    .sum();
                let mut ticket = (rotation_index
                    .wrapping_mul(6364136223846793005)
                    .wrapping_add(1442695040888963407))
                    % total.max(1);
                let mut chosen = active[0];
                for &i in &active {
                    let span = candidates[i].weight.unwrap_or(1) as u64;
                    if ticket < span {
                        chosen = i;
                        break;
                    }
                    ticket -= span;
                }
                chosen
            }
        };
        Selection::Chosen(index)
    }
}

/// 嵌套组的深度上限与环检测。
///
/// `edges`：组名 → 直接成员里的子组名列表。返回 `Err(原因)` 时**整份配置拒绝**。
pub fn validate_group(
    root: &str,
    edges: &dyn Fn(&str) -> Vec<String>,
    max_depth: usize,
) -> Result<(), &'static str> {
    if max_depth == 0 {
        return Err("depth_limit_zero");
    }
    // DFS 带路径栈：回到路径上的任何节点 = 环；超过深度上限 = 拒绝。
    fn visit(
        node: &str,
        depth: usize,
        max_depth: usize,
        edges: &dyn Fn(&str) -> Vec<String>,
        path: &mut Vec<String>,
    ) -> Result<(), &'static str> {
        if depth > max_depth {
            return Err("depth_exceeded");
        }
        if path.iter().any(|n| n == node) {
            return Err("cycle");
        }
        path.push(node.to_string());
        for child in edges(node) {
            visit(&child, depth + 1, max_depth, edges, path)?;
        }
        path.pop();
        Ok(())
    }
    let mut path = Vec::new();
    visit(root, 1, max_depth, edges, &mut path)
}

pub const MAX_GROUP_DEPTH: usize = 8;

/// 成员类型：叶子模型候选或嵌套子组。
#[derive(Debug, Clone, PartialEq)]
pub enum Member {
    Leaf(Candidate),
    Group(String),
}

/// 嵌套组的展开与**叶子去重**（GW-04 场景：嵌套去重）。
///
/// 当同一个叶子候选出现在多个子组里（例如「高速组」与「兜底组」都包含同一个模型），
/// 展开为平铺候选列表时**必须去重**——否则该模型在轮转/加权里会占据双倍份额，
/// 破坏配置声明的权重意图。
///
/// 去重规则：
/// - 按遍历顺序保留**首次出现**的那一份（声明顺序优先）；
/// - 如果多次出现的候选设置了不同属性（如一个暂停一个未暂停），以**首次出现**为准；
/// - 先做 `validate_group` 环检测，通过后才展开——带环的组不予展开。
pub fn flatten_group(
    root: &str,
    group_resolver: &dyn Fn(&str) -> Vec<Member>,
    edges: &dyn Fn(&str) -> Vec<String>,
    max_depth: usize,
) -> Result<Vec<Candidate>, &'static str> {
    validate_group(root, edges, max_depth)?;
    let mut flat = Vec::new();
    let mut seen_names = Vec::new();

    fn collect(
        group_name: &str,
        resolver: &dyn Fn(&str) -> Vec<Member>,
        flat: &mut Vec<Candidate>,
        seen: &mut Vec<String>,
    ) {
        for member in resolver(group_name) {
            match member {
                Member::Leaf(c) => {
                    if !seen.contains(&c.name) {
                        seen.push(c.name.clone());
                        flat.push(c);
                    }
                }
                Member::Group(sub) => {
                    collect(&sub, resolver, flat, seen);
                }
            }
        }
    }

    collect(root, group_resolver, &mut flat, &mut seen_names);
    Ok(flat)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn candidate(name: &str) -> Candidate {
        Candidate {
            name: name.into(),
            weight: None,
            paused: false,
            health_score: None,
            usage: None,
            issued: 0,
        }
    }

    fn chosen(strategy: Strategy, candidates: &[Candidate], rotation: u64) -> Option<usize> {
        match strategy.select(candidates, rotation) {
            Selection::Chosen(i) => Some(i),
            Selection::Exhausted => None,
        }
    }

    #[test]
    fn all_six_strategies_are_deterministic() {
        let candidates = vec![candidate("a"), candidate("b"), candidate("c")];
        for strategy in [
            Strategy::Smart,
            Strategy::Order,
            Strategy::Rotate,
            Strategy::Usage,
            Strategy::Pace,
            Strategy::Weight,
        ] {
            let first = chosen(strategy, &candidates, 3);
            for _ in 0..5 {
                assert_eq!(
                    chosen(strategy, &candidates, 3),
                    first,
                    "{strategy:?} 同状态必须同结果——确定性是需求第一个词"
                );
            }
        }
    }

    #[test]
    fn unknown_usage_never_masquerades_as_zero() {
        // a 用量未知、b 已知 9_000_000：usage/smart 不得把 a 的未知当 0 选中 a
        let mut a = candidate("a");
        a.usage = None;
        let mut b = candidate("b");
        b.usage = Some(9_000_000);
        for strategy in [Strategy::Usage, Strategy::Smart] {
            assert_eq!(
                chosen(strategy, &[a.clone(), b.clone()], 0),
                Some(1),
                "{strategy:?} 用量未知的候选不得靠「当作 0」胜出"
            );
        }
        // 全部未知：回退声明序（如实「没有可比的」），不猜
        let unknowns = vec![candidate("x"), candidate("y")];
        assert_eq!(chosen(Strategy::Usage, &unknowns, 0), Some(0));
    }

    #[test]
    fn paused_candidates_are_excluded_but_not_an_error() {
        let mut a = candidate("a");
        a.paused = true;
        let b = candidate("b");
        assert_eq!(chosen(Strategy::Order, &[a.clone(), b.clone()], 0), Some(1));
        // 全部暂停：如实「没有候选」，不是配置错误
        let mut c = candidate("c");
        c.paused = true;
        assert_eq!(
            Strategy::Order.select(&[a, c], 0),
            Selection::Exhausted,
            "全部暂停=耗尽，不是 panic 也不是伪装选中"
        );
    }

    #[test]
    fn rotate_cycles_and_weight_respects_relative_weight() {
        let candidates = vec![candidate("a"), candidate("b"), candidate("c")];
        // Rotate 按声明序循环
        assert_eq!(chosen(Strategy::Rotate, &candidates, 0), Some(0));
        assert_eq!(chosen(Strategy::Rotate, &candidates, 1), Some(1));
        assert_eq!(
            chosen(Strategy::Rotate, &candidates, 3),
            Some(0),
            "循环回卷"
        );
        // Weight：a 权重 9、b 权重 1——长跑下 a 的份额应显著占优（确定性种子下）
        let mut heavy = candidate("heavy");
        heavy.weight = Some(9);
        let mut light = candidate("light");
        light.weight = Some(1);
        let weighted = vec![heavy, light];
        let mut heavy_wins = 0;
        for round in 0..200u64 {
            if chosen(Strategy::Weight, &weighted, round) == Some(0) {
                heavy_wins += 1;
            }
        }
        assert!(
            heavy_wins > 120,
            "权重 9:1 应让 heavy 显著占优，200 轮实际赢 {heavy_wins}"
        );
    }

    #[test]
    fn nested_groups_reject_cycles_and_excessive_depth() {
        // 直环：a → b → a
        let edges = |name: &str| match name {
            "a" => vec!["b".to_string()],
            "b" => vec!["a".to_string()],
            _ => vec![],
        };
        assert_eq!(validate_group("a", &edges, MAX_GROUP_DEPTH), Err("cycle"));
        // 自环同样拒绝
        let self_loop = |name: &str| match name {
            "a" => vec!["a".to_string()],
            _ => vec![],
        };
        assert_eq!(
            validate_group("a", &self_loop, MAX_GROUP_DEPTH),
            Err("cycle")
        );
        // 深度超限：链长 9 > 上限 8
        let chain = |name: &str| {
            let n: usize = name.parse().unwrap_or(0);
            if n < 9 {
                vec![(n + 1).to_string()]
            } else {
                vec![]
            }
        };
        assert_eq!(
            validate_group("0", &chain, MAX_GROUP_DEPTH),
            Err("depth_exceeded"),
            "超过深度上限的嵌套必须在加载时拒绝，不是运行时爆栈"
        );
        // 合法的浅嵌套照常通过
        let ok = |name: &str| match name {
            "root" => vec!["mid".to_string()],
            "mid" => vec!["leaf".to_string()],
            _ => vec![],
        };
        assert_eq!(validate_group("root", &ok, MAX_GROUP_DEPTH), Ok(()));
        // 上限为 0 直接拒绝（配置错误）
        assert_eq!(validate_group("a", &ok, 0), Err("depth_limit_zero"));
    }

    #[test]
    fn nested_group_flattening_deduplicates_leaves_in_first_seen_order() {
        // 结构：
        // root 包含：sub-fast, sub-fallback, 叶子 standalone
        // sub-fast 包含：model-a, model-b
        // sub-fallback 包含：model-b（重复！）, model-c
        let resolver = |name: &str| match name {
            "root" => vec![
                Member::Group("sub-fast".into()),
                Member::Group("sub-fallback".into()),
                Member::Leaf(candidate("standalone")),
            ],
            "sub-fast" => vec![
                Member::Leaf(candidate("model-a")),
                Member::Leaf(candidate("model-b")),
            ],
            "sub-fallback" => vec![
                Member::Leaf(candidate("model-b")), // 重复出现
                Member::Leaf(candidate("model-c")),
            ],
            _ => vec![],
        };
        let edges = |name: &str| match name {
            "root" => vec!["sub-fast".into(), "sub-fallback".into()],
            _ => vec![],
        };
        let flat = flatten_group("root", &resolver, &edges, MAX_GROUP_DEPTH).unwrap();
        let names: Vec<&str> = flat.iter().map(|c| c.name.as_str()).collect();
        // 重复的 model-b 只保留首次出现（在 sub-fast 里）
        assert_eq!(
            names,
            vec!["model-a", "model-b", "model-c", "standalone"],
            "去重后应只有 4 个独立候选，且按首次出现排序"
        );
    }

    #[test]
    fn cyclic_group_refuses_to_flatten() {
        let cyclic_edges = |name: &str| match name {
            "a" => vec!["b".into()],
            "b" => vec!["a".into()],
            _ => vec![],
        };
        let resolver = |_name: &str| vec![];
        assert_eq!(
            flatten_group("a", &resolver, &cyclic_edges, MAX_GROUP_DEPTH),
            Err("cycle"),
            "带环组必须在展开前被拒"
        );
    }

    #[test]
    fn smart_strategy_prioritizes_health_then_usage_then_declaration_order() {
        // a: 健康度 80，用量 100
        // b: 健康度 95（最高），用量 500
        // c: 健康度未知，用量 50（最低）
        let mut a = candidate("a");
        a.health_score = Some(80);
        a.usage = Some(100);

        let mut b = candidate("b");
        b.health_score = Some(95);
        b.usage = Some(500);

        let mut c = candidate("c");
        c.health_score = None;
        c.usage = Some(50);

        // 健康度第一：虽然 b 用量高，但健康度最高 ⇒ 选 b
        let list = vec![a.clone(), b.clone(), c.clone()];
        assert_eq!(
            chosen(Strategy::Smart, &list, 0),
            Some(1),
            "健康度最高者优先"
        );

        // 当健康度相同（同为 90）：比用量最低
        let mut a_equal = a.clone();
        a_equal.health_score = Some(95); // 与 b 相同，但 a 用量 100 < b 用量 500
        let list_equal = vec![a_equal, b.clone()];
        assert_eq!(
            chosen(Strategy::Smart, &list_equal, 0),
            Some(0),
            "健康度并列时用量最低者优先"
        );

        // 未知健康度的候选排在已知之后（即使其用量再低，也不能胜过已知健康节点）
        let list_unknown = vec![c.clone(), a.clone()];
        assert_eq!(
            chosen(Strategy::Smart, &list_unknown, 0),
            Some(1),
            "已知健康节点优于未知节点"
        );
    }
}
