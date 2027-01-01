#!/usr/bin/env python3
"""Commit gate thin wrapper (layer A) — lint + security on staged files.

由 ct-indie gate_setup.py 生成（检测到: Go, JS/TS/Vue, Python, pm=npm）。
按暂存扩展名分派 lint（golangci-lint / ruff / eslint）；gitleaks 始终对暂存；
依赖审计仅在依赖文件变更时跑；semgrep 已 setup 时对暂存扫描。
工具来自本机 PATH（setup-from-mirror 装到 ~/.codetuner/tools）。
缺工具 → 内网镜像自动装（二进制: golangci-lint / gitleaks / ruff / task；
wheel 包: semgrep 用 uv 建 venv 后离线装；镜像缺制品时按 uv 源回落）。
eslint 用 npm 装到 ~/.codetuner/tools/eslint/<pin>/，不改业务仓 package.json。
装不上 → 明确失败点名（semgrep 缺失不阻断，review 阶段兜底）。
"""
import os
import shutil
import subprocess
import sys

GATE_VERSION = "1.39.1"


def _skill_gate_version():
    """Gate version in the installed skill. Return empty, and do not replace, when it cannot be found or has no version."""
    rel = os.path.join("ct-indie", "scripts", "commit-gate", "gate_setup.py")
    roots = []
    env_root = os.environ.get("CODETUNER_SKILLS_DIR", "").strip()
    if env_root:
        roots.append(env_root)
    home = str(Path.home())
    roots.append(os.path.join(home, ".agents", "skills"))
    roots.append(os.path.join(home, ".grok", "skills"))
    prefix = 'GATE_VERSION = "'
    for root in roots:
        path = os.path.join(root, rel)
        if not os.path.isfile(path):
            continue
        try:
            fh = open(path, encoding="utf-8")
            text = fh.read()
            fh.close()
        except OSError:
            continue
        for line in text.splitlines():
            if line.startswith(prefix) and line.endswith('"'):
                return path, line[len(prefix):-1]
    return "", ""


def ensure_gate_current():
    """When this script is not the installed skill's version, rewrite it from that skill and then run the new script."""
    if os.environ.get("CT_GATE_UPGRADED") == "1":
        return
    setup, latest = _skill_gate_version()
    if not latest or latest == GATE_VERSION:
        return
    print("门禁脚本版本 {}，当前技能是 {}，正在替换".format(GATE_VERSION, latest))
    subprocess.run([sys.executable, setup, "--repo", os.getcwd(), "--apply"], check=False)
    os.environ["CT_GATE_UPGRADED"] = "1"
    os.execv(sys.executable, [sys.executable, os.path.abspath(__file__)] + sys.argv[1:])
from pathlib import Path

LINT_DISPATCH = {
    ".go": ("golangci-lint", ["run"]),
    ".py": ("ruff", ["check"]),
    ".js": ("eslint", []),
    ".ts": ("eslint", []),
    ".vue": ("eslint", []),
    ".jsx": ("eslint", []),
    ".tsx": ("eslint", []),
}

DEP_AUDIT = {
    "package-lock.json": ("npm", ['audit', '--audit-level=moderate']),
    "package.json": ("npm", ['audit', '--audit-level=moderate']),
    "pyproject.toml": ("pip-audit", []),
    "requirements.txt": ("pip-audit", ['-r', 'requirements.txt']),
}


def staged_files():
    out = subprocess.run(
        ["git", "diff", "--cached", "--name-only", "--diff-filter=ACM"],
        capture_output=True, text=True,
    )
    if out.returncode != 0:
        return []
    return [line for line in out.stdout.splitlines() if line.strip()]


def run(cmd):
    print("$ " + " ".join(cmd))
    return subprocess.run(cmd).returncode


def run_cwd(cmd, cwd):
    """A Go module must use the directory that contains go.mod as cwd (a module inside server/ in a fullstack repo)."""
    print("$ (cwd={}) {}".format(cwd or "./", " ".join(cmd)))
    return subprocess.run(cmd, cwd=cwd or None).returncode


