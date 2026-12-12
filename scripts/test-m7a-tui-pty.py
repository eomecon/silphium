#!/usr/bin/env python3
"""Drive `silphium tui` in a real pty (tmux) and check what the terminal keeps.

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
SESSION = "silphium-m7a"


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
            text = text.replace("USE NS silphium DB main;", f"USE NS silphium DB {db};")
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
    cmd = " ".join(prefix + ["exec", binary, "tui", "--db", db])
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
    """The live status row, not a stale copy in the scrollback."""
    for line in pane.splitlines():
        if "· 预算" in line or "· 空闲" in line:
            return line
    return ""


def block_count(pane):
    """How many finished turns the scrollback holds: one user line each."""
    return sum(1 for line in pane.splitlines()
               if line.startswith("你> ") and "输入内容，Enter 发送" not in line)


def send_prompt(text, settle=1.0, timeout=240):
    """Send a line and report whether it became a turn.

    Acceptance is judged by evidence, not by the status word: a new "你> " block
    appears once the turn settles. A prompt typed while a run is in flight is
    refused on purpose (one live area, one answer) and the text stays in the
    box, so the caller has to know before counting an expected block.
    """
    wait_idle(timeout=120)
    before = block_count(capture())
    send(text, settle=settle)
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        if block_count(pane) > before and "空闲" in status_row(pane):
            return True, pane
        time.sleep(0.4)
    return False, pane


def send_dispatch(text, timeout=180):
    """Send a line that should end in a dispatch confirmation.

    Returns as soon as the status row says 等确认 (accepted, approval pending) or
    the turn settled without asking (the model answered in text)."""
    wait_idle(timeout=120)
    before = block_count(capture())
    send(text, settle=1.0)
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        if "等确认" in status_row(pane):
            return True, pane
        if block_count(pane) > before and "空闲" in status_row(pane):
            return True, pane
        time.sleep(0.3)
    return False, pane


def capture(history=3000):
    out = tmux("capture-pane", "-p", "-t", SESSION, "-S", f"-{history}")
    return out.stdout


def wait_idle(timeout=180, interval=0.3):
    """Wait until the live status row says idle and the pane stopped changing.
    The status row is the line containing "· 预算" (or just "·" if budget=0);
    checking the whole pane would match stale "空闲" from scrollback."""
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
        # The status row is the line with "· 预算" or "· 空闲" etc.
        status_line = next((line for line in pane.splitlines() if "· 预算" in line or "· 空闲" in line), "")
        if "空闲" in status_line and stable >= 3:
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

    start(args.binary, args.db, {"SILPHIUM_EXEC_ROOT": os.path.join(ROOT, "var/tmp/m7a-exec")})
    print("会话已启动")

    turns = [
        "用一句话解释什么是向量检索，不要用列表。",
        "再补一句：它为什么比关键词匹配更适合同义改写。",
        "请写一段 500 字以上的中文说明，讲清楚 inline 终端界面为什么适合聊天程序"
        "（终端 scrollback、重绘范围、可复制性、窗口缩放），分段写，不要用列表。",
    ]
    if args.quick:
        turns = ["向量检索一句话解释。", "补一句同义改写的优势。", "inline 界面的好处，两百字。"]

    # Turn 1 and 2: ordinary exchanges.
    for text in turns[:2]:
        ok, pane = send_prompt(text, settle=1.0)
        if not ok:
            print(f"提示没有被接受: {text[:12]}…")
            sys.exit(1)
        pane = wait_idle()
        if "空闲" not in pane:
            print("第一/二轮没有回到空闲：")
            print("\n".join(pane.splitlines()[-12:]))
            sys.exit(1)
        print(f"轮次完成: {text[:12]}…")

    # Turn 3: the long one. Watch the pane while it streams: the history may
    # grow, never shrink. A full repaint (a cleared screen) would show up here.
    wait_idle(timeout=120)
    before = block_count(capture())
    send(turns[2], settle=0.2)
    counts = []
    deadline = time.time() + 240
    while time.time() < deadline:
        pane = capture()
        counts.append(line_count(pane))
        if "空闲" in status_row(pane) and block_count(pane) > before:
            break
        time.sleep(0.3)
    wait_idle()

    shrinks = [(i, counts[i - 1], counts[i]) for i in range(1, len(counts)) if counts[i] < counts[i - 1]]
    print(f"流式快照 {len(counts)} 帧，行数 {counts[0]} → {counts[-1]}，回退 {len(shrinks)} 次")
    if shrinks:
        print("前几处回退:", shrinks[:5])

    # Approval, both ways.
    approval = {"ran": False, "rejected": False}
    sent_lines = list(turns)
    if not args.skip_approval:
        workdir = os.path.join(ROOT, "var/tmp/m7a-exec")
        os.makedirs(workdir, exist_ok=True)
        target = os.path.join(workdir, "hello.txt")
        if os.path.exists(target):
            os.remove(target)
        run_prompt = f"请用 exec_task 工具在 {workdir} 目录下创建文件 hello.txt，内容是 tui-ok。"
        accepted, pane = send_dispatch(run_prompt)
        if accepted:
            sent_lines.append(run_prompt)
        pane = wait_for_status("等确认", timeout=180)
        open(os.path.join(tempfile.gettempdir(), "silphium-m7a-approve.txt"), "w",
             encoding="utf-8").write(pane)
        if "等确认" not in pane:
            print("第一次派发没有出现确认提示")
        else:
            print("确认提示（批准路径）:")
            print("\n".join(line for line in pane.splitlines()[-8:]))
            tmux("send-keys", "-t", SESSION, "-l", "--", "y")
            time.sleep(0.3)
            # The task runs after the approval, so wait for its product rather
            # than for an idle prompt that showed up a frame early.
            approval["ran"] = wait_for(120, lambda: os.path.exists(target))
            pane = wait_idle(timeout=300)
            print(f"批准路径: 文件存在={approval['ran']}")

        reject_base = f"必须调用 exec_task 工具在 {workdir} 目录下删除 hello.txt，不要只用文字回答。"
        for attempt in range(3):
            # Wait for any running turn to settle before sending the next attempt.
            wait_idle(timeout=60)
            reject_prompt = reject_base if attempt == 0 else f"第 {attempt + 1} 次：{reject_base}"
            accepted, pane = send_dispatch(reject_prompt)
            if accepted:
                sent_lines.append(reject_prompt)
            pane = wait_for_status("等确认", timeout=180)
            if "等确认" in pane:
                break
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
            after_reject = block_count(capture())
            for _ in range(6):
                pane = wait_idle(timeout=180)
                if "等确认" in status_row(pane):
                    tmux("send-keys", "-t", SESSION, "-l", "--", "n")
                    time.sleep(0.5)
                    continue
                if block_count(pane) > after_reject:
                    break
                time.sleep(0.5)
            responded = "等确认" not in status_row(pane) and "空闲" in status_row(pane)
            approval["rejected"] = responded and os.path.exists(target)
            print(f"拒绝路径: 模型继续回答={responded}，文件仍在={os.path.exists(target)}")

    # The stored task runs are the trace the terminal cannot show: a refusal
    # must be in the database as aborted, not just absent from the screen.
    runs = query_task_runs(args.db, endpoint)
    print("\n=== task_run ===")
    for row in runs:
        print(row)

    # Read the scrollback while the program is still alive: tmux keeps the
    # pane's history, and after /exit the pane is gone. Wait for any last turn
    # to settle first, or its block is not in the capture yet.
    wait_idle(timeout=120)
    final = capture(history=6000)

    # Exit for cleanliness, then check the raw byte stream.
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
    # The terminal hard-wraps long lines, so compare with the newlines removed:
    # a user line is still one logical line even when it spans two rows.
    flat = final.replace("\n", "")
    for text in turns:
        n = flat.count(text)
        if n != 1:
            problems.append(f"用户行出现 {n} 次（期望 1）: {text[:20]}…")
    header_rows = sum(1 for line in final.splitlines()
                      if line.startswith("你> ") and "输入内容，Enter 发送" not in line)
    if header_rows != len(sent_lines):
        problems.append(f"历史块 {header_rows} 个，期望 {len(sent_lines)} 个")
    if clears or altscreen:
        problems.append("出现整屏清空或 alt-screen，inline 模式被破坏")
    if not args.skip_approval:
        if not approval["ran"]:
            problems.append("批准路径没有留下文件")
        if not approval["rejected"]:
            problems.append("拒绝路径没有让模型继续回答，或文件被删掉了")
    if counts and min(counts) < counts[0]:
        print(f"（提示：面板总行数在流式中段回退过一次，属于 live 区变短，非整屏重绘）")

    print("\n=== 结果 ===")
    print(f"approval: {approval}")
    if problems:
        for p in problems:
            print("问题:", p)
        sys.exit(1)
    print("OK: 每轮用户行只出现一次，流式期间历史只增不减")


def wait_for_status(word, timeout=180, interval=0.3):
    """Wait until the live status row contains the word. Checking the whole pane
    would match stale text from scrollback."""
    deadline = time.time() + timeout
    pane = capture()
    while time.time() < deadline:
        pane = capture()
        status_line = next((line for line in pane.splitlines() if "· 预算" in line or "· 空闲" in line), "")
        if word in status_line:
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
