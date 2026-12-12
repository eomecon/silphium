#!/bin/bash
# M3 end-to-end test: a throwaway git repo, one chat turn that asks silphium to
# add a line to its README, with the terminal approving and refusing commands.
#
# It runs the real binary against the real gateway and database, so it needs
# `make db`, `make schema` and `make build` first. Nothing is interactive: the
# script feeds stdin through a fifo and answers each confirm prompt as it
# appears, so the run also covers piped input.
#
#   scripts/test-m3-e2e.sh              # evidence under var/e2e/<timestamp>/
#   OUT=/tmp/m3 scripts/test-m3-e2e.sh  # choose the evidence directory
#
# What the "user" answers: commands are approved until two have been approved,
# then the next one is refused, and everything after the refusal is approved
# again. A command that writes is refused as soon as it appears, so the
# refusal lands on the edit rather than on the completion marker. That is the
# M3 acceptance: confirmations, one refusal, and the model has to change
# approach instead of the whole turn being wasted.

set -u
cd "$(dirname "$0")/.."

BIN=${BIN:-./bin/silphium}
OUT=${OUT:-var/e2e/$(date +%Y%m%d-%H%M%S)}
BIND=${BIND:-127.0.0.1:8000}
DB_USER=${DB_USER:-root}
DB_PASS=${DB_PASS:-root}
NS=${NS:-silphium}
DB=${DB:-main}
MAX_WAIT=${MAX_WAIT:-900} # seconds to let the model finish

REPO="$PWD/$OUT/repo"
LOG="$OUT/transcript.log"
DRIVER="$OUT/driver.log"
REPORT="$OUT/report.md"

[ -x "$BIN" ] || { echo "缺少 ${BIN}，先 make build" >&2; exit 1; }
SURREAL_BIN=${SURREAL_BIN:-$(scripts/install-surreal.sh 2>/dev/null)}
[ -x "$SURREAL_BIN" ] || { echo "找不到 surreal CLI" >&2; exit 1; }
mkdir -p "$OUT" var/tmp

# ---------------------------------------------------------------- setup repo
git init -q "$REPO"
git -C "$REPO" config user.email "test@example.com"
git -C "$REPO" config user.name "Test User"
cat > "$REPO/README.md" <<'EOF'
# Test Project

A simple test project.
EOF
git -C "$REPO" add README.md
git -C "$REPO" commit -q -m "Initial commit"

# ------------------------------------------------------------------- helpers
strip_ansi() { sed $'s/\x1b\\[[0-9;]*m//g'; }

# sql runs one statement the way `make schema` does: surreal sql reads its
# statements from stdin, so the query is piped in and never taken from the
# script's own input.
sql() {
	printf '%s\n' "$1" | (cd var/tmp && "$SURREAL_BIN" sql -e "ws://$BIND" -u "$DB_USER" -p "$DB_PASS" \
		--ns "$NS" --db "$DB" --json --hide-welcome 2>&1)
}

# How many confirm prompts / chat prompts the transcript shows so far.
confirm_prompts() { grep -c '执行？\[y/N/理由\] ' "$LOG" 2>/dev/null || true; }
chat_prompts() { grep -o '你> ' "$LOG" 2>/dev/null | wc -l | tr -d ' '; }

# A command that changes anything.
WRITE_RE='>>|>|sed[[:space:]]+-i|tee|cp[[:space:]]|mv[[:space:]]|rm[[:space:]]|touch|mkdir|git[[:space:]]+(add|commit|push)|python|perl|patch|<<'
REASON='这条不要执行，换一种方式完成'
confirmed=0
refused=0

# decide sets REPLY: y to approve, or the reason for a refusal. It must not run
# in a command substitution, or the counters it changes would be lost.
decide() {
	local cmd=$1
	if (( refused )); then
		REPLY=y
	elif (( confirmed >= 2 )) || [[ $cmd =~ $WRITE_RE ]]; then
		refused=1
		REPLY=$REASON
	else
		confirmed=$((confirmed + 1))
		REPLY=y
	fi
}

# ----------------------------------------------------------------- the run
FIFO="$OUT/stdin.fifo"
mkfifo "$FIFO"
: >"$DRIVER"
echo "证据目录：$OUT"
SILPHIUM_EXEC_ROOT="$REPO" "$BIN" chat --new <"$FIFO" >"$LOG" 2>&1 &
pid=$!
exec 3>"$FIFO" # opened after the start, so the child does not inherit it

ask="在 $REPO/README.md 的末尾加一行 Built with silphium，只改这一处，不要 git commit。"
sent=0
exited=0
answered=0
deadline=$((SECONDS + MAX_WAIT))
while (( SECONDS < deadline )); do
	# Answer every confirm prompt that is waiting.
	while (( answered < $(confirm_prompts) )); do
		answered=$((answered + 1))
		cmd=$(sed -n 's/^执行？\[y\/N\/理由\] //p' "$LOG" | sed -n "${answered}p")
		decide "$cmd"
		answer=$REPLY
		if [ "$answer" = y ]; then note=确认; else note=拒绝; fi
		echo "确认框 #${answered} ${note}：${cmd}" | tee -a "$DRIVER"
		printf '%s\n' "$answer" >&3
	done

	# The first chat prompt means the session is ready for the request; the
	# second one means the turn is over.
	if (( sent == 0 )) && (( $(chat_prompts) >= 1 )); then
		printf '%s\n' "$ask" >&3
		sent=1
		echo "已发送：$ask" | tee -a "$DRIVER"
	elif (( sent )) && (( $(chat_prompts) >= 2 )); then
		printf '/exit\n' >&3
		exited=1
		break
	fi
	kill -0 "$pid" 2>/dev/null || break
	sleep 0.3
