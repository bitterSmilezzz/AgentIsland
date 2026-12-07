#!/bin/bash
# 提交 / 发版前的密钥与个人信息扫描（红线见 docs/agent/desensitization.md）。
#
# 为什么不是「零命中才算过」：本仓的测试夹具与调研文档合法地写着假口令与占位收件地址，
# 硬要清零只会让人把规则调瞎。改成**棘轮**：命中的 (规则, 文件, 行内容) 三元组要在
# scripts/secrets-baseline.txt 里逐条备过案，新增即失败——真凭据必然是新命中，
# 而为凑 baseline 把某条真东西备进案里，diff 看得见。
# 「凭据前缀 / 私钥块」两类是例外：它们绝对零命中，不许进 baseline。
#
# 用法：
#   scripts/scan-secrets.sh              # 扫工作区中 git 认得的全部文件
#   scripts/scan-secrets.sh --staged     # 只扫已暂存内容（提交前）
#   scripts/scan-secrets.sh --release    # 工作区 + 全部 git 对象（发版前）
#   scripts/scan-secrets.sh --history    # 只扫 git 对象
#   scripts/scan-secrets.sh --rebaseline # 人工核对后重写 baseline
#   SCAN_USER=<name> scripts/scan-secrets.sh  # 身份规则用名；默认 $USER，CI 里注入开发者用户名
#
# ── 铁律：这个脚本只能「真的扫完了」才说通过 ────────────────────────────────
# 曾经有两处失败是静默的，症状都是「什么都没扫，却打印 ✓」：
#   1. `cd` 与 `git` 失败后 file_list 输出空列表，下游把空列表当「无待扫文件」放行；
#   2. 中间文件（HITS / 文件列表）的写入失败没人接，空文件被读成「零命中」。
# 两者都由 put / load_file_list 兜住：任何一步失败就 exit 3，绝不放行。
set -uo pipefail
cd "$(dirname "$0")/.." || { echo "✗ 进不了仓库根目录" >&2; exit 3; }

MODE="${1:-worktree}"
case "$MODE" in
    --staged) MODE=staged ;;
    --release) MODE=release ;;
    --history) MODE=history ;;
    --rebaseline) MODE=rebaseline ;;
    worktree) ;;
    *) echo "用法: $0 [--staged|--release|--history|--rebaseline]" >&2; exit 2 ;;
esac

BASELINE="scripts/secrets-baseline.txt"
HISTORY_ALLOW="scripts/secrets-history-allow.txt"
# Every invocation owns its workspace, including raw matches and blob content.
# mktemp creates the directory exclusively; the subshell's umask enforces 0700
# without changing permissions on the intentional --rebaseline output.
RUN_TMP="$(umask 077; mktemp -d "${TMPDIR:-/tmp}/scan-secrets.XXXXXXXX")" || {
    echo "✗ 建不了扫描临时目录，门禁不放行" >&2
    exit 3
}
# Only remove the directory this run created. SIGKILL cannot run shell traps;
# its private remnants are never reused as another run's input or success proof.
# 清理只针对本轮自己创建的东西：RUN_TMP 目录本身，加上 put 在目标同目录创建的发布临时文件
# （仅 --rebaseline 的仓库侧 baseline）。不动别人的临时文件。
cleanup_run() {
    local status="$1" f
    if [[ -f "$RUN_TMP/created.txt" ]]; then
        while IFS= read -r f; do
            [[ -n "$f" ]] && rm -f -- "$f"
        done < "$RUN_TMP/created.txt"
    fi
    rm -rf -- "$RUN_TMP"
    return "$status"
}
trap 'status=$?; trap - EXIT INT TERM; cleanup_run "$status"; exit "$status"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
HITS="$RUN_TMP/hits.txt"
BLOBSTREAM="$RUN_TMP/blobs.txt"
FILES_RAW="$RUN_TMP/files.raw"
FILES="$RUN_TMP/files.txt"
MATCHES="$RUN_TMP/matches.txt"
BASELINE_COPY="$RUN_TMP/baseline.txt"
SHAS="$RUN_TMP/shas.txt"
PATHS="$RUN_TMP/paths.txt"
# 进程内一次性备忘，只由 blob_stream 置位。刻意**不**用「/tmp 文件是否存在」当记忆：
# 那等于跨进程复用上一轮的对象流，新提交的 blob 永远扫不到，门禁会假绿。
BLOBSTREAM_READY=""