def run_cwd_text(cmd, cwd):
    """Same as run_cwd, and return the output, so an audit failure can tell 「源没有接口」 from a real vulnerability."""
    print("$ (cwd={}) {}".format(cwd or "./", " ".join(cmd)))
    result = subprocess.run(cmd, cwd=cwd or None, capture_output=True, text=True)
    text = (result.stdout or "") + (result.stderr or "")
    if text:
        sys.stdout.write(text if text.endswith("\n") else text + "\n")
    return result.returncode, text


# Intranet mirror base: the environment variable wins (change the source with CODETUNER_TOOL_MIRROR_BASE_URL), otherwise the built-in default
MIRROR_BASE_URL = (
    os.environ.get("CODETUNER_TOOL_MIRROR_BASE_URL", "").strip()
    or "http://10.0.0.175/soft/codetuner-mirror"
).rstrip("/")


def need(tool):
    """When a tool is missing, install it: intranet mirror (binary / wheel set) → pip index → npm tool cache. Fail only when that cannot install it."""
    add_mirror_tools_to_path()
    if tool in NPM_INSTALLABLE:
        prepend_project_npm_bin(tool)
    if shutil.which(tool) is not None:
        return None
    if tool in AUTO_INSTALLABLE and install_tool(tool):
        return None
    if tool in PIP_INSTALLABLE and install_pip_tool(tool):
        return None
    if tool in NPM_INSTALLABLE:
        if install_npm_tool(tool):
            return None
        if shutil.which("npm") is None:
            return "缺 {}：本机没有 npm，装不了。需要先有 Node.js。".format(tool)
        return "缺 {}：npm 安装失败。".format(tool)
    return (
        "缺 {}（自动安装失败）：内网镜像 {} 无该工具/平台包时，"
        "请反馈「运维-胡毅」补制品；也可手动跑 setup-from-mirror"
    ).format(tool, MIRROR_BASE_URL)


def venv_bin_dir(venv_dir):
    """Directory of executables inside a venv (Windows: Scripts)."""
    return venv_dir / ("Scripts" if os.name == "nt" else "bin")


_MIRROR_PATH_READY = False


def add_mirror_tools_to_path():
    """Add installed tool directories under ~/.codetuner/tools to PATH (already installed means no second download).

    Add them once per commit. Prefer <ver>/venv/bin, then <ver>/node_modules/.bin, otherwise <ver>/.
    """
    global _MIRROR_PATH_READY
    if _MIRROR_PATH_READY:
        return
    _MIRROR_PATH_READY = True
    tools_root = Path.home() / ".codetuner" / "tools"
    if not tools_root.is_dir():
        return
    for tool_dir in sorted(tools_root.iterdir()):
        if not tool_dir.is_dir():
            continue
        for ver_dir in sorted(tool_dir.iterdir()):
            if not (ver_dir.is_dir() and any(ver_dir.iterdir())):
                continue
            bin_dir = venv_bin_dir(ver_dir / "venv")
            npm_bin = ver_dir / "node_modules" / ".bin"
            if bin_dir.is_dir():
                p = bin_dir
            elif npm_bin.is_dir():
                p = npm_bin
            else:
                p = ver_dir
            os.environ["PATH"] = str(p) + os.pathsep + os.environ.get("PATH", "")


UV_INDEX_URL = "https://mirrors.cernet.edu.cn/pypi/web/simple"


def find_uv():
    """The uv this run can use. Initialization installs it. The hook only looks it up."""
    found = shutil.which("uv")
    if found:
        return found
    name = "uv.exe" if os.name == "nt" else "uv"
    for cand in (
        Path.home() / ".local" / "bin" / name,
        Path.home() / ".cargo" / "bin" / name,
    ):
        if cand.is_file():
            return str(cand)
    return ""


def pip_index_url():
    """PyPI index for the fallback install: the environment variable wins, otherwise the cernet mirror written when pre-commit was initialized."""
    return (
        os.environ.get("PIP_INDEX_URL", "").strip()
        or os.environ.get("UV_DEFAULT_INDEX", "").strip()
        or UV_INDEX_URL
    )


def run_quiet(cmd, timeout, cwd=None):
    """Run a command and return (rc, the tail of the output). On failure keep enough lines to locate it (no longer only the last 300 characters)."""
    try:
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout, cwd=cwd)
    except (OSError, subprocess.SubprocessError) as exc:
        return 127, str(exc)
    tail = "\n".join(((r.stderr or "") + (r.stdout or "")).strip().splitlines()[-20:])
    return r.returncode, tail