done
exec 3>&-
wait "$pid"; status=$?

# ------------------------------------------------------------------ results
session=$(sed -n 's/^新会话 //p' "$LOG" | head -1)
run_query="SELECT id, instruction, workdir, status, steps, started_at, finished_at FROM task_run WHERE session = $session ORDER BY started_at;"
event_query="SELECT run, seq, type, payload FROM run_event WHERE run INSIDE (SELECT VALUE string::concat('task_run:', record::id(id)) FROM task_run WHERE session = $session) ORDER BY run, seq;"
runs=$(sql "$run_query" | tr -d '\n')
events=$(sql "$event_query" | tr -d '\n')
# The check reads the rows without their payload, so each row is small enough
# to tokenize: "<run> <seq> <type>".
check_events=$(sql "SELECT run, seq, type FROM run_event WHERE run INSIDE (SELECT VALUE string::concat('task_run:', record::id(id)) FROM task_run WHERE session = $session) ORDER BY run, seq;" | tr -d '\n')

{
	echo "# M3 e2e 报告"
	echo
	echo "- 时间：$(date '+%Y-%m-%d %H:%M:%S %Z')"
	echo "- 代码：git $(git rev-parse --short HEAD)$(git diff --quiet || echo '（含未提交改动）')"
	echo "- 模型：$(sed -n 's/^模型: //p' "$LOG" | head -1)"
	echo "- 会话：$session"
	echo "- 退出码：${status}；驱动循环：$([ $exited = 1 ] && echo 正常结束 || echo 超时或进程提前退出)"
	echo
	echo "## 1. 命令序列"
	echo
	echo '```sh'
	echo "SILPHIUM_EXEC_ROOT=$REPO ./bin/silphium chat --new < $FIFO"
	cat "$DRIVER"
	echo '```'
	echo
	echo "## 2. 对话记录（已去掉颜色码）"
	echo
	echo '```text'
	strip_ansi <"$LOG"
	echo '```'
	echo
	echo "## 3. README"
	echo
	echo '```diff'
	git -C "$REPO" diff
	echo '```'
	echo
	echo '```'
	git -C "$REPO" log --oneline
	git -C "$REPO" status --short
	echo '```'
	echo
	echo "## 4. 数据库"
	echo
	echo "### task_run"
	echo
	echo '```sql'
	echo "$run_query"
	echo '```'
	echo
	echo '```json'
	echo "$runs" | sed 's/\},{/},\n{/g'
	echo
	echo '```'
	echo
	echo "### run_event"
	echo
	echo '```sql'
	echo "$event_query"
	echo '```'
	echo
	echo '```json'
	echo "$events" | sed 's/\},{/},\n{/g'
	echo
	echo '```'
} >"$REPORT"

# --------------------------------------------------------------- assertions
fail=0
check() { # check <description> <exit status>
	if [ "$2" = 0 ]; then echo "PASS  $1"; else echo "FAIL  $1"; fail=1; fi
}

grep -q 'Built with silphium' "$REPO/README.md"; check "README 被改（含 Built with silphium）" $?
[ "$(grep -c 'Built with silphium' "$REPO/README.md")" = 1 ]; check "README 里这一行只出现一次" $?
[ $refused = 1 ]; check "驱动拒绝了一次命令" $?
[ "$confirmed" -ge 1 ] && [ "$confirmed" -le 2 ]; check "驱动在拒绝前确认了 1-2 条命令（实际 ${confirmed}）" $?
[ "$sent" = 1 ] && [ "$exited" = 1 ]; check "对话正常走完并退出" $?

n_runs=$(echo "$runs" | grep -o '"id":"task_run:' | wc -l | tr -d ' ')
n_done=$(echo "$runs" | grep -o '"status":"done"' | wc -l | tr -d ' ')
n_aborted=$(echo "$runs" | grep -o '"status":"aborted"' | wc -l | tr -d ' ')
n_finished=$(echo "$runs" | grep -o '"finished_at":' | wc -l | tr -d ' ')
[ "$n_runs" -ge 1 ] && [ "$n_finished" = "$n_runs" ]; check "task_run 都有终态（${n_runs} 条，均有 finished_at）" $?
[ "$n_done" -ge 1 ]; check "有 done 的 task_run（done=$n_done aborted=${n_aborted}，共 ${n_runs}）" $?
[ "$n_aborted" -ge 1 ]; check "拒绝留下了一个 aborted 的 task_run" $?

# One token per row: "<run> <seq> <type>".
echo "$check_events" | grep -o '"run":"[^"]*","seq":[0-9]*,"type":"[^"]*"' |
	sed 's/"run":"//; s/","seq":/ /; s/,"type":"/ /; s/"$//' |
	awk '{ if ($1 != prev) { prev = $1; expect = 1 }
	       if ($2 != expect) bad = 1; expect++
	       if ($3 == "tool.call") calls++; if ($3 == "tool.result") results++ }
	     END { exit !(bad == 0 && calls > 0 && results > 0) }'
check "run_event 每个 run 的 seq 从 1 连续，且有 tool.call 与 tool.result" $?

echo
if [ $fail = 0 ]; then echo "结果：全部通过。报告：$REPORT"; else echo "结果：有未通过项。报告：$REPORT"; fi
exit $fail