# 身份类规则用的「本机用户名」，不写死在脚本里——写死等于把开发者代号放进被扫描的仓库。
#
# 但环境变量里的名字不一定是开发者身份：CI runner 上 `$USER` 就是通用账号名
# `runner`（Windows 是 `runneradmin`）。拿它当敏感词，源码与文档里正常的英文词
# "runner" 会全部命中——实测 `USER=runner` 时 287 条未备案命中，macOS job 卡在
# 扫描这一步，后面的 ci profile、构建与 package 验收**一条都跑不到**，CI 于是
# 长期全红（见 .github/workflows/build.yml 的 macOS job）。
# 所以：
# - `SCAN_USER` 优先；CI 要保留这两条规则就用仓库变量 AGENTISLAND_SCAN_USER 注入
#   开发者本机用户名；
# - 没有注入、拿到的又是通用账号名时，**显式停用** username 与 local_user_path
#   两条规则并在 stderr 说明。不静默当成「零命中」，也不拿通用名制造假红。
WHOAMI="${SCAN_USER:-${USER:-$(id -un)}}"
[[ -n "$WHOAMI" ]] || { echo "取不到本机用户名，身份类规则无法生效" >&2; exit 2; }
GENERIC_IDENTITIES=(runner runneradmin root ubuntu admin user circleci travis jenkins buildkite vsts ec2-user)
IDENTITY_ACTIVE=1
for generic in "${GENERIC_IDENTITIES[@]}"; do
    if [[ "$WHOAMI" == "$generic" ]]; then
        IDENTITY_ACTIVE=0
        break
    fi
done
if [[ "$IDENTITY_ACTIVE" -eq 0 ]]; then
    printf '注意：%s 是通用/CI 账号名，不是开发者身份；username 与 local_user_path 规则本轮停用。\n' "$WHOAMI" >&2
    printf '      要保留这两条规则，请设置 SCAN_USER=<开发者本机用户名>（CI 用仓库变量 AGENTISLAND_SCAN_USER）。\n' >&2
fi

RULE_IDS=(cred_prefix private_key secret_assign url_token_param local_user_path username email phone)
RULE_PAT=(
  '(sk|pk|rk)-[A-Za-z0-9]{16,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{25,}|ya29\.[0-9A-Za-z_-]{20,}'
  '-----BEGIN [A-Z ]*PRIVATE KEY-----'
  '(password|passwd|api[_-]?key|access[_-]?token|auth[_-]?token|secret)["'"'"']?[[:space:]]*[:=][[:space:]]*["'"'"'][^"'"'"']{4,}'
  '[?&](access[_-]?token|api[_-]?key|auth[_-]?token|token|key|secret)=[A-Za-z0-9_-]{12,}'
  "/Users/$WHOAMI"
  "$WHOAMI"
  '[A-Za-z0-9._%+-]+@[A-Za-z][A-Za-z0-9-]*\.(com|cn|net|org|io|dev|ai|co|me|app|xyz)'
  '(^|[^0-9])1[3-9][0-9]{9}([^0-9]|$)'
)
# 绝对零命中的规则（真凭据的形状，没有「假值」这一说）
HARD=(cred_prefix private_key)
is_hard() { local r; for r in "${HARD[@]}"; do [[ "$r" == "$1" ]] && return 0; done; return 1; }
# 通用/CI 账号名下，两条身份规则不参与扫描（原因见 WHOAMI 处注释）。
identity_rule_inactive() {
    [[ "$IDENTITY_ACTIVE" -eq 0 ]] && [[ "$1" == username || "$1" == local_user_path ]]
}