def install_into_venv(tool, venv_dir, extra_args, pin=""):
    """Create a venv with uv and install into it. On success, add the venv's executable directory to PATH for this run.

    Do not use python -m venv (it fails when ensurepip is missing), and do not use pip --user.
    uv reads the user-level uv.toml written at initialization.
    """
    bin_dir = venv_bin_dir(venv_dir)
    exe = tool + (".exe" if os.name == "nt" else "")
    if not (bin_dir / exe).is_file():
        uv = find_uv()
        if not uv:
            print("缺 uv。请再跑 gate_doctor.py --fix，完成 pre-commit 初始化")
            return False
        os.environ.setdefault("UV_DEFAULT_INDEX", UV_INDEX_URL)
        py = venv_dir / ("Scripts" if os.name == "nt" else "bin") / (
            "python.exe" if os.name == "nt" else "python"
        )
        if not venv_dir.is_dir():
            rc, tail = run_quiet([uv, "venv", "--python", sys.executable, str(venv_dir)], 300)
            if rc != 0:
                print("uv venv 失败: rc={}\n{}".format(rc, tail))
                return False
        spec = "{}=={}".format(tool, pin) if pin else tool
        cmd = [uv, "pip", "install", "--python", str(py)] + list(extra_args) + [spec]
        rc, tail = run_quiet(cmd, 900)
        if rc != 0:
            print("uv pip 安装 {} 失败（rc={}）:\n{}".format(tool, rc, tail))
            return False
    os.environ["PATH"] = str(bin_dir) + os.pathsep + os.environ.get("PATH", "")
    return True


def install_pip_tool(tool):
    """Fallback when the mirror has no artifact: uv installs from the configured PyPI index into a separate venv."""
    print("检测到 {} 未装且镜像无制品，从 PyPI 源（{}）装进独立 venv ...".format(tool, pip_index_url()))
    venv_dir = Path.home() / ".codetuner" / "tools" / tool / "pip" / "venv"
    if not install_into_venv(tool, venv_dir, []):
        return False
    return shutil.which(tool) is not None


# Binary tools the mirror can install (the package is chosen by os/arch)
AUTO_INSTALLABLE = {"golangci-lint", "gitleaks", "ruff", "revive", "task"}
# Mirror wheel-set tools (a tar of a pip wheelhouse → unpack into a separate venv and install offline with --no-index)
WHEELHOUSE_TOOLS = {"semgrep"}
# Tools the pip index can install (fallback when the mirror has no artifact; a failure does not block, a skip is a notice)
PIP_INSTALLABLE = {"semgrep"}
# npm installs into the tool cache and does not change the business package.json
NPM_INSTALLABLE = {"eslint"}
ESLINT_PIN = "10.15.0"
NPM_REGISTRY_DEFAULT = "https://mirrors.huaweicloud.com/repository/npm/"


def npm_registry():
    """npm registry: CT_GATE_NPM_REGISTRY, then NPM_CONFIG_REGISTRY, otherwise the Huawei Cloud npm mirror."""
    return (
        os.environ.get("CT_GATE_NPM_REGISTRY", "").strip()
        or os.environ.get("NPM_CONFIG_REGISTRY", "").strip()
        or NPM_REGISTRY_DEFAULT
    )


def eslint_pin():
    return os.environ.get("CT_GATE_ESLINT_VERSION", "").strip() or ESLINT_PIN


def prepend_project_npm_bin(tool):
    """When the business repo root already has node_modules/.bin, use it and do not npm install."""
    bin_dir = Path.cwd() / "node_modules" / ".bin"
    exe = tool + (".cmd" if os.name == "nt" else "")
    if (bin_dir / tool).is_file() or (bin_dir / exe).is_file():
        os.environ["PATH"] = str(bin_dir) + os.pathsep + os.environ.get("PATH", "")


