//! Go 对拍夹具出口（GW-03/04/05/06 网关判据）。
//!
//! 与 `registry.rs`、`window_layout.rs`、`audit.rs` 同一做法：Rust 侧是真值，
//! 夹具由 Rust 产出，Go 侧逐字节比对。本模块只属于测试构建，不进产品二进制。
//!
//! 环境变量 `AGENTISLAND_GATEWAY_FIXTURE_DIR` 指向输出目录；未设置时全部跳过。

use std::collections::BTreeMap;
use std::path::PathBuf;

use serde_json::{json, Value};

use crate::connection_http::Failure;
use crate::gateway_conditions::{Condition, Facts, Intent, RoutingMode, Rule, Sticky};
use crate::gateway_fallback::{self, FallbackRefusal};
use crate::gateway_protocol::{Capability, Protocol, Support};
use crate::gateway_retry::{self, Eligibility};
use crate::gateway_routing::{Candidate, Member, Selection, Strategy};

fn fixture_dir() -> Option<PathBuf> {
    std::env::var_os("AGENTISLAND_GATEWAY_FIXTURE_DIR").map(PathBuf::from)
}

fn write_fixture(dir: &PathBuf, name: &str, rows: &Value) {
    let path = dir.join(name);
    let mut text = serde_json::to_string_pretty(rows).expect("fixture serialises");
    text.push('\n');
    std::fs::write(&path, text).expect("fixture writes");
}

fn candidate_json(candidate: &Candidate) -> Value {
    json!({
        "name": candidate.name,
        "weight": candidate.weight,
        "paused": candidate.paused,
        "health_score": candidate.health_score,
        "usage": candidate.usage,
        "issued": candidate.issued,
    })
}

fn failure_json(failure: &Failure) -> Value {
    let status = match failure {
        Failure::HttpStatus(code) => *code,
        _ => 0,
    };
    json!({"kind": failure.code(), "status": status})
}

fn condition_json(condition: &Condition) -> Value {
    match condition {
        Condition::Project(value) => json!({"kind": "project", "value": value}),
        Condition::LocalTime {
            start_minutes,
            end_minutes,
        } => json!({
            "kind": "local_time",
            "start_minutes": start_minutes,
            "end_minutes": end_minutes,
        }),
        Condition::HasImage(expected) => json!({"kind": "has_image", "expected": expected}),
        Condition::ContextMentions(needle) => {
            json!({"kind": "context_mentions", "value": needle})
        }
        Condition::PathWithin { root, path } => {
            json!({"kind": "path_within", "root": root, "path": path})
        }
        Condition::ContextDepth { min_turns } => {
            json!({"kind": "context_depth", "min_turns": min_turns})
        }
    }
}

fn facts_json(facts: &Facts) -> Value {
    json!({
        "project": facts.project,
        "local_minutes": facts.local_minutes,
        "has_image": facts.has_image,
        "context": facts.context,
        "touched_path": facts.touched_path,
        "context_turns": facts.context_turns,
    })
}

fn intent_json(intent: &Intent) -> Value {
    match intent {
        Intent::Resolved(target) => json!({"kind": "resolved", "target": target}),
        Intent::Unavailable => json!({"kind": "unavailable"}),
        Intent::NoMatch => json!({"kind": "no_match"}),
    }
}

fn strategy_json(strategy: Strategy) -> Value {
    json!(strategy.as_str())
}

fn candidate_set() -> Vec<Candidate> {
    vec![
        Candidate {
            name: "a".into(),
            weight: None,
            paused: false,
            health_score: None,
            usage: None,
            issued: 0,
        },
        Candidate {
            name: "b".into(),
            weight: None,
            paused: false,
            health_score: None,
            usage: None,
            issued: 0,
        },
        Candidate {
            name: "c".into(),
            weight: None,
            paused: false,
            health_score: None,
            usage: None,
            issued: 0,
        },
    ]
}

fn protocol_fixture(dir: &PathBuf) {
    let mut rows = Vec::new();
    for (protocol, capability, support) in crate::gateway_protocol::matrix() {
        rows.push(json!({
            "protocol": protocol.as_str(),
            "capability": capability.as_str(),
            "support": support.as_str(),
        }));
    }
    write_fixture(dir, "protocol.json", &Value::Array(rows));
}