# 命中内容不回显原文：截断 + 打码，密钥不会因此进到终端或 CI 日志里
redact() { LC_ALL=C sed -E 's/[A-Za-z0-9_./+=~-]{9,}/«masked»/g' | cut -c1-100; }

# 所有中间文件的写入出口：先写临时文件再改名，且每一步失败都必须让脚本失败。
# 临时文件与目标**同目录**（同设备），mv 才是原子替换而不是复制+删除。
# 空文件在这里是「扫描没跑完」的信号，不是「零命中」的信号——下游分不清这两者。
put() {
    local dest="$1"; shift
    # 目标同目录 + 独占创建：mv 才是原子替换，且两个并发 run 不会撞同一个临时名。
    # 目标一律落在本轮私有 RUN_TMP 内；--rebaseline 的唯一例外是仓库里的 baseline，
    # 那里的 `.new.XXXXXX` 是发布路径而非共享中间文件。
    local tmpf
    tmpf="$(mktemp "${dest}.new.XXXXXX")" || { echo "✗ 建不了临时文件 ${dest}.new.XXXXXX" >&2; exit 3; }
    # 登记本轮创建的临时文件，中断时只清理这些（仓库侧的发布临时文件不能留在工作区）
    printf '%s\n' "$tmpf" >> "$RUN_TMP/created.txt" || exit 3
    "$@" > "$tmpf"   || { echo "✗ 生成 $tmpf 失败（$*）" >&2; rm -f "$tmpf"; exit 3; }
    mv -f "$tmpf" "$dest" || { echo "✗ 替换 $dest 失败" >&2; rm -f "$tmpf"; exit 3; }
}

# 用 `-z`（NUL 分隔）取路径，**不要**用默认输出。
# 默认输出会给含非 ASCII 的路径加引号并做八进制转义
# （`"docs/spec/\351\234\200\346\261\202.md"`），下游 `test -e` 拿到的是字面串，
# 判定「文件不存在」→ 列表被判空 → 门禁报「什么都没扫」并拒绝提交。
# 实测：只改中文名文档时 pre-commit 恒失败，而交互式全量扫描却是绿的——
# 差别就在这条路径上。NUL 分隔没有转义，中文路径原样通过。
file_list() {
    if [[ "$1" == staged ]]; then
        # 清单里**保留**删除项（不要 --diff-filter=ACM）：删掉文件本身不会引入任何
        # 新内容，但「暂存区一个改动都没有」和「只暂存了删除」必须分开——
        # 合并成一种就会让纯删除提交恒被拒（实测 exit 3「暂存区为空」）。
        # 已删除的路径由 load_file_list 的 -e 过滤，不会进入扫描列表。
        git diff --cached --name-only -z
    else
        # 只扫 git 认得的文件。.gitignore 排除的 .build/、dist/、artifacts/、.scratch/
        # 本就不入库不交付，扫它们等于把门禁淹死在构建缓存里
        git ls-files --cached --others --exclude-standard -z
    fi
}