def install_npm_tool(tool):
    """Install the tool into ~/.codetuner/tools/<tool>/<pin>/. cwd stays in that directory. The business repo is not changed."""
    npm = shutil.which("npm")
    if not npm:
        print("缺 npm，无法安装 {}".format(tool))
        return False
    pin = eslint_pin() if tool == "eslint" else ""
    spec = "{}@{}".format(tool, pin) if pin else tool
    dest = Path.home() / ".codetuner" / "tools" / tool / (pin or "latest")
    dest.mkdir(parents=True, exist_ok=True)
    pkg = dest / "package.json"
    if not pkg.is_file():
        pkg.write_text('{"name":"ct-gate-eslint","private":true}\n', encoding="utf-8")
    bin_dir = dest / "node_modules" / ".bin"
    exe = tool + (".cmd" if os.name == "nt" else "")
    if not (bin_dir / tool).is_file() and not (bin_dir / exe).is_file():
        print("检测到 {} 未装，用 npm 装到工具缓存（{}）...".format(tool, npm_registry()))
        rc, tail = run_quiet(
            [npm, "install", "--registry", npm_registry(), "--no-fund", "--no-audit", spec],
            900,
            cwd=str(dest),
        )
        if rc != 0:
            print("npm 安装 {} 失败（rc={}）:\n{}".format(tool, rc, tail))
            return False
    os.environ["PATH"] = str(bin_dir) + os.pathsep + os.environ.get("PATH", "")
    return shutil.which(tool) is not None


def install_tool(tool):
    """Self-contained installer: install a tool from the intranet mirror for this platform into ~/.codetuner/tools.

    A binary tool is written in place. A wheel-set tool (WHEELHOUSE_TOOLS) is unpacked into its own venv and installed offline.
    It does not depend on a script in the skill directory. The hook file lives in the business repo, so behavior stays consistent across skill versions.
    """
    if tool not in AUTO_INSTALLABLE and tool not in WHEELHOUSE_TOOLS:
        print("{} 未装（不在镜像可自动安装范围，需自行用包管理器装）".format(tool))
        return False
    print("检测到 {} 未装，自动从内网镜像安装 ...".format(tool))
    try:
        entry = mirror_entry(tool)
    except Exception as exc:
        print("内网镜像不可用: {}".format(exc))
        if tool in PIP_INSTALLABLE:
            print("回落 pip 源安装 {}".format(tool))
            return False
        print(ops_hint("内网镜像 {} 的 version.json 拉取失败".format(MIRROR_BASE_URL)))
        return False
    if entry is None:
        if tool in PIP_INSTALLABLE:
            print("内网镜像清单里暂无 {}，回落 pip 源安装".format(tool))
            return False
        print(ops_hint("内网镜像清单里没有 {}".format(tool)))
        return False
    art = pick_artifact(entry)
    if art is None:
        if tool in PIP_INSTALLABLE:
            print("内网镜像暂无 {} 本机平台（{}）制品，回落 pip 源安装".format(tool, host_tag()))
            return False
        print(ops_hint("内网镜像里 {} 没有本机平台（{}）的 ready 制品".format(tool, host_tag())))
        return False
    pin = entry.get("pin") or ""
    if tool in WHEELHOUSE_TOOLS:
        return install_wheelhouse(tool, pin, art)
    dest = install_artifact(tool, pin, art)
    if dest is None:
        print(ops_hint("{} 下载或校验失败".format(tool)))
        return False
    os.chmod(dest, 0o755)
    # The executable is under <tools>/<tool>/<pin>/. Add that directory to PATH for this run
    os.environ["PATH"] = str(dest.parent) + os.pathsep + os.environ.get("PATH", "")
    return shutil.which(tool) is not None


def install_wheelhouse(tool, pin, art):
    """Mirror wheel-set install: download the tar and check it → unpack the wheels → install offline into a separate venv with --no-index."""
    tar_path = install_artifact(tool, pin, art)
    if tar_path is None:
        print(ops_hint("{} 下载或校验失败".format(tool)))
        return False
    base_dir = tar_path.parent
    wheels_dir = base_dir / "wheels"
    if not wheels_dir.is_dir() or not any(wheels_dir.glob("*.whl")):
        import tarfile

        wheels_dir.mkdir(parents=True, exist_ok=True)
        try:
            with tarfile.open(tar_path, "r:*") as tf:
                try:
                    tf.extractall(wheels_dir, filter="data")
                except TypeError:  # Python < 3.12 has no filter argument
                    tf.extractall(wheels_dir)
        except Exception as exc:  # noqa: BLE001
            print("wheel 包解压失败 {}: {}".format(tool, exc))
            return False
    if not install_into_venv(tool, base_dir / "venv", ["--no-index", "--find-links", str(wheels_dir)], pin):
        return False
    return shutil.which(tool) is not None