fn routing_fixture(dir: &PathBuf) {
    let plain = candidate_set();
    let mut with_health = candidate_set();
    with_health[0].health_score = Some(40);
    with_health[1].health_score = Some(90);
    with_health[2].health_score = None;
    // 未知健康度排在**前面**：只有这种排列才会走到 smart 的
    // 「已知健康度优于未知」分支（best 未知、后来者已知）。
    let mut health_unknown_first = candidate_set();
    health_unknown_first[0].health_score = None;
    health_unknown_first[1].health_score = Some(90);
    health_unknown_first[2].health_score = Some(40);
    // 未知夹在中间：best 已知、后来者未知（另一侧分支）。
    let mut health_unknown_middle = candidate_set();
    health_unknown_middle[0].health_score = Some(50);
    health_unknown_middle[1].health_score = None;
    health_unknown_middle[2].health_score = Some(70);
    // 用量未知排在前面：走 usage 的「已知用量优于未知」分支。
    let mut usage_unknown_first = candidate_set();
    usage_unknown_first[0].usage = None;
    usage_unknown_first[1].usage = Some(9_000_000);
    usage_unknown_first[2].usage = Some(1_000);
    // 健康度并列、用量不同：走 smart 的用量决胜分支。
    let mut health_tied_usage = candidate_set();
    for candidate in health_tied_usage.iter_mut() {
        candidate.health_score = Some(50);
    }
    health_tied_usage[0].usage = Some(9_000_000);
    health_tied_usage[1].usage = Some(1_000);
    health_tied_usage[2].usage = None;
    let mut with_usage = candidate_set();
    with_usage[0].usage = None;
    with_usage[1].usage = Some(9_000_000);
    with_usage[2].usage = Some(1_000);
    let mut all_unknown_usage = candidate_set();
    for candidate in all_unknown_usage.iter_mut() {
        candidate.usage = None;
    }
    let mut with_pause = candidate_set();
    with_pause[0].paused = true;
    let mut all_paused = candidate_set();
    for candidate in all_paused.iter_mut() {
        candidate.paused = true;
    }
    let mut weighted = candidate_set();
    weighted[0].weight = Some(9);
    weighted[1].weight = Some(1);
    weighted[2].weight = None;
    let mut with_issued = candidate_set();
    with_issued[0].issued = 4;
    with_issued[1].issued = 2;
    with_issued[2].issued = 2;

    let sets: Vec<(&str, Vec<Candidate>)> = vec![
        ("plain", plain),
        ("health", with_health),
        ("health_unknown_first", health_unknown_first),
        ("health_unknown_middle", health_unknown_middle),
        ("usage_unknown_first", usage_unknown_first),
        ("health_tied_usage", health_tied_usage),
        ("usage", with_usage),
        ("all_unknown_usage", all_unknown_usage),
        ("one_paused", with_pause),
        ("all_paused", all_paused),
        ("weighted", weighted),
        ("issued", with_issued),
    ];

    let mut rows = Vec::new();
    for strategy in [
        Strategy::Smart,
        Strategy::Order,
        Strategy::Rotate,
        Strategy::Usage,
        Strategy::Pace,
        Strategy::Weight,
    ] {
        for (label, candidates) in &sets {
            for rotation in [0u64, 1, 3, 7, 200] {
                let selection = strategy.select(candidates, rotation);
                let result = match selection {
                    Selection::Chosen(index) => json!({"index": index, "exhausted": false}),
                    Selection::Exhausted => json!({"index": -1, "exhausted": true}),
                };
                rows.push(json!({
                    "case": {
                        "label": label,
                        "strategy": strategy_json(strategy),
                        "rotation_index": rotation,
                        "candidates": candidates.iter().map(candidate_json).collect::<Vec<_>>(),
                    },
                    "result": result,
                }));
            }
        }
    }
    write_fixture(dir, "routing.json", &Value::Array(rows));
}