# 取待扫文件列表。git 自己失败或列表为空都必须失败——「没扫到文件」不是「没有敏感内容」。
load_file_list() {
    local mode="$1" raw rc
    raw="$FILES_RAW"
    file_list "$mode" > "$raw"
    rc=$?
    if [[ $rc -ne 0 ]]; then
        echo "✗ 取文件列表失败（git 退出码 ${rc}）。目录不对还是仓库坏了？门禁不放行。" >&2
        exit 3
    fi
    # 只保留还存在于工作区的条目：git 跟踪但文件已删的（submodule 未初始化等）不是扫描失败。
    # 输入是 NUL 分隔（见 file_list），按 NUL 读——按行读会把整串当成一个路径。
    # 这里**不用 awk**：macOS 的 awk 对 `RS = "\0"` 支持不完整（实测 4 条只输出 1 条），
    # 于是列表被静默截断。Bash 的 `read -d ''` 是可靠的 NUL 读法。
    local item
    : > "$FILES"
    while IFS= read -r -d '' item; do
        [[ -n "$item" && -e "$item" ]] && printf '%s\0' "$item" >> "$FILES"
    done < "$raw"
    # 先判「清单本身为空」（真的什么都没暂存 / 仓库里没有 git 认得的文件）。
    # 这一步必须看 raw 而不是过滤后的 FILES：过滤会把删除项全部丢掉，
    # 于是「只暂存了删除」会被误判成「暂存区为空」。
    if [[ ! -s "$raw" ]]; then
        # 「暂存区为空」与「仓库里什么都没有」是两回事，报错要分开——
        # 否则 `--staged` 在还没 `git add` 时给出一句指向仓库的诊断，把人引错方向。
        if [[ "$mode" == staged ]]; then
            echo "✗ 暂存区为空：没有已暂存的改动可扫。" >&2
            echo "  先 git add 再跑；或确认你是不是漏了 add。" >&2
        else
            echo "✗ 待扫文件列表为空：这个仓库里一个存在且被 git 认得的文件都没有。" >&2
            echo "  这不是「没有敏感内容」，而是「什么都没扫」——门禁不放行。" >&2
        fi
        exit 3
    fi
    # 清单非空但过滤后为空：只可能是「暂存内容全是删除」。这不是失败，
    # 也不是「没扫」——待扫集合本来就是空的，删除无法引入新内容。
    # 调用方据此走「无新增内容」的通过路径。
    [[ -s "$FILES" ]] && return 0
    [[ "$mode" == staged ]] && return 0
    echo "✗ 待扫文件列表为空：这个仓库里一个存在且被 git 认得的文件都没有。" >&2
    echo "  这不是「没有敏感内容」，而是「什么都没扫」——门禁不放行。" >&2
    exit 3
}

