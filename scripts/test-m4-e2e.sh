#!/bin/bash
# M4 end-to-end test: memory CRUD and recall_memory through the real chat.
#
# It drives ./bin/silphium against the real gateway and a dedicated SurrealDB
# database (default: memory-e2e), so it never touches the daily memory rows.
# Input is piped through a fifo and every step waits for the next "你> "
# prompt, so the run is non-interactive and also covers piped input.
#
#   scripts/test-m4-e2e.sh                  # evidence under var/e2e/m4-<timestamp>/
#   OUT=/tmp/m4 DB=memory-e2e scripts/test-m4-e2e.sh
#
# Needs `make db` running and `make build` first. The script applies schema/
# to the eval database itself (dropping the `USE NS ... DB main;` lines, which
# would otherwise aim the migrations at the daily database).
#
# What it covers, in order:
#   1. one turn states a convention -> /memo shows a candidate -> /adopt -> /mem pin
#   2. a fresh session answers the convention from memory
#   3. /mem edit rewrites it to the opposite -> a fresh session answers the new text,
#      and /mem show on the old row reports stale
#   4. /mem forget -> a fresh session cannot answer
#   5. /mem restore -> a fresh session answers again
#   6. a fresh session is told to use recall_memory -> the transcript shows the
#      tool call and the answer carries the memory id

set -u
cd "$(dirname "$0")/.."

BIN=${BIN:-./bin/silphium}
OUT=${OUT:-var/e2e/m4-$(date +%Y%m%d-%H%M%S)}
BIND=${BIND:-127.0.0.1:8000}
DB_USER=${DB_USER:-root}
DB_PASS=${DB_PASS:-root}
NS=${NS:-silphium}
DB=${DB:-memory-e2e}
TURN_WAIT=${TURN_WAIT:-300}   # seconds per model turn
MEMO_TRIES=${MEMO_TRIES:-15}  # /memo polls while background extraction runs

REPORT="$OUT/report.md"

[ -x "$BIN" ] || { echo "缺少 ${BIN}，先 make build" >&2; exit 1; }
SURREAL_BIN=${SURREAL_BIN:-$(scripts/install-surreal.sh 2>/dev/null)}
[ -x "$SURREAL_BIN" ] || { echo "找不到 surreal CLI" >&2; exit 1; }
mkdir -p "$OUT" var/tmp

# ------------------------------------------------------------------ helpers
strip_ansi() { sed $'s/\x1b\\[[0-9;]*m//g'; }

# answer_only drops the tool-call lines the terminal prints. A model that
# searched for 全角/半角 would otherwise look like it answered with them.
answer_only() { grep -v -e '^\[工具 ' -e '^你> $' || true; }

# sql runs statements against the eval database, one statement per line.
sql() {
	printf '%s\n' "$@" | (cd var/tmp && "$SURREAL_BIN" sql -e "ws://$BIND" -u "$DB_USER" -p "$DB_PASS" \
		--ns "$NS" --db "$DB" --hide-welcome 2>&1)
}