fn group_fixture(dir: &PathBuf) {
    let mut edges_cases: Vec<(String, BTreeMap<String, Vec<String>>, usize)> = Vec::new();
    let mut cycle = BTreeMap::new();
    cycle.insert("a".to_string(), vec!["b".to_string()]);
    cycle.insert("b".to_string(), vec!["a".to_string()]);
    edges_cases.push(("cycle".to_string(), cycle, crate::gateway_routing::MAX_GROUP_DEPTH));
    let mut self_loop = BTreeMap::new();
    self_loop.insert("a".to_string(), vec!["a".to_string()]);
    edges_cases.push((
        "self_loop".to_string(),
        self_loop,
        crate::gateway_routing::MAX_GROUP_DEPTH,
    ));
    let mut deep = BTreeMap::new();
    for index in 0..9 {
        deep.insert(index.to_string(), vec![(index + 1).to_string()]);
    }
    edges_cases.push(("deep".to_string(), deep, crate::gateway_routing::MAX_GROUP_DEPTH));
    let mut shallow = BTreeMap::new();
    shallow.insert("root".to_string(), vec!["mid".to_string()]);
    shallow.insert("mid".to_string(), vec!["leaf".to_string()]);
    edges_cases.push((
        "shallow".to_string(),
        shallow,
        crate::gateway_routing::MAX_GROUP_DEPTH,
    ));
    edges_cases.push((
        "zero_depth".to_string(),
        BTreeMap::new(),
        0,
    ));

    let mut validate_rows = Vec::new();
    for (label, map, max_depth) in &edges_cases {
        let edges = |name: &str| map.get(name).cloned().unwrap_or_default();
        let root = map.keys().next().cloned().unwrap_or_else(|| "root".to_string());
        let result = match crate::gateway_routing::validate_group(&root, &edges, *max_depth) {
            Ok(()) => json!({"ok": true, "reason": Value::Null}),
            Err(reason) => json!({"ok": false, "reason": reason}),
        };
        validate_rows.push(json!({
            "case": {
                "label": label,
                "root": root,
                "edges": map,
                "max_depth": max_depth,
            },
            "result": result,
        }));
    }
    write_fixture(dir, "group_validate.json", &Value::Array(validate_rows));

    let mut members: BTreeMap<String, Vec<Member>> = BTreeMap::new();
    let leaf = |name: &str| Candidate {
        name: name.into(),
        weight: None,
        paused: false,
        health_score: None,
        usage: None,
        issued: 0,
    };
    members.insert(
        "root".to_string(),
        vec![
            Member::Group("sub-fast".into()),
            Member::Group("sub-fallback".into()),
            Member::Leaf(leaf("standalone")),
        ],
    );
    members.insert(
        "sub-fast".to_string(),
        vec![Member::Leaf(leaf("model-a")), Member::Leaf(leaf("model-b"))],
    );
    members.insert(
        "sub-fallback".to_string(),
        vec![Member::Leaf(leaf("model-b")), Member::Leaf(leaf("model-c"))],
    );

    let mut flatten_edges: BTreeMap<String, Vec<String>> = BTreeMap::new();
    for (name, list) in &members {
        let groups: Vec<String> = list
            .iter()
            .filter_map(|member| match member {
                Member::Group(group) => Some(group.clone()),
                Member::Leaf(_) => None,
            })
            .collect();
        flatten_edges.insert(name.clone(), groups);
    }
    let edges = |name: &str| flatten_edges.get(name).cloned().unwrap_or_default();
    let resolver = |name: &str| members.get(name).cloned().unwrap_or_default();
    let flat = crate::gateway_routing::flatten_group(
        "root",
        &resolver,
        &edges,
        crate::gateway_routing::MAX_GROUP_DEPTH,
    );
    let mut flatten_rows = Vec::new();
    let flatten_result = match flat {
        Ok(candidates) => json!({
            "candidates": candidates.iter().map(candidate_json).collect::<Vec<_>>(),
            "error": Value::Null,
        }),
        Err(reason) => json!({"candidates": Value::Null, "error": reason}),
    };
    flatten_rows.push(json!({
        "case": {
            "label": "nested_dedup",
            "root": "root",
            "members": members
                .iter()
                .map(|(name, list)| {
                    (
                        name.clone(),
                        list.iter()
                            .map(|member| match member {
                                Member::Leaf(candidate) => json!({
                                    "kind": "leaf",
                                    "candidate": candidate_json(candidate),
                                }),
                                Member::Group(group) => json!({
                                    "kind": "group",
                                    "group": group,
                                }),
                            })
                            .collect::<Vec<_>>(),
                    )
                })
                .collect::<BTreeMap<_, _>>(),
            "max_depth": crate::gateway_routing::MAX_GROUP_DEPTH,
        },
        "result": flatten_result,
    }));
    write_fixture(dir, "group_flatten.json", &Value::Array(flatten_rows));
}