scan_worktree() {
    : > "$HITS" 2>/dev/null || { echo "✗ 初始化 $HITS 失败" >&2; exit 3; }
    local idx rule pat f content ln row match rest grep_rc
    local files=()
    # `$FILES` 是 NUL 分隔（见 file_list 的注释），这里必须按 NUL 读：
    # 按行读会把整串当成一个路径，`-f` 失败后 files 为空，
    # 于是「扫了但什么都没扫」——正是那条中文路径缺陷的另一半。
    while IFS= read -r -d '' f; do
        [[ -f "$f" ]] && files+=("$f")
    done < "$FILES"
    [[ ${#files[@]} -gt 0 ]] || { echo "✗ 没有可扫描的常规文件" >&2; exit 3; }
    for idx in "${!RULE_IDS[@]}"; do
        rule="${RULE_IDS[$idx]}"; pat="${RULE_PAT[$idx]}"
        identity_rule_inactive "$rule" && continue
        # 一条规则只启动一次 grep。macOS 27 的系统 Bash 在逐文件密集 fork 时
        # 会触发 SIGTRAP；批量扫描也让 grep 的失败码不再被 process substitution 吞掉。
        LC_ALL=C grep -InHE -- "$pat" "${files[@]}" > "$MATCHES" 2>/dev/null
        grep_rc=$?
        [[ $grep_rc -le 1 ]] || { echo "✗ [$rule] 文件扫描失败（grep 退出码 ${grep_rc}）" >&2; exit 3; }
        while IFS= read -r match; do
            f="${match%%:*}"; rest="${match#*:}"
            ln="${rest%%:*}"; content="${rest#*:}"
            [[ "$content" == *"nosec:"* ]] && continue   # 就地豁免，理由必须写在同一行
            # 掩码放在写盘前：HITS 里永远不出现密钥原文
            row=$(printf '%s|%s|%s|%s\n' "$rule" "$f" \
                "$(printf '%s' "$content" | cksum | cut -d' ' -f1)" \
                "$(printf '%s' "$content" | redact)" | tr '\n' ' ') || exit 3
            printf '%s\n' "${row% }" >> "$HITS" || { echo "✗ 追加 $f:$ln 命中失败" >&2; exit 3; }
        done < "$MATCHES"
        # 去重走临时文件再改名：对同一文件 in-place sort 是曾经静默产出空文件的那一步
        put "$HITS" sort -u "$HITS"
    done
}

report_worktree() {
    local new hard_new baseline
    baseline="$BASELINE_COPY"
    # A missing baseline is a distinct failure, not an empty approved set.
    if [[ ! -e "$BASELINE" ]]; then
        echo "✗ 找不到基线 ${BASELINE}——没有基线就无法判断「新增」，门禁不放行。" >&2
        return 1
    fi
    grep -v '^#' "$BASELINE" | cut -d'|' -f1-3 | sort -u > "$baseline" || {
        echo "✗ 读取基线失败，门禁不放行" >&2
        return 1
    }
    [[ -f "$baseline" ]] || return 1
    new=$(comm -23 <(cut -d'|' -f1-3 "$HITS" | sort -u) "$baseline") || {
        echo "✗ 基线比较失败，门禁不放行" >&2
        return 1
    }
    if [[ -z "$new" ]]; then
        echo "✓ 工作区：$(wc -l < "$HITS" | tr -d ' ') 条命中全部已备案，无新增"
        return 0
    fi
    echo "✗ 工作区：新增 $(printf '%s\n' "$new" | wc -l | tr -d ' ') 条未备案命中" >&2
    printf '%s\n' "$new" | while IFS='|' read -r rule f h; do
        printf '    [%s] %s → %s\n' "$rule" "$f" "$(grep -m1 "^$rule|$f|$h|" "$HITS" | cut -d'|' -f4-)" >&2
    done
    hard_new=$(printf '%s\n' "$new" | while IFS='|' read -r rule rest; do
        is_hard "$rule" && printf '%s|%s\n' "$rule" "$rest"; done)
    if [[ -n "$hard_new" ]]; then
        echo "✗ 其中属于「绝对零命中」规则：不许进 baseline，删掉它并改走环境变量/钥匙串" >&2
        printf '%s\n' "$hard_new" | sed 's/^/    /' >&2
        return 1
    fi
    echo "  若确认都是假值：核对后运行 scripts/scan-secrets.sh --rebaseline" >&2
    return 1
}

blob_stream() {
    [[ -n "$BLOBSTREAM_READY" ]] && return 0
    # 每轮都从当前 git 重新枚举，进程内备忘只在同一次运行里省重复劳动。
    # 上一版拿 /tmp 文件是否存在当记忆，于是第二次发版会静默复用第一次的对象流：
    # v0.0.163 / v0.0.164 两次提交新增的 27 个 blob 就是这样一次都没进过历史扫描。
    # 顺带一提，工作区扫描用 grep -I 跳过二进制，历史扫描用 grep -a 不跳——
    # 所以「新提交的二进制文件里有没有东西」只有这一遍能回答，假绿的代价不是零。
    rm -f "$BLOBSTREAM" "$SHAS" "$PATHS"
    put "$SHAS" bash -c 'git rev-list --objects --all | awk "{print \$1}" | sort -u | git cat-file --batch-check 2>/dev/null | awk "\$2==\"blob\"{print \$1}"'
    # sha → 路径（重命名会让同一 blob 对应多个路径，全部保留）
    put "$PATHS" bash -c 'git rev-list --objects --all | awk "NF>=2{print \$1\"\t\"\$2}" | sort -u'
    # 一次性流式导出全部 blob，命中行前缀所属 blob 的 sha
    put "$BLOBSTREAM" bash -c 'git cat-file --batch < "$1" 2>/dev/null | LC_ALL=C awk "/^[0-9a-f]{40} blob [0-9]+\$/{sha=\$1; next} {print sha\"\t\"\$0}"' _ "$SHAS"
    BLOBSTREAM_READY=1
}

report_history() {
    blob_stream
    echo "==> git 对象：$(wc -l < "$SHAS" | tr -d ' ') 个 blob（含已删除的旧版本）"
    local idx rule pat fail=0 hits joined unreviewed
    local allow_shas allow_paths
    allow_shas=$(grep -v '^#' "$HISTORY_ALLOW" 2>/dev/null | sed -nE 's/^sha:([0-9a-f]+)\|.*/\1/p' | sort -u)
    allow_paths=$(grep -v '^#' "$HISTORY_ALLOW" 2>/dev/null | sed -nE 's/^path:([^|]+)\|.*/\1/p' | sort -u)
    for idx in "${!RULE_IDS[@]}"; do
        rule="${RULE_IDS[$idx]}"; pat="${RULE_PAT[$idx]}"
        # 历史里只追「会真泄漏」的五类：凭据形状、私钥、URL 里的 token、本机身份。
        # 测试假值（假邮箱/假口令）在历史里成百上千条，逐条备案没有意义
        case "$rule" in
            cred_prefix|private_key|url_token_param|local_user_path|username) ;;
            *) continue ;;
        esac
        if identity_rule_inactive "$rule"; then
            echo "-- [$rule] 跳过：通用/CI 账号名不是开发者身份"
            continue
        fi
        hits=$(LC_ALL=C grep -a -E "$pat" "$BLOBSTREAM" 2>/dev/null | cut -f1 | sort -u)
        [[ -z "$hits" ]] && { echo "✓ [$rule] 历史零命中"; continue; }
        joined=$(join -t$'\t' <(printf '%s\n' "$hits" | sort -u) "$PATHS")
        unreviewed=""
        while IFS=$'\t' read -r s p; do
            [[ -z "$s" ]] && continue
            printf '%s\n' "$allow_shas" | grep -qxF "$s" && continue
            local skip=0 pre
            while IFS= read -r pre; do
                [[ -n "$pre" && "$p" == "$pre"* ]] && { skip=1; break; }
            done <<< "$allow_paths"
            [[ $skip -eq 1 ]] && continue
            unreviewed+="$s  $p"$'\n'
        done <<< "$joined"
        if [[ -n "$unreviewed" ]]; then
            echo "✗ [$rule] $(printf '%s\n' "$unreviewed" | grep -c . ) 个未核准的 blob 命中（前 8 条）：" >&2
            printf '%s\n' "$unreviewed" | grep . | head -8 | sed 's/^/    blob /' >&2
            fail=1
        else
            echo "✓ [$rule] 历史命中 $(printf '%s\n' "$hits" | wc -l | tr -d ' ') 个 blob，全部在已核准豁免内"
        fi
    done
    return $fail
}

rc=0
case "$MODE" in
    rebaseline)
        load_file_list worktree
        scan_worktree
        put "$BASELINE" cat <<EOF