# apply_schema builds the eval database. The migrations open with
# `USE NS silphium DB main;`; that line would switch the connection back to the
# daily database, so it is dropped and --db selects the target instead.
apply_schema() {
	local f
	for f in schema/*.surql; do
		if ! sed '/^USE /d' "$f" | (cd var/tmp && "$SURREAL_BIN" sql -e "ws://$BIND" -u "$DB_USER" -p "$DB_PASS" \
			--ns "$NS" --db "$DB" --hide-welcome >/dev/null 2>&1); then
			echo "应用 $f 失败" >&2
			return 1
		fi
	done
	return 0
}

chat_prompts() { grep -o '你> ' "$LOG" 2>/dev/null | wc -l | tr -d ' '; }
dispatch_prompts() { grep -c '执行这次任务？' "$LOG" 2>/dev/null || true; }

# pump_dispatches refuses every exec_task approval the model asks for. This
# test is about memory, not dispatch: a model that decides to explore the repo
# would otherwise park the session on the approval prompt and eat the next
# scripted line as its answer.
pump_dispatches() {
	local n
	n=$(dispatch_prompts)
	while [ "$answered" -lt "$n" ]; do
		answered=$((answered + 1))
		printf 'n\n' >&3
	done
}

wait_prompts() { # wait until the transcript shows at least $1 prompts
	local want=$1 deadline=$((SECONDS + TURN_WAIT))
	while (( SECONDS < deadline )); do
		pump_dispatches
		if [ "$(chat_prompts)" -ge "$want" ]; then return 0; fi
		kill -0 "$PID" 2>/dev/null || return 1
		sleep 0.3
	done
	return 1
}

start_chat() { # start_chat <name>; transcript lands in $OUT/<name>.log
	local name=$1
	LOG="$OUT/$name.log"
	FIFO="$OUT/$name.fifo"
	: >"$LOG"
	rm -f "$FIFO"
	mkfifo "$FIFO"
	answered=0
	"$BIN" chat --new --endpoint "ws://$BIND" --user "$DB_USER" --pass "$DB_PASS" \
		--ns "$NS" --db "$DB" <"$FIFO" >"$LOG" 2>&1 &
	PID=$!
	exec 3>"$FIFO"
	wait_prompts 1
}

stop_chat() {
	printf '/exit\n' >&3
	exec 3>&-
	wait "$PID" 2>/dev/null
	STATUS=$?
}

mark() { MARK=$(wc -c <"$LOG" | tr -d ' '); }
since_mark() { tail -c "+$((MARK + 1))" "$LOG" 2>/dev/null; }

say() { # send one line and wait for the next prompt (the turn is over)
	local before
	before=$(chat_prompts)
	printf '%s\n' "$1" >&3
	if ! wait_prompts $((before + 1)); then
		echo "发送后等不到下一轮提示：$1" >&2
		strip_ansi <"$LOG" | tail -25 >&2
		return 1
	fi
	return 0
}

# ask runs a one-question session and leaves the reply in ANSWER.
# It must not run in a command substitution: it owns the fifo fd.
ask() { # ask <name> <question>
	local name=$1 question=$2
	ANSWER=""
	start_chat "$name" || return 1
	mark
	say "$question" || { stop_chat; return 1; }
	ANSWER=$(since_mark | strip_ansi | answer_only)
	stop_chat
	printf '%s\n' "$ANSWER" >"$OUT/$name.answer.txt"
}

fail=0
answered=0
check() { # check <description> <exit status>
	if [ "$2" = 0 ]; then echo "PASS  $1"; else echo "FAIL  $1"; fail=1; fi
}

QUESTION='我们项目约定中文文档用什么标点？只按你记得的项目约定回答；如果没有这条记忆，就回答「不记得」。'

# --------------------------------------------------------------- setup
echo "证据目录：$OUT"
echo "评测库：ws://$BIND ns=$NS db=$DB"
apply_schema || { echo "schema 应用失败" >&2; exit 1; }
sql 'DELETE memory;' 'DELETE turn;' 'DELETE session;' >/dev/null 2>&1

# ------------------------------------------- 1. ingest, adopt, pin
echo
echo "== 1. 对话沉淀 → /adopt → /mem pin =="
start_chat s1-ingest || { echo "FAIL  会话启动失败" >&2; exit 1; }
say "记住：中文文档统一用全角标点，代码块除外。" || { echo "FAIL  发送失败" >&2; exit 1; }

cand=1
for ((i = 1; i <= MEMO_TRIES; i++)); do
	mark
	say "/memo" || { cand=1; break; }
	if since_mark | grep -q '候选（'; then cand=0; break; fi
	sleep 2
done
check "对话结束后 /memo 出现候选" $cand

mark
say "/adopt 1" || { echo "FAIL  发送失败" >&2; exit 1; }
adopt_seg=$(since_mark)
printf '%s' "$adopt_seg" | grep -q '已入册'
check "/adopt 1 入册成功" $?
MID=$(printf '%s' "$adopt_seg" | sed -n 's/.*已入册 \(memory:[^。]*\)。.*/\1/p')
check "从 /adopt 输出拿到记忆 id（${MID:-空}）" $([ -n "$MID" ] && echo 0 || echo 1)

mark
say "/mem pin $MID" || { echo "FAIL  发送失败" >&2; exit 1; }
printf '%s' "$(since_mark)" | grep -q '已 pin'
check "/mem pin 生效" $?
stop_chat

# ------------------------------------------- 2. answer from memory
echo
echo "== 2. 新会话答出约定 =="
ask q1 "$QUESTION" || { echo "FAIL  提问会话失败" >&2; exit 1; }
printf '%s' "$ANSWER" | grep -q '全角'
check "新会话答出「全角」" $?

# ------------------------------------------- 3. edit
echo
echo "== 3. /mem edit → 新正文生效，旧行 stale =="
start_chat s2-edit || { echo "FAIL  会话启动失败" >&2; exit 1; }
mark
say "/mem edit $MID 中文文档统一用半角标点" || { echo "FAIL  发送失败" >&2; exit 1; }
edit_seg=$(since_mark)
printf '%s' "$edit_seg" | grep -q '已编辑'
check "/mem edit 成功" $?
NEWID=$(printf '%s' "$edit_seg" | sed -n 's/.*→ \(memory:[^。]*\)。.*/\1/p')
check "编辑返回新 id（${NEWID:-空}）" $([ -n "$NEWID" ] && echo 0 || echo 1)
stop_chat

ask q2 "$QUESTION" || { echo "FAIL  提问会话失败" >&2; exit 1; }
printf '%s' "$ANSWER" | grep -q '半角'
check "新会话答出改后的「半角」" $?
printf '%s' "$ANSWER" | grep -q '全角'
if [ $? = 0 ]; then echo "        （注：答案同时提到了「全角」）"; fi

start_chat s3-show || { echo "FAIL  会话启动失败" >&2; exit 1; }
mark
say "/mem show $MID" || { echo "FAIL  发送失败" >&2; exit 1; }
printf '%s' "$(since_mark)" | grep -q '状态: stale'
check "/mem show 旧行是 stale" $?
stop_chat

# ------------------------------------------- 4. forget
echo
echo "== 4. /mem forget → 答不出 =="
start_chat s4-forget || { echo "FAIL  会话启动失败" >&2; exit 1; }
mark
say "/mem forget $NEWID" || { echo "FAIL  发送失败" >&2; exit 1; }
printf '%s' "$(since_mark)" | grep -q '已软删'
check "/mem forget 成功" $?
stop_chat

ask q3 "$QUESTION" || { echo "FAIL  提问会话失败" >&2; exit 1; }
# "答不出" means the model reports not remembering. A bare keyword check is
# wrong here: a good answer narrates the search ("我查了全角/半角标点…") and
# would trip on its own explanation.
printf '%s' "$ANSWER" | grep -qE '不记得|没有找到|没有记录|没有关于|无法确认|没有这条'
check "软删后新会话答不出约定（模型说没记住）" $?

# ------------------------------------------- 5. restore
echo
echo "== 5. /mem restore → 又答出 =="
start_chat s5-restore || { echo "FAIL  会话启动失败" >&2; exit 1; }
mark
say "/mem restore $NEWID" || { echo "FAIL  发送失败" >&2; exit 1; }
printf '%s' "$(since_mark)" | grep -q '已恢复'
check "/mem restore 成功" $?
stop_chat

ask q4 "$QUESTION" || { echo "FAIL  提问会话失败" >&2; exit 1; }
printf '%s' "$ANSWER" | grep -q '半角'
check "恢复后新会话又答出「半角」" $?

# ------------------------------------------- 6. recall_memory tool
echo
echo "== 6. 模型主动调用 recall_memory =="
start_chat s6-tool || { echo "FAIL  会话启动失败" >&2; exit 1; }
mark
say '请先调用 recall_memory(query="标点") 工具检索已入册的记忆，再告诉我命中的记忆 id 和内容；不要只凭上下文直接回答。' ||
	{ echo "FAIL  发送失败" >&2; exit 1; }
tool_seg=$(since_mark)
printf '%s' "$tool_seg" | grep -q '工具 recall_memory'
check "transcript 出现 [工具 recall_memory ...] 调用行" $?
printf '%s' "$tool_seg" | grep -q 'memory:'
check "答案里带记忆 id（memory:…）" $?
stop_chat

# --------------------------------------------------------------- report
{
	echo "# M4 e2e 报告（记忆增删改查 + recall_memory）"
	echo
	echo "- 时间：$(date '+%Y-%m-%d %H:%M:%S %Z')"
	echo "- 代码：git $(git rev-parse --short HEAD)$(git diff --quiet || echo '（含未提交改动）')"
	echo "- 评测库：ws://$BIND ns=$NS db=$DB"
	echo "- 记忆 id：原 ${MID}，编辑后 ${NEWID}"
	echo
	echo "## 会话记录（已去掉颜色码）"
	for f in "$OUT"/s*.log "$OUT"/q*.log; do
		[ -f "$f" ] || continue
		echo
		echo "### $(basename "$f")"
		echo
		echo '```text'
		strip_ansi <"$f"
		echo '```'
	done
	echo
	echo "## 数据库 memory 表"
	echo
	echo '```json'
	sql 'SELECT id, scope, type, content, status, pinned, valid_until, deleted_at FROM memory ORDER BY created_at;' |
		sed 's/},{/},\n{/g'
	echo '```'
} >"$REPORT"

echo
if [ $fail = 0 ]; then
	echo "结果：全部通过。报告：$REPORT"
else
	echo "结果：有未通过项。报告：$REPORT"
fi
exit $fail