fn retry_fixture(dir: &PathBuf) {
    let failures = vec![
        Failure::InvalidAddress,
        Failure::InsecureTransport,
        Failure::InvalidCredential,
        Failure::CredentialUnavailable,
        Failure::Unavailable,
        Failure::Timeout,
        Failure::Tls,
        Failure::Redirect,
        Failure::AuthFailed,
        Failure::RefreshFailed,
        Failure::Forbidden,
        Failure::RateLimited,
        Failure::HttpStatus(400),
        Failure::HttpStatus(401),
        Failure::HttpStatus(403),
        Failure::HttpStatus(404),
        Failure::HttpStatus(405),
        Failure::HttpStatus(413),
        Failure::HttpStatus(414),
        Failure::HttpStatus(415),
        Failure::HttpStatus(422),
        Failure::HttpStatus(429),
        Failure::HttpStatus(500),
        Failure::HttpStatus(503),
        Failure::HttpStatus(599),
        Failure::HttpStatus(418),
        Failure::HttpStatus(302),
        Failure::TooLarge,
        Failure::InvalidJson,
        Failure::UnsupportedEncoding,
    ];
    let mut rows = Vec::new();
    for failure in &failures {
        for prior in [0u32, 1, 2, 3] {
            let eligibility = gateway_retry::classify(failure);
            rows.push(json!({
                "case": {
                    "failure": failure_json(failure),
                    "prior_retries": prior,
                },
                "result": {
                    "eligibility": eligibility.as_str(),
                    "auto_retryable": eligibility.auto_retryable(),
                    "budget": gateway_retry::budget(eligibility, prior),
                },
            }));
        }
    }
    write_fixture(dir, "retry.json", &Value::Array(rows));
}

fn fallback_fixture(dir: &PathBuf) {
    let chains: Vec<(&str, Vec<String>)> = vec![
        ("empty", vec![]),
        ("single", vec!["primary".into()]),
        (
            "normal",
            vec!["primary".into(), "secondary".into(), "tertiary".into()],
        ),
        ("duplicate", vec!["a".into(), "b".into(), "a".into()]),
        (
            "too_long",
            (0..=gateway_fallback::MAX_FALLBACK_CHAIN)
                .map(|index| format!("c{index}"))
                .collect(),
        ),
    ];
    let mut rows = Vec::new();
    for (label, chain) in &chains {
        let refusal = match gateway_fallback::validate_chain(chain) {
            Ok(()) => Value::Null,
            Err(reason) => json!(reason.as_str()),
        };
        let first = gateway_fallback::first_candidate(chain);
        let next = gateway_fallback::next_candidate(chain, "primary");
        let next_unknown = gateway_fallback::next_candidate(chain, "unknown");
        rows.push(json!({
            "case": {"label": label, "chain": chain},
            "result": {
                "valid": refusal.is_null(),
                "refusal": refusal,
                "first": first,
                "next": next,
                "next_unknown": next_unknown,
            },
        }));
    }
    for eligibility in [
        Eligibility::Transient,
        Eligibility::Throttled,
        Eligibility::Credential,
        Eligibility::Request,
        Eligibility::Configuration,
    ] {
        rows.push(json!({
            "case": {"label": "should_fallback", "eligibility": eligibility.as_str()},
            "result": {"should_fallback": gateway_fallback::should_fallback(eligibility)},
        }));
    }
    write_fixture(dir, "fallback.json", &Value::Array(rows));
}