# 由 scripts/scan-secrets.sh --rebaseline 生成：rule|path|行内容校验和
# 只为「人核对过的假值」存在。加一行之前先问：这条要是真的，谁负责？
$(cut -d'|' -f1-3 "$HITS")
EOF
        [[ $? -eq 0 ]] || { echo "✗ 重写 $BASELINE 失败" >&2; exit 3; }
        echo "✓ 已重写 ${BASELINE}（$(wc -l < "$HITS" | tr -d ' ') 条）"
        exit 0
        ;;
    worktree|staged)
        load_file_list "$MODE"
        # 到这里 FILES 可能为空且不报错，只有一种情形：staged 且暂存内容全是删除。
        # load_file_list 已经证明清单非空，所以这不是「什么都没扫」。
        if [[ ! -s "$FILES" ]]; then
            echo "· 暂存内容只有删除：没有新增内容可扫（删除不会引入新内容）。"
            echo "✓ 密钥/个人信息扫描通过"
            exit 0
        fi
        scan_worktree
        report_worktree || rc=1
        ;;
    history)
        report_history || rc=1
        ;;
    release)
        load_file_list worktree
        scan_worktree
        report_worktree || rc=1
        report_history || rc=1
        ;;
esac

if [[ $rc -eq 0 ]]; then
    echo "✓ 密钥/个人信息扫描通过"
else
    echo "✗ 扫描未通过：先脱敏再发版，别绕这道闸（AGENTS.md 数据脱敏红线）" >&2
fi
exit $rc