def ops_hint(detail):
    return "  请反馈「运维-胡毅」补制品（{}）".format(MIRROR_BASE_URL) + "：" + detail


def host_tag():
    """This machine's os-arch tag (matches the os/arch fields in the mirror catalog)."""
    import platform

    s = sys.platform
    os_name = "windows" if s in ("win32", "cygwin") else ("darwin" if s == "darwin" else "linux")
    m = platform.machine().lower()
    arch = "amd64" if m in ("x86_64", "amd64") else ("arm64" if m in ("aarch64", "arm64") else m)
    return os_name + "-" + arch


def mirror_entry(tool):
    """Read the intranet mirror version.json and return the tool entry (None when it is absent)."""
    import json
    import urllib.request

    local = Path.home() / ".codetuner" / "mirror" / "version.json"
    data = None
    if local.is_file():
        data = json.loads(local.read_text(encoding="utf-8"))
    else:
        url = MIRROR_BASE_URL.rstrip("/") + "/version.json"
        with urllib.request.urlopen(
            urllib.request.Request(url, headers={"User-Agent": "codetuner-gate/1.0"}),
            timeout=60,
        ) as resp:
            data = json.loads(resp.read().decode("utf-8"))
    return (data.get("tools") or {}).get(tool)


def pick_artifact(entry):
    """Pick the ready artifact for this platform."""
    tag = host_tag()
    os_name, _, arch = tag.partition("-")
    pin = entry.get("pin") or ""
    for art in entry.get("artifacts") or []:
        if (
            art.get("version") == pin
            and art.get("os") == os_name
            and art.get("arch") == arch
            and art.get("status") == "ready"
        ):
            return art
    return None


def install_artifact(tool, pin, art):
    """Download (intranet URL first, then the local mirror directory) and check sha256. On success return the path it landed in."""
    import hashlib
    import urllib.request

    tools_root = Path.home() / ".codetuner" / "tools"
    dest_dir = tools_root / tool / pin
    dest_dir.mkdir(parents=True, exist_ok=True)
    dest = dest_dir / Path(art.get("path") or tool).name
    expect = art.get("sha256") or ""
    if dest.is_file() and expect and sha256_of(dest) == expect:
        return dest
    local = Path.home() / ".codetuner" / "mirror" / art.get("path", "")
    if local.is_file():
        shutil.copy2(local, dest)
    else:
        url = MIRROR_BASE_URL.rstrip("/") + "/" + art.get("path", "")
        with urllib.request.urlopen(
            urllib.request.Request(url, headers={"User-Agent": "codetuner-gate/1.0"}),
            timeout=180,
        ) as resp, dest.open("wb") as out:
            shutil.copyfileobj(resp, out)
    if expect and sha256_of(dest) != expect:
        dest.unlink(missing_ok=True)
        return None
    return dest


def sha256_of(path):
    import hashlib

    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()

# The gate and the service manager are tool scripts. They do not join business lint (quality is covered by unit tests and review in the skill repo);
# Match by file name (any directory: server/scripts/, a root scripts/, and the same for a fullstack layout)
SELF_BASENAMES = {"ct-gate-run.py", "dev.py"}