fn conditions_fixture(dir: &PathBuf) {
    let rule = |name: &str, conditions: Vec<Condition>, target: &str| Rule {
        name: name.into(),
        conditions,
        target: target.into(),
    };
    let base_facts = || Facts {
        project: Some("web".into()),
        local_minutes: Some(9 * 60),
        has_image: Some(false),
        context: Some("请修一下登录页的样式".into()),
        touched_path: None,
        context_turns: None,
    };

    let mut match_rows = Vec::new();
    let facts_variants = vec![
        ("full", base_facts()),
        (
            "empty",
            Facts {
                project: None,
                local_minutes: None,
                has_image: None,
                context: None,
                touched_path: None,
                context_turns: None,
            },
        ),
        (
            "with_path",
            Facts {
                project: Some("web".into()),
                local_minutes: Some(23 * 60),
                has_image: Some(true),
                context: Some("看看 APPLE 的文档".into()),
                touched_path: Some("/work/app/src/main.rs".into()),
                context_turns: Some(12),
            },
        ),
        // 工作时段结束点：结束分钟是**开区间**，18:00 整点不算命中。
        (
            "work_end",
            Facts {
                project: Some("web".into()),
                local_minutes: Some(18 * 60),
                has_image: Some(false),
                context: Some("请修一下登录页的样式".into()),
                touched_path: None,
                context_turns: None,
            },
        ),
    ];
    let rules = vec![
        rule("图片", vec![Condition::HasImage(true)], "vision"),
        rule("项目", vec![Condition::Project("web".into())], "web-target"),
        rule("兜底", vec![], "fallback"),
        rule(
            "夜间",
            vec![Condition::LocalTime {
                start_minutes: 22 * 60,
                end_minutes: 2 * 60,
            }],
            "night",
        ),
        rule(
            "工作时段",
            vec![Condition::LocalTime {
                start_minutes: 9 * 60,
                end_minutes: 18 * 60,
            }],
            "work-hours",
        ),
        rule(
            "关键词",
            vec![Condition::ContextMentions("apple".into())],
            "keyword",
        ),
        rule(
            "路径",
            vec![Condition::PathWithin {
                root: "/work/app".into(),
                path: "/work/app/src/main.rs".into(),
            }],
            "inside",
        ),
        rule(
            "深度",
            vec![Condition::ContextDepth { min_turns: 10 }],
            "deep",
        ),
    ];
    for (label, facts) in &facts_variants {
        for rule in &rules {
            match_rows.push(json!({
                "case": {
                    "label": label,
                    "rule": {
                        "name": rule.name,
                        "target": rule.target,
                        "conditions": rule.conditions.iter().map(condition_json).collect::<Vec<_>>(),
                    },
                    "facts": facts_json(facts),
                },
                "result": {"matches": rule.matches(facts)},
            }));
        }
    }
    write_fixture(dir, "rule_matches.json", &Value::Array(match_rows));

    let mut route_rows = Vec::new();
    let intents = vec![
        ("resolved", Intent::Resolved("intent-target".into())),
        ("unavailable", Intent::Unavailable),
        ("no_match", Intent::NoMatch),
    ];
    let mut steps: Vec<Value> = Vec::new();
    let mut results: Vec<Value> = Vec::new();
    let mut sticky = Sticky::default();
    let sequence = vec![
        ("normal", 1u64, base_facts(), Intent::Unavailable),
        ("normal", 1, base_facts(), Intent::Resolved("late-target".into())),
        ("normal", 2, base_facts(), Intent::Unavailable),
        ("strict", 3, base_facts(), Intent::Unavailable),
        ("normal", 4, base_facts(), Intent::Resolved("intent-target".into())),
        ("normal", 4, base_facts(), Intent::Unavailable),
    ];
    for (mode, round, facts, intent) in sequence {
        let routing_mode = match mode {
            "strict" => RoutingMode::Strict,
            _ => RoutingMode::Normal,
        };
        let selection = crate::gateway_conditions::route_with_mode(
            &rules,
            &facts,
            &intent,
            round,
            &mut sticky,
            routing_mode,
        );
        steps.push(json!({
            "facts": facts_json(&facts),
            "intent": intent_json(&intent),
            "round": round,
            "mode": mode,
        }));
        results.push(match selection {
            crate::gateway_conditions::Selection::Target { target, source } => {
                json!({"target": target, "source": source, "unrouted": false})
            }
            crate::gateway_conditions::Selection::Unrouted => {
                json!({"target": Value::Null, "source": Value::Null, "unrouted": true})
            }
        });
    }
    route_rows.push(json!({
        "case": {
            "label": "sequence",
            "rules": rules
                .iter()
                .map(|rule| json!({
                    "name": rule.name,
                    "target": rule.target,
                    "conditions": rule.conditions.iter().map(condition_json).collect::<Vec<_>>(),
                }))
                .collect::<Vec<_>>(),
            "steps": steps,
        },
        "result": {"steps": results},
    }));

    let mut no_rule_rows = Vec::new();
    let empty_rules: Vec<Rule> = Vec::new();
    let mut empty_sticky = Sticky::default();
    let selection = crate::gateway_conditions::route_with_mode(
        &empty_rules,
        &base_facts(),
        &Intent::Unavailable,
        1,
        &mut empty_sticky,
        RoutingMode::Normal,
    );
    no_rule_rows.push(json!({
        "case": {
            "label": "no_rules",
            "rules": Vec::<Value>::new(),
            "steps": vec![json!({
                "facts": facts_json(&base_facts()),
                "intent": intent_json(&Intent::Unavailable),
                "round": 1,
                "mode": "normal",
            })],
        },
        "result": {
            "steps": vec![match selection {
                crate::gateway_conditions::Selection::Target { target, source } => {
                    json!({"target": target, "source": source, "unrouted": false})
                }
                crate::gateway_conditions::Selection::Unrouted => {
                    json!({"target": Value::Null, "source": Value::Null, "unrouted": true})
                }
            }],
        },
    }));
    route_rows.extend(no_rule_rows);
    write_fixture(dir, "conditions.json", &Value::Array(route_rows));

    let mut path_rows = Vec::new();
    for (root, path) in [
        ("/work/app", "/work/app/src/main.rs"),
        ("/work/app", "/work/app-evil/src/main.rs"),
        ("/work/app", "/work/app"),
        ("/work/app", "/work"),
        ("/work/app/", "/work/app/src"),
        ("/work/app", "/work/app/../etc/passwd"),
        ("/work/app", "/other/app/src"),
        ("", "/work/app/src"),
        ("/work/app", ""),
    ] {
        path_rows.push(json!({
            "case": {"root": root, "path": path},
            "result": {"within": crate::gateway_conditions::path_within(root, path)},
        }));
    }
    write_fixture(dir, "path_within.json", &Value::Array(path_rows));

    let _ = Protocol::Chat;
    let _ = Capability::Streaming;
    let _ = Support::Unknown;
    let _ = FallbackRefusal::EmptyChain;
}

