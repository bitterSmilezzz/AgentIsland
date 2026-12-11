"""复盘证据的来源类别（AUTO-02）。

需求要求记录「返工 / 回归 / 假验证」三类证据，矩阵该行也写着「lesson来源」。
账本 schema（v=1）只允许 SCHEMA_FIELDS 里的字段，而 validate 明确拒绝未知字段，
所以给条目加一个 "kind" 会同时打破既有账本与它的严格读取——那不是补齐，是改契约。

做法是把类别并入已有的 evidence 身份：证据串变成「类别：run_id」的固定形状，
于是同一 run 下的两类证据是两条不同条目（(key, seen_date, evidence) 幂等键因此仍然
成立），而「这条证据属于哪一类」可以被机械判定，不靠人读自由文本。

不变量：

- 类别只能是固定枚举，不接受自由文本——否则「分类」会退化成另一个自由字段，
  三个月后没人知道有哪些值；
- 证据必须指向一个 run（或一个明确的外部引用），空证据不算证据；
- 解析失败不猜类别。读不出类别的条目保持原样，由调用方决定怎么处理，
  不把未知折叠成某个默认值。
"""

from __future__ import annotations

EVIDENCE_KINDS = ("rework", "regression", "fake_verification")

SEPARATOR = ":"


def label(kind: str, reference: str) -> str:
    """把类别与引用拼成 evidence 字段的值。

    引用里的冒号会让解析变得含糊，所以这里拒绝它们，而不是事后靠 split 猜。
    """
    if kind not in EVIDENCE_KINDS:
        raise ValueError(f"unknown evidence kind: {kind!r}")
    reference = (reference or "").strip()
    if not reference:
        raise ValueError("evidence reference is empty")
    if SEPARATOR in reference:
        raise ValueError("evidence reference must not contain the separator")
    return f"{kind}{SEPARATOR}{reference}"


def parse(value: str) -> tuple[str, str]:
    """把 evidence 字段拆回 (类别, 引用)。

    读不出类别时返回 ("", 原值)：这不是「默认成某类」，而是「不知道是哪类」。
    调用方必须把后者当作未分类处理，不能当作 rework 之类去统计。
    """
    text = value or ""
    head, sep, tail = text.partition(SEPARATOR)
    if sep and head in EVIDENCE_KINDS and tail:
        return head, tail
    return "", text


def is_classified(value: str) -> bool:
    return parse(value)[0] != ""