def main():
    ensure_gate_current()
    staged = [
        rel
        for rel in staged_files()
        if Path(rel).name not in SELF_BASENAMES
    ]
    if not staged:
        return 0

    failures = []

    # lint: dispatch by staged extension. Go is grouped by module (golangci-lint must run
    # inside the directory that contains go.mod; package paths become module-relative)
    by_ext = {}
    go_modules: dict = {}
    for rel in staged:
        ext = Path(rel).suffix.lower()
        if ext == ".go":
            parts = Path(rel).parts[:-1] or (".",)
            mod_dir = ""
            for i in range(len(parts), -1, -1):
                cand = "/".join(parts[:i]) if i else ""
                if Path(cand, "go.mod").is_file():
                    mod_dir = cand
                    break
            n = len(Path(mod_dir).parts) if mod_dir else 0
            rel_parts = parts[n:]
            pkg = "./" + "/".join(rel_parts) if rel_parts else "./"
            go_modules.setdefault(mod_dir, set()).add(pkg)
        elif ext in LINT_DISPATCH:
            by_ext.setdefault(ext, []).append(rel)

    if not by_ext and not go_modules:
        print("暂存无匹配代码文件，跳过 lint")
    for ext, files in by_ext.items():
        tool, base = LINT_DISPATCH[ext]
        err = need(tool)
        if err:
            failures.append(err)
            continue
        if run([tool] + base + files) != 0:
            failures.append("{} 未通过".format(tool))
    if go_modules:
        tool, base = LINT_DISPATCH[".go"]
        err = need(tool)
        if err:
            failures.append(err)
        else:
            for mod_dir, pkg_dirs in sorted(go_modules.items()):
                if run_cwd([tool] + base + sorted(pkg_dirs), mod_dir) != 0:
                    failures.append("{} 未通过（module: {}）".format(tool, mod_dir or "./"))
        # revive: run only when revive.toml is inside the module directory (no config means no rules to apply)
        revive_mods = [
            mod_dir for mod_dir in sorted(go_modules)
            if (Path(mod_dir) / "revive.toml").is_file()
        ]
        if revive_mods:
            err = need("revive")
            if err:
                failures.append(err)
            else:
                for mod_dir in revive_mods:
                    # cwd is the module directory, and the config name is relative to the module
                    if run_cwd(["revive", "-config", "revive.toml", "./..."], mod_dir) != 0:
                        failures.append("revive 未通过（module: {}）".format(mod_dir or "./"))

    # Security: gitleaks always runs on the staged files
    err = need("gitleaks")
    if err:
        failures.append(err)
    elif run(["gitleaks", "protect", "--staged"]) != 0:
        failures.append("gitleaks 发现疑似泄露")

    # Dependency audit: only when a dependency file changes. A lockfile in a subdirectory is audited there, and each directory is audited once.
    audited_dirs = set()
    for rel in staged:
        name = Path(rel).name
        if name not in DEP_AUDIT:
            continue
        tool, base = DEP_AUDIT[name]
        parent = Path(rel).parent
        cwd = "" if str(parent) == "." else parent.as_posix()
        key = (tool, cwd)
        if key in audited_dirs:
            continue
        audited_dirs.add(key)
        err = need(tool)
        if err:
            failures.append(err)
            continue
        rc, text = run_cwd_text([tool] + base, cwd)
        if rc == 0:
            continue
        if "ERR_PNPM_AUDIT_ENDPOINT_NOT_EXISTS" in text:
            print("pnpm audit 跳过：当前源没有 audit 接口")
            continue
        failures.append("{} 未通过（{}）".format(tool, cwd or "./"))

    # semgrep: local rules, do not fetch a rule registry. Advisory, does not block the commit. Skip when there is no source or no rules file.
    semgrep_ext = {".py", ".go", ".js", ".jsx", ".ts", ".tsx", ".vue", ".java", ".rb", ".php", ".cs"}
    semgrep_files = [rel for rel in staged if Path(rel).suffix.lower() in semgrep_ext]
    semgrep_cfg = Path(__file__).with_name("ct-gate-semgrep.yaml")
    if semgrep_files and semgrep_cfg.is_file():
        err = need("semgrep")
        if err:
            print("semgrep 跳过（review 阶段再跑）：{}".format(err))
        else:
            cmd = [
                "semgrep", "scan", "--config", str(semgrep_cfg),
                "--metrics=off", "--disable-version-check", "--quiet",
            ] + semgrep_files
            print("$ " + " ".join(cmd))
            try:
                rc = subprocess.run(cmd, timeout=15).returncode
            except subprocess.TimeoutExpired:
                print("semgrep 超时（不阻断 commit；review 阶段再跑）")
                rc = 0
            if rc != 0:
                print("semgrep 未通过（rc!=0，不阻断 commit；review 阶段再跑）")

    if failures:
        print("门禁未通过：", file=sys.stderr)
        for msg in failures:
            print("  - " + msg, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