fn intent_cache_fixture(dir: &PathBuf) {
    use crate::gateway_conditions::{IntentCache, INTENT_CACHE_CAP, INTENT_CACHE_TTL_MS};

    let mut cache = IntentCache::new();
    let mut ops = Vec::new();
    let mut results = Vec::new();

    cache.put("  alpha  ", "t-alpha", 1_000);
    ops.push(json!({"op": "put", "prompt": "  alpha  ", "target": "t-alpha", "now_ms": 1_000}));
    results.push(json!({"hit": Value::Null, "target": Value::Null}));

    for (prompt, now) in [
        ("alpha", 1_000i64),
        ("alpha", 1_000 + INTENT_CACHE_TTL_MS),
        ("alpha", 1_000 + INTENT_CACHE_TTL_MS + 1),
    ] {
        let hit = cache.get(prompt, now).map(|value| value.to_string());
        ops.push(json!({"op": "get", "prompt": prompt, "now_ms": now}));
        results.push(match hit {
            Some(target) => json!({"hit": true, "target": target}),
            None => json!({"hit": false, "target": Value::Null}),
        });
    }

    let mut rows = Vec::new();
    rows.push(json!({
        "case": {"label": "ttl", "ops": ops},
        "result": {"ops": results},
    }));

    // 容量淘汰：时间戳各不相同，最旧的一条必然被淘汰。
    let mut full = IntentCache::new();
    for index in 0..INTENT_CACHE_CAP {
        full.put(&format!("key-{index}"), "t", index as i64 + 1);
    }
    full.put("key-new", "t-new", INTENT_CACHE_CAP as i64 + 10);
    let oldest = full.get("key-0", 1).map(|value| value.to_string());
    let kept = full.get("key-1", 1).map(|value| value.to_string());
    let fresh = full.get("key-new", INTENT_CACHE_CAP as i64 + 10).map(|value| value.to_string());
    rows.push(json!({
        "case": {
            "label": "eviction",
            "ops": [{
                "op": "fill",
                "count": INTENT_CACHE_CAP,
                "put": "key-new",
                "now_ms": INTENT_CACHE_CAP as i64 + 10,
            }],
        },
        "result": {
            "oldest_evicted": oldest.is_none(),
            "kept": kept.is_some(),
            "fresh": fresh.as_deref(),
        },
    }));
    write_fixture(dir, "intent_cache.json", &Value::Array(rows));
}

#[test]
fn go_gateway_fixture() {
    let Some(dir) = fixture_dir() else {
        return;
    };
    std::fs::create_dir_all(&dir).expect("fixture dir creates");
    protocol_fixture(&dir);
    routing_fixture(&dir);
    group_fixture(&dir);
    retry_fixture(&dir);
    fallback_fixture(&dir);
    conditions_fixture(&dir);
    intent_cache_fixture(&dir);
}
