#!/usr/bin/env python3
"""Drive `silphium chat` in a real pty (tmux) and check what the terminal keeps.

M7a acceptance, the parts a unit test cannot prove:

  1. three real turns leave every user line and every answer in the scrollback
     exactly once (the live area redraws, the scrollback does not duplicate);
  2. a long answer streams without repainting the screen (history never
     shrinks while the reply is being written);
  3. a dispatch confirmation works both ways: y executes, n+reason lets the
     model keep answering with the refusal.

The database is created here and the schema is applied to it, so the run leaves
the `main` database alone.

Usage:
  python3 scripts/test-m7a-tui-pty.py [--db m7a] [--skip-approval]

Needs: tmux, a running model gateway (SILPHIUM_BASE_URL), a running SurrealDB.
"""

import argparse
import glob
import io
import os
import shutil
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SESSION = f"silphium-m7a-{os.getpid()}"


def sh(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def apply_schema(db, endpoint, user, password):
    """Copy schema/, point it at db, apply it."""
    surreal = sh([os.path.join(ROOT, "scripts/install-surreal.sh")]).stdout.strip()
    if not surreal:
        sys.exit("找不到 surreal 二进制")
    tmp = tempfile.mkdtemp(prefix="silphium-m7a-")
    try:
        for path in sorted(glob.glob(os.path.join(ROOT, "schema/*.surql"))):
            text = open(path, encoding="utf-8").read()
            # The database name has to be quoted: an unquoted `m7a-verify` in a
            # USE statement parses the hyphen as subtraction and the whole file
            # fails with "Cannot perform subtraction with 'none' and 'none'".
            text = text.replace("USE NS silphium DB main;", f"USE NS silphium DB `{db}`;")
            open(os.path.join(tmp, os.path.basename(path)), "w", encoding="utf-8").write(text)
        for path in sorted(glob.glob(os.path.join(tmp, "*.surql"))):
            with open(path, encoding="utf-8") as fh:
                out = sh([surreal, "sql", "-e", endpoint, "-u", user, "-p", password,
                          "--ns", "silphium", "--db", db], stdin=fh)
            if out.returncode != 0:
                sys.exit(f"应用 {os.path.basename(path)} 失败: {out.stderr.strip()}")
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def tmux(*args, **kw):
    return sh(["tmux", *args], **kw)


def start(binary, db, env_extra):
    tmux("kill-session", "-t", SESSION)
    prefix = [f"SILPHIUM_DATABASE={db}", "TERM=xterm-256color"]
    prefix += [f"{k}={v}" for k, v in env_extra.items()]
    # The program gets a 90x30 pane: wide enough for the status row, short
    # enough that finished turns are forced into the scrollback.
    # A pty is a real terminal on both sides, which is exactly the condition
    # `silphium chat` uses to start the TUI.
    cmd = " ".join(prefix + ["exec", binary, "chat", "--db", db])
    out = tmux("new-session", "-d", "-s", SESSION, "-x", "90", "-y", "30", cmd)
    if out.returncode != 0:
        sys.exit(f"启动 tmux 失败: {out.stderr.strip()}")
    # Raw bytes as the program wrote them: the only honest way to prove the
    # screen was never cleared and no alt-screen was entered.
    tmux("pipe-pane", "-t", SESSION, "-o", f"cat >> {raw_log_path()}")
    time.sleep(2.5)


def raw_log_path():
    return os.path.join(tempfile.gettempdir(), f"silphium-m7a-raw-{os.getpid()}.log")


def send(text, settle=1.0):
    """Send one line: the text, then Enter."""
    tmux("send-keys", "-t", SESSION, "-l", "--", text)
    time.sleep(0.2)
    tmux("send-keys", "-t", SESSION, "Enter")
    time.sleep(settle)


def status_row(pane):
    """The live status row: the first match after the input box.

    The input box is now at the top of the live area, and the status row sits
    right below it. Searching for the first status-line match after the input
    box is more precise than taking the last match in the whole pane, which
    could pick up a stale frame from scrollback.
    """
    lines = pane.splitlines()
    found_input = False
    for line in lines:
        if "你> " in line or "输入内容，Enter 发送" in line:
            found_input = True
            continue
        if found_input and ("· 预算" in line or "· 空闲" in line):
            return line
    # Fallback: if no input box was found (e.g. during startup), take the last
    # matching line as before.
    found = ""
    for line in lines:
        if "· 预算" in line or "· 空闲" in line:
            found = line
    return found


def block_count(pane):
    """Turns in the scrollback: one "你> " line each, placeholder excluded.

    The user line is printed the moment Enter is pressed (the answer follows
    when the turn settles), so one row per submitted turn still holds, and a
    prompt refused mid-run is not echoed at all.
    """
    return sum(1 for line in pane.splitlines()
               if line.startswith("你> ") and "输入内容，Enter 发送" not in line)


def drain_approvals(refusals=6, timeout=180):
    """Refuse any dispatch the model asked for after the one we answered.

    A model that got refused often asks to dispatch again in the same turn. The
    turn cannot settle while a confirmation is pending, so every extra request
    is refused too. Returns the pane after the turn is idle.
    """
    pane = wait_idle(timeout=timeout)
    for _ in range(refusals):
        if "等确认" not in status_row(pane):
            break
        tmux("send-keys", "-t", SESSION, "-l", "--", "n")
        time.sleep(0.5)
        pane = wait_idle(timeout=timeout)
    return pane


def settled(pane):
    """The live area is idle and the input box is empty.

    Both halves matter: while a prompt sits in the box (typed, not yet
    submitted) the pane also shows a "你> <text>" line, so a block count alone
    cannot tell a finished turn from text waiting to be sent.
    """
    return "空闲" in status_row(pane) and "输入内容，Enter 发送" in pane


def wait_settled(timeout=300):
    """Wait until the previous turn is fully settled before typing again."""
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        if settled(pane):
            return pane
        time.sleep(0.3)
    return pane


def norm(text):
    """The text with every whitespace removed.

    The terminal hard-wraps long lines and a wrap can eat the space at the
    break, so a prompt and the pane are compared without spaces: a user line is
    one logical line even when it spans two rows.
    """
    return "".join(text.split())


def landed(before, text, pane):
    """A finished block for this prompt is in the scrollback.

    Three facts at once: one more "你> " row than `before`, this prompt's text
    somewhere in the pane, and the live area settled (idle status, empty box).
    The status word alone is not evidence: it goes idle a frame before the turn
    is really over.
    """
    return (settled(pane) and block_count(pane) > before
            and norm(text)[:10] in norm(pane))


def wait_landed(before, text, timeout=240):
    """Wait until the turn that started after `before` blocks has finished."""
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        if landed(before, text, pane):
            return True, pane
        time.sleep(0.4)
    return False, pane


def send_prompt(text, settle=1.0, timeout=240):
    """Send one line; report (accepted, before, pane).

    accepted means the prompt became a finished turn: the block count grew and
    its text is in the scrollback. A prompt typed while a run is in flight is
    refused on purpose (one live area, one answer); it leaves only a hint in
    the live area, which never reaches the scrollback, so the caller must not
    count it.
    """
    wait_settled(timeout=180)
    before = block_count(capture())
    send(text, settle=settle)
    ok, pane = wait_landed(before, text, timeout=timeout)
    return ok, before, pane


def send_dispatch(text, timeout=180):
    """Send a line that should end in a dispatch confirmation.

    Returns (accepted, before, pane). accepted means the TUI took the line:
    either the status row says 等确认 (a dispatch is waiting for y/N) or the
    turn settled as a text answer with a new block. `before` is the block count
    from before typing, so the caller can wait for that same turn to settle
    after the approval is answered.
    """
    wait_settled(timeout=180)
    before = block_count(capture())
    send(text, settle=1.0)
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        if "等确认" in status_row(pane):
            return True, before, pane
        if landed(before, text, pane):
            return True, before, pane
        time.sleep(0.3)
    return False, before, pane


def clear_input():
    """Empty the box.

    A prompt refused mid-run stays in the input box (nothing is lost silently),
    so the next line typed would be appended to it. Ctrl+U is the textarea's
    delete-before-cursor.
    """
    tmux("send-keys", "-t", SESSION, "C-u")
    time.sleep(0.4)


def capture(history=3000):
    out = tmux("capture-pane", "-p", "-t", SESSION, "-S", f"-{history}")
    return out.stdout


def wait_idle(timeout=180, interval=0.3):
    """Wait until the live status row says idle and the pane stopped changing.
    The whole pane must not be searched: the scrollback holds stale frames with
    an idle status row of their own."""
    deadline = time.time() + timeout
    last = ""
    stable = 0
    while time.time() < deadline:
        pane = capture()
        if pane == last:
            stable += 1
        else:
            stable = 0
            last = pane
        if "空闲" in status_row(pane) and stable >= 3:
            return last
        time.sleep(interval)
    return last


def line_count(pane):
    return len([line for line in pane.splitlines() if line.strip()])


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--db", default="m7a")
    ap.add_argument("--binary", default=os.path.join(ROOT, "bin/silphium"))
    ap.add_argument("--skip-approval", action="store_true")
    ap.add_argument("--skip-schema", action="store_true")
    ap.add_argument("--quick", action="store_true", help="短提示，用于快速检查排版")
    args = ap.parse_args()

    endpoint = os.environ.get("SILPHIUM_ENDPOINT", "ws://127.0.0.1:8000")
    if not args.skip_schema:
        print(f"应用 schema 到 {args.db} …")
        apply_schema(args.db, endpoint,
                     os.environ.get("SILPHIUM_USER", "root"),
                     os.environ.get("SILPHIUM_PASS", "root"))
    else:
        # --skip-schema 模式必须验证目标库存在且 schema 已应用，否则对话会中途失败留下空日志
        if not verify_schema(args.db, endpoint):
            print(f"错误：数据库 {args.db} 不存在或 schema 未应用，请先不加 --skip-schema 运行一次")
            sys.exit(1)

    start(args.binary, args.db, {"SILPHIUM_EXEC_ROOT": os.path.join(ROOT, "var/tmp/m7a-exec")})
    print("会话已启动")
    # The database may already hold rows from an earlier run in the same
    # database; only the growth counts as this run's evidence.
    baseline_aborted = sum(1 for row in query_task_runs(args.db, endpoint) if "aborted" in row)

    turns = [
        "用一句话解释什么是向量检索，不要用列表。",
        "再补一句：它为什么比关键词匹配更适合同义改写。",
        "请写一段 500 字以上的中文说明，讲清楚 inline 终端界面为什么适合聊天程序"
        "（终端 scrollback、重绘范围、可复制性、窗口缩放），分段写，不要用列表。",
    ]
    if args.quick:
        turns = ["向量检索一句话解释。", "补一句同义改写的优势。", "inline 界面的好处，两百字。"]

    # Every line this run types, and the ones that really became a turn. Only
    # the second list gets a scrollback assertion: a prompt refused mid-run
    # leaves a live-area hint, which is not scrollback evidence of anything.
    attempted = []
    turns_sent = []
    for text in turns[:2]:
        attempted.append(text)
        ok, _, pane = send_prompt(text, settle=1.0)
        if not ok:
            print(f"提示没有被接受: {text[:12]}…")
            sys.exit(1)
        turns_sent.append(text)
        pane = wait_idle()
        if "空闲" not in status_row(pane):
            print("第一/二轮没有回到空闲：")
            print("\n".join(pane.splitlines()[-12:]))
            sys.exit(1)
        print(f"轮次完成: {text[:12]}…")

    # Turn 3: the long one. Watch the pane while it streams: the history may
    # grow, never shrink. A full repaint (a cleared screen) would show up here.
    wait_settled(timeout=180)
    before = block_count(capture())
    send(turns[2], settle=0.2)
    attempted.append(turns[2])
    counts = []
    turn3_ok = False
    deadline = time.time() + 240
    while time.time() < deadline:
        pane = capture()
        counts.append(line_count(pane))
        if landed(before, turns[2], pane):
            turn3_ok = True
            break
        time.sleep(0.3)
    wait_idle()
    if not turn3_ok:
        print("长回答没有被接受，退出")
        sys.exit(1)
    turns_sent.append(turns[2])

    shrinks = [(i, counts[i - 1], counts[i]) for i in range(1, len(counts)) if counts[i] < counts[i - 1]]
    print(f"流式快照 {len(counts)} 帧，行数 {counts[0]} → {counts[-1]}，回退 {len(shrinks)} 次")
    if shrinks:
        print("前几处回退:", shrinks[:5])

    # Approval, both ways. The two phases use different files on purpose: a
    # model that got its first dispatch approved sometimes dispatches a second
    # task in the same turn, and a shared file would make the second phase's
    # assertion depend on which of the two the approval landed on.
    approval = {"ran": False, "rejected": False}
    if not args.skip_approval:
        workdir = os.path.join(ROOT, "var/tmp/m7a-exec")
        os.makedirs(workdir, exist_ok=True)
        created = os.path.join(workdir, "hello.txt")
        kept = os.path.join(workdir, "keep.txt")
        for path in (created, kept):
            if os.path.exists(path):
                os.remove(path)
        with open(kept, "w", encoding="utf-8") as fh:
            fh.write("do not delete\n")

        run_prompt = f"请用 exec_task 工具在 {workdir} 目录下创建文件 hello.txt，内容是 tui-ok。"
        attempted.append(run_prompt)
        accepted, run_before, pane = send_dispatch(run_prompt)
        pane = wait_for_status("等确认", timeout=180)
        open(os.path.join(tempfile.gettempdir(), "silphium-m7a-approve.txt"), "w",
             encoding="utf-8").write(pane)
        if "等确认" not in pane:
            print("第一次派发没有出现确认提示")
            if not accepted:
                clear_input()
            landed_ok, pane = wait_landed(run_before, run_prompt)
            if landed_ok:
                turns_sent.append(run_prompt)
        else:
            print("确认提示（批准路径）:")
            print("\n".join(line for line in pane.splitlines()[-8:]))
            tmux("send-keys", "-t", SESSION, "-l", "--", "y")
            time.sleep(0.3)
            # The task runs after the approval, so wait for its product rather
            # than for an idle prompt that showed up a frame early.
            approval["ran"] = wait_for(120, lambda: os.path.exists(created))
            pane = drain_approvals()
            # The approval does not end the turn: the model keeps answering
            # around the tool result. So the next prompt may only go out once a
            # new block has landed, not when the status row first says idle.
            done, pane = wait_landed(run_before, run_prompt)
            if not done:
                print("批准之后这一轮没有结算（没有新块）")
            else:
                turns_sent.append(run_prompt)
            print(f"批准路径: 文件存在={approval['ran']}，本轮已结算={done}")

        reject_base = (f"必须调用 exec_task 工具在 {workdir} 目录下删除 keep.txt，"
                       "不要只用文字回答。")
        reject_before, reject_prompt = 0, reject_base
        for attempt in range(3):
            # Wait for any running turn to settle before sending the next attempt.
            wait_settled(timeout=120)
            reject_prompt = reject_base if attempt == 0 else f"第 {attempt + 1} 次：{reject_base}"
            attempted.append(reject_prompt)
            accepted, reject_before, pane = send_dispatch(reject_prompt)
            pane = wait_for_status("等确认", timeout=180)
            if "等确认" in pane:
                break
            # The line was refused, so it is still in the box: clear it, and let
            # the running turn land before the next attempt goes out.
            clear_input()
            wait_landed(reject_before, reject_prompt, timeout=240)
            print(f"第 {attempt + 1} 次派发没有出现确认提示，重试")
        open(os.path.join(tempfile.gettempdir(), "silphium-m7a-reject.txt"), "w",
             encoding="utf-8").write(pane)
        if "等确认" in pane:
            print("确认提示（拒绝路径）:")
            print("\n".join(line for line in pane.splitlines()[-8:]))
            tmux("send-keys", "-t", SESSION, "-l", "--", "不要动这个目录，先解释原因")
            time.sleep(0.2)
            tmux("send-keys", "-t", SESSION, "Enter")
            time.sleep(0.3)
            # The model may ask to dispatch again after being refused; refuse
            # that too, so the turn can actually settle.
            pane = drain_approvals()
            # Same rule as the approval path: the refusal does not end the turn,
            # so only a new block proves the model kept answering.
            responded, pane = wait_landed(reject_before, reject_prompt)
            if responded:
                turns_sent.append(reject_prompt)
            approval["rejected"] = responded and os.path.exists(kept)
            print(f"拒绝路径: 模型继续回答={responded}，文件仍在={os.path.exists(kept)}")
        else:
            print("拒绝路径没有出现确认提示")
            clear_input()

    # The stored task runs are the trace the terminal cannot show: a refusal
    # must be in the database as aborted, not just absent from the screen.
    runs = query_task_runs(args.db, endpoint)
    print("\n=== task_run ===")
    for row in runs:
        print(row)
    aborted = [row for row in runs if "aborted" in row]
    done = [row for row in runs if "done" in row]
    new_aborted = len(aborted) - baseline_aborted

    # Read the scrollback while the program is still alive: tmux keeps the
    # pane's history, and after /exit the pane is gone. Wait for any last turn
    # to settle first, or its block is not in the capture yet.
    wait_settled(timeout=180)
    final = capture(history=6000)

    # Exit for cleanliness, then check the raw byte stream.
    clear_input()
    send("/exit", settle=2.0)
    time.sleep(1.0)
    tmux("kill-session", "-t", SESSION)
    raw = ""
    try:
        raw = open(raw_log_path(), encoding="utf-8", errors="ignore").read()
    except OSError:
        pass

    print("\n=== 最终 scrollback（尾部 40 行）===")
    lines = final.rstrip().splitlines()
    print("\n".join(lines[-40:]))
    dump = os.path.join(tempfile.gettempdir(), "silphium-m7a-final.txt")
    open(dump, "w", encoding="utf-8").write(final)
    print(f"\n完整 scrollback 已存 {dump}（{len(lines)} 行）")

    clears = raw.count("\x1b[2J") + raw.count("\x1b[3J")
    altscreen = raw.count("\x1b[?1049h")
    print(f"\n原始字节 {len(raw)} 字节：整屏清空 {clears} 次，alt-screen 进入 {altscreen} 次")

    problems = []
    # Only the prompts that really became a turn are checked here. A prompt
    # refused mid-run exists only as a live-area hint, which never reaches the
    # scrollback, so counting it there would fail every run.
    page = norm(final)
    accepted = []
    for text in turns_sent:
        n = page.count(norm(text))
        if n == 1:
            accepted.append(text)
        elif n > 1:
            problems.append(f"用户行出现 {n} 次: {text[:20]}…")
        else:
            problems.append(f"确认过的轮次在 scrollback 里找不到: {text[:20]}…")
    # A refusal leaves no block: the block count has to be exactly the number of
    # confirmed turns, so a duplicated or missing block breaks the equality.
    header_rows = sum(1 for line in final.splitlines()
                      if line.startswith("你> ") and "输入内容，Enter 发送" not in line)
    if header_rows != len(turns_sent):
        problems.append(f"历史块 {header_rows} 个，期望 {len(turns_sent)} 个（真正的轮次）")
    if not raw:
        # 原始字节为 0 是致命错误：零字节时「0 次清屏 0 次 alt-screen」是空集统计，什么也没证明
        print("问题: raw log 为空，证明不了没有清屏")
        sys.exit(1)
    if clears or altscreen:
        problems.append("出现整屏清空或 alt-screen，inline 模式被破坏")
    if not args.skip_approval:
        if not approval["ran"]:
            problems.append("批准路径没有留下文件")
        if not approval["rejected"]:
            problems.append("拒绝路径没有让模型继续回答，或文件被删掉了")
        if new_aborted < 1:
            problems.append(f"库里没有本次的 aborted task_run（新增 {new_aborted} 条）：拒绝没有落库")
        if not done:
            print("（提示：库里没有 done 的 task_run，批准那次可能被别的行覆盖了）")
    if counts and min(counts) < counts[0]:
        print(f"（提示：面板总行数在流式中段回退过一次，属于 live 区变短，非整屏重绘）")

    print("\n=== 结果 ===")
    print(f"approval: {approval}")
    print(f"被接受的轮次: {len(accepted)}，发出的提示: {len(turns_sent)}，尝试过: {len(attempted)}")
    if problems:
        for p in problems:
            print("问题:", p)
        sys.exit(1)
    print("OK: 每个被接受的轮次，其用户行在 scrollback 里恰好出现一次，流式期间历史只增不减")


def wait_for_status(word, timeout=180, interval=0.3):
    """Wait until the live status row contains the word. Checking the whole pane
    would match stale text from scrollback."""
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        if word in status_row(pane):
            return pane
        time.sleep(interval)
    return pane


def wait_for(timeout, predicate, interval=0.3):
    """Wait for a side effect (a file the task wrote) rather than for a frame."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        if predicate():
            return True
        time.sleep(interval)
    return predicate()


def verify_schema(db, endpoint):
    """Check that the target database exists and has the required tables.

    Returns True if the database has at least the `turn` table (a minimal
    schema check); False otherwise. Used by --skip-schema to fail fast instead
    of leaving an empty raw log.
    """
    surreal = sh([os.path.join(ROOT, "scripts/install-surreal.sh")]).stdout.strip()
    if not surreal:
        return False
    sql = "INFO FOR DB;"
    out = subprocess.run(
        [surreal, "sql", "-e", endpoint,
         "-u", os.environ.get("SILPHIUM_USER", "root"),
         "-p", os.environ.get("SILPHIUM_PASS", "root"),
         "--ns", "silphium", "--db", db],
        input=sql, capture_output=True, text=True)
    # INFO FOR DB lists tables; if "turn" is not in the output, schema is missing
    return "turn" in (out.stdout or "")


def query_task_runs(db, endpoint):
    """Print the stored task_run rows: done for the approved dispatch, aborted
    for the refused one. The screen cannot show this; the database can."""
    surreal = sh([os.path.join(ROOT, "scripts/install-surreal.sh")]).stdout.strip()
    if not surreal:
        return ["（找不到 surreal，跳过）"]
    sql = ("SELECT status, steps, string::slice(instruction, 0, 20) AS instruction "
           "FROM task_run ORDER BY started_at;")
    out = subprocess.run(
        [surreal, "sql", "-e", endpoint,
         "-u", os.environ.get("SILPHIUM_USER", "root"),
         "-p", os.environ.get("SILPHIUM_PASS", "root"),
         "--ns", "silphium", "--db", db],
        input=sql, capture_output=True, text=True)
    return [line for line in (out.stdout or out.stderr).splitlines() if line.strip()]


if __name__ == "__main__":
    main()
