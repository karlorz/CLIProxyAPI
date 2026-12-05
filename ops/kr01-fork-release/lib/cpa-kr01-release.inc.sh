# Shared functions for ops/kr01-fork-release. Sourced by the CLI and unit tests.
# English comments only. Never print API keys, tokens, or config bodies.

cpa_kr01_die() {
  echo "ERROR: $*" >&2
  exit 1
}

cpa_kr01_log() {
  echo "cpa-kr01-release: $*" >&2
}

cpa_kr01_require_cmd() {
  command -v "$1" >/dev/null 2>&1 || cpa_kr01_die "missing required command: $1"
}

cpa_kr01_umask() {
  umask 077
}

cpa_kr01_sha256() {
  local path="$1"
  python3 - "$path" <<'PY'
import hashlib, sys
path = sys.argv[1]
h = hashlib.sha256()
with open(path, "rb") as f:
    for chunk in iter(lambda: f.read(1024 * 1024), b""):
        h.update(chunk)
print(h.hexdigest())
PY
}

cpa_kr01_load_pin() {
  local pin_file="$1"
  [[ -f "$pin_file" ]] || cpa_kr01_die "pin file not found: $pin_file"
  # shellcheck disable=SC1090
  set -a
  # shellcheck disable=SC1091
  source "$pin_file"
  set +a
  [[ "${CPA_KR01_PIN_TAG:-}" == "v8.1.15-0" ]] || cpa_kr01_die "refusing unpinned tag '${CPA_KR01_PIN_TAG:-}'; this tooling only authorizes v8.1.15-0"
  [[ "${CPA_KR01_PIN_ASSET_SHA256:-}" == "1762f05685b0d5469f393949a35ccf38b1b6ca0f058924e2d08e90dba446e8c4" ]] || \
    cpa_kr01_die "pin file asset sha256 does not match the reviewed v8.1.15-0 linux_aarch64 hash"
  [[ "${CPA_KR01_PIN_REPO:-}" == "karlorz/CLIProxyAPI" ]] || cpa_kr01_die "pin repo must be karlorz/CLIProxyAPI"
}

cpa_kr01_paths_init() {
  CPA_KR01_ROOT="${CPA_KR01_ROOT:-/root}"
  CPA_KR01_LIVE_DIR="${CPA_KR01_LIVE_DIR:-$CPA_KR01_ROOT/cliproxyapi}"
  CPA_KR01_CANARY_DIR="${CPA_KR01_CANARY_DIR:-$CPA_KR01_ROOT/cliproxyapi-canary}"
  CPA_KR01_OPS_DIR="${CPA_KR01_OPS_DIR:-$CPA_KR01_ROOT/cliproxyapi-ops}"
  CPA_KR01_LOCK_PATH="${CPA_KR01_LOCK_PATH:-$CPA_KR01_OPS_DIR/upgrade.lock}"
  CPA_KR01_CACHE_DIR="${CPA_KR01_CACHE_DIR:-$CPA_KR01_OPS_DIR/cache}"
  CPA_KR01_ROLLBACK_DIR="${CPA_KR01_ROLLBACK_DIR:-$CPA_KR01_OPS_DIR/rollbacks}"
  CPA_KR01_STATE_DIR="${CPA_KR01_STATE_DIR:-$CPA_KR01_OPS_DIR/state}"
  CPA_KR01_RUNBOOK_ARCHIVE_DIR="${CPA_KR01_RUNBOOK_ARCHIVE_DIR:-$CPA_KR01_OPS_DIR/runbook-archive}"
  CPA_KR01_LIVE_BIN="${CPA_KR01_LIVE_BIN:-$CPA_KR01_LIVE_DIR/cli-proxy-api}"
  CPA_KR01_CANARY_BIN_NAME="${CPA_KR01_CANARY_BIN_NAME:-cpa-canary}"
  CPA_KR01_CANARY_BIN="${CPA_KR01_CANARY_BIN:-$CPA_KR01_CANARY_DIR/$CPA_KR01_CANARY_BIN_NAME}"
  CPA_KR01_CANARY_PORT="${CPA_KR01_CANARY_PORT:-8318}"
  CPA_KR01_LIVE_PORT="${CPA_KR01_LIVE_PORT:-8317}"
  CPA_KR01_LIVE_UNIT="${CPA_KR01_LIVE_UNIT:-cliproxyapi.service}"
  CPA_KR01_CANARY_UNIT="${CPA_KR01_CANARY_UNIT:-cliproxyapi-canary.service}"
  CPA_KR01_SYSTEM_UNIT_PATH="${CPA_KR01_SYSTEM_UNIT_PATH:-/etc/systemd/system/cliproxyapi.service}"
  CPA_KR01_USER_UNIT_DIR="${CPA_KR01_USER_UNIT_DIR:-${HOME:-$CPA_KR01_ROOT}/.config/systemd/user}"
  CPA_KR01_INSTALLER_PATH="${CPA_KR01_INSTALLER_PATH:-$CPA_KR01_ROOT/cliproxyapi-installer}"
  CPA_KR01_SSH_ALIAS="${CPA_KR01_SSH_ALIAS:-kr01}"
  CPA_KR01_CHECK_MODELS="${CPA_KR01_CHECK_MODELS:-0}"
  CPA_KR01_EXECUTE="${CPA_KR01_EXECUTE:-}"
  CPA_KR01_CANARY_OWNED_MARKER="${CPA_KR01_CANARY_OWNED_MARKER:-$CPA_KR01_CANARY_DIR/.cpa-kr01-canary-owned}"
  CPA_KR01_LIVE_UNIT_PATH="${CPA_KR01_LIVE_UNIT_PATH:-$CPA_KR01_USER_UNIT_DIR/$CPA_KR01_LIVE_UNIT}"
  CPA_KR01_LIVE_DROPIN_PATH="${CPA_KR01_LIVE_DROPIN_PATH:-$CPA_KR01_USER_UNIT_DIR/${CPA_KR01_LIVE_UNIT}.d/plugin-store.conf}"
  CPA_KR01_CANARY_UNIT_PATH="${CPA_KR01_CANARY_UNIT_PATH:-$CPA_KR01_USER_UNIT_DIR/$CPA_KR01_CANARY_UNIT}"
  CPA_KR01_RECORDED_BIN_SHA="${CPA_KR01_RECORDED_BIN_SHA:-$CPA_KR01_STATE_DIR/v8.1.15-0.binary.sha256}"
  CPA_KR01_EXAMPLE_CACHE="${CPA_KR01_EXAMPLE_CACHE:-$CPA_KR01_CACHE_DIR/config.example.yaml}"
  CPA_KR01_CANARY_MAX_AGE_SEC="${CPA_KR01_CANARY_MAX_AGE_SEC:-21600}"
  CPA_KR01_READY_TRIES="${CPA_KR01_READY_TRIES:-20}"
  CPA_KR01_READY_DELAY_MS="${CPA_KR01_READY_DELAY_MS:-250}"
}

cpa_kr01_installer_forbidden() {
  # Never invoke the pgrep-based installer upgrade path.
  cpa_kr01_die "refusing to execute cliproxyapi-installer upgrade/install; use this pinned tooling"
}

cpa_kr01_assert_no_installer_exec() {
  local action="${1:-}"
  case "$action" in
    *cliproxyapi-installer*|*upgrade*|*curl*|*"|"*)
      if [[ "$action" == *cliproxyapi-installer* ]]; then
        cpa_kr01_installer_forbidden
      fi
      ;;
  esac
}

cpa_kr01_canary_name_avoids_installer_pkill() {
  local name="${1:-$CPA_KR01_CANARY_BIN_NAME}"
  [[ "$name" != *cli-proxy-api* ]] || cpa_kr01_die "canary process name '$name' would match installer pgrep -f cli-proxy-api"
  [[ "$name" == "cpa-canary" ]] || cpa_kr01_die "canary process name must be exactly cpa-canary"
}

cpa_kr01_require_execute_token() {
  [[ "${CPA_KR01_EXECUTE:-}" == "I_REVIEWED_AND_RELEASE_THIS_STEP" ]] || \
    cpa_kr01_die "mutation refused: set CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP after parent review (dry-run/plan only until then)"
}

cpa_kr01_on_allowlisted_host() {
  local machine_id="" arch="" os_id=""
  local machine_file="/etc/machine-id"
  local os_file="/etc/os-release"
  local fixture="${CPA_KR01_TEST_FIXTURE_ROOT:-}"
  if [[ -n "$fixture" ]]; then
    case "$fixture" in
      /tmp/*|/var/tmp/*) ;;
      *) return 1 ;;
    esac
    [[ -f "$fixture/.cpa-kr01-test-fixture" ]] || return 1
    machine_file="$fixture/machine-id"
    os_file="$fixture/os-release"
  fi
  if [[ -r "$machine_file" ]]; then
    machine_id="$(tr -d '[:space:]' <"$machine_file")"
  fi
  arch="$(uname -m)"
  if [[ -r "$os_file" ]]; then
    # shellcheck disable=SC1091
    os_id="$(. "$os_file" && printf '%s' "$ID")"
  fi
  [[ -n "${CPA_KR01_PIN_MACHINE_ID:-}" && "$machine_id" == "$CPA_KR01_PIN_MACHINE_ID" ]] || return 1
  [[ "$arch" == "${CPA_KR01_PIN_ARCH}" ]] || return 1
  [[ "$os_id" == "${CPA_KR01_PIN_OS_ID}" ]] || return 1
  return 0
}

cpa_kr01_require_allowlisted_host() {
  cpa_kr01_require_nonempty CPA_KR01_PIN_MACHINE_ID "${CPA_KR01_PIN_MACHINE_ID:-}"
  cpa_kr01_on_allowlisted_host || cpa_kr01_die "host is not the allowlisted kr01 (machine-id/arch/os mismatch); mutations are refused"
}

cpa_kr01_lock() {
  local lock_path="${1:-$CPA_KR01_LOCK_PATH}"
  local lock_dir="${lock_path}.d"
  mkdir -p "$(dirname "$lock_path")"
  chmod 0700 "$(dirname "$lock_path")" 2>/dev/null || true
  if ! mkdir "$lock_dir" 2>/dev/null; then
    cpa_kr01_die "could not acquire exclusive lock (another operator or run holds ${lock_path}.d)"
  fi
  printf '%s\n' "$$" >"$lock_path"
  chmod 0600 "$lock_path"
  CPA_KR01_LOCK_DIR="$lock_dir"
}

cpa_kr01_unlock() {
  if [[ -n "${CPA_KR01_LOCK_DIR:-}" ]]; then
    rmdir "$CPA_KR01_LOCK_DIR" 2>/dev/null || true
    CPA_KR01_LOCK_DIR=""
  fi
}

cpa_kr01_system_unit_state() {
  local path="${CPA_KR01_SYSTEM_UNIT_PATH}"
  if [[ -e "$path" ]]; then
    echo "file=present"
  else
    echo "file=absent"
  fi
  if command -v systemctl >/dev/null 2>&1; then
    echo "active=$(systemctl is-active cliproxyapi.service 2>/dev/null || echo unknown)"
    echo "enabled=$(systemctl is-enabled cliproxyapi.service 2>/dev/null || echo unknown)"
  fi
}

cpa_kr01_refuse_active_system_unit() {
  local active=""
  command -v systemctl >/dev/null 2>&1 || cpa_kr01_die "systemctl not found; cannot verify system cliproxyapi.service is inactive"
  if ! active="$(cpa_kr01_read_is_active is-active cliproxyapi.service)"; then
    cpa_kr01_die "cannot determine system cliproxyapi.service state"
  fi
  if [[ "$active" != "inactive" ]]; then
    cpa_kr01_die "system cliproxyapi.service state is ${active}; refuse (only inactive is allowed). Disabled leftover unit file may remain."
  fi
}

cpa_kr01_archive_members_unsafe() {
  python3 - "$1" <<'PY'
import sys, tarfile
from pathlib import Path

path = sys.argv[1]
unsafe = []
matches = []
with tarfile.open(path, "r:gz") as tf:
    for member in tf.getmembers():
        name = member.name.replace("\\", "/")
        reason = None
        if name.startswith("/") or name.startswith("~"):
            reason = "absolute"
        elif ".." in Path(name).parts:
            reason = "dotdot"
        elif member.issym() or member.islnk():
            reason = "link"
        elif member.isdir():
            continue
        elif not member.isfile():
            reason = "nonfile"
        if reason:
            unsafe.append(f"{reason}:{name}")
            continue
        if Path(name).name in ("cli-proxy-api", "CLIProxyAPI"):
            matches.append(name)

if unsafe:
    print("UNSAFE")
    for item in unsafe:
        print(item)
    sys.exit(2)
if len(matches) != 1:
    print("BINARY_COUNT")
    print(str(len(matches)))
    for item in matches:
        print(item)
    sys.exit(3)
print("OK")
print(matches[0])
PY
}

cpa_kr01_extract_binary() {
  local archive="$1"
  local dest_bin="$2"
  python3 - "$archive" "$dest_bin" <<'PY'
import os, sys, tarfile
from pathlib import Path

archive, dest = sys.argv[1], sys.argv[2]
dest_path = Path(dest)
dest_path.parent.mkdir(parents=True, exist_ok=True)
wanted = None
with tarfile.open(archive, "r:gz") as tf:
    for member in tf.getmembers():
        name = member.name.replace("\\", "/")
        if member.issym() or member.islnk() or not member.isfile():
            continue
        parts = Path(name).parts
        if name.startswith("/") or ".." in parts:
            raise SystemExit(f"refusing unsafe archive member: {name}")
        if Path(name).name in ("cli-proxy-api", "CLIProxyAPI"):
            if wanted is not None:
                raise SystemExit("archive contains more than one executable member")
            wanted = member
    if wanted is None:
        raise SystemExit("archive has no cli-proxy-api executable member")
    src = tf.extractfile(wanted)
    if src is None:
        raise SystemExit("failed to read executable member")
    tmp = dest_path.with_suffix(dest_path.suffix + ".new")
    with src, open(tmp, "wb") as out:
        while True:
            chunk = src.read(1024 * 1024)
            if not chunk:
                break
            out.write(chunk)
    os.chmod(tmp, 0o755)
    os.replace(tmp, dest_path)
print(dest)
PY
}

cpa_kr01_elf_machine() {
  python3 - "$1" <<'PY'
import sys
path = sys.argv[1]
with open(path, "rb") as f:
    hdr = f.read(20)
if len(hdr) < 20 or hdr[:4] != b"\x7fELF":
    raise SystemExit("not ELF")
if hdr[4] != 2 or hdr[5] != 1:
    raise SystemExit("unsupported ELF class/endian")
machine = int.from_bytes(hdr[18:20], "little")
names = {183: "aarch64", 62: "x86_64", 3: "i386"}
print(names.get(machine, str(machine)))
PY
}

cpa_kr01_require_elf_aarch64() {
  local machine
  machine="$(cpa_kr01_elf_machine "$1")"
  [[ "$machine" == "aarch64" ]] || cpa_kr01_die "executable machine is '$machine', expected aarch64"
}

cpa_kr01_verify_checksums_file() {
  local checksums_file="$1"
  local got
  got="$(cpa_kr01_sha256 "$checksums_file")"
  [[ "$got" == "$CPA_KR01_PIN_CHECKSUMS_SHA256" ]] || cpa_kr01_die "checksums.txt sha256 mismatch"
  grep -Fq "$CPA_KR01_PIN_ASSET_SHA256  $CPA_KR01_PIN_ASSET" "$checksums_file" || \
    cpa_kr01_die "pinned linux_aarch64 asset hash missing from checksums.txt"
}

cpa_kr01_verify_asset_file() {
  local asset_file="$1"
  local got size
  got="$(cpa_kr01_sha256 "$asset_file")"
  [[ "$got" == "$CPA_KR01_PIN_ASSET_SHA256" ]] || cpa_kr01_die "asset sha256 mismatch (got $got)"
  size="$(python3 -c 'import os,sys; print(os.path.getsize(sys.argv[1]))' "$asset_file")"
  [[ "$size" == "$CPA_KR01_PIN_ASSET_SIZE" ]] || cpa_kr01_die "asset size mismatch (got $size)"
}

cpa_kr01_failpoint() {
  local name="$1"
  if [[ "${CPA_KR01_FAIL_AT:-}" == "$name" ]]; then
    echo "ERROR: failpoint $name" >&2
    return 1
  fi
  return 0
}

cpa_kr01_refuse_symlink() {
  python3 - "$1" <<'PY'
import os, sys
path = sys.argv[1]
if os.path.lexists(path) and os.path.islink(path):
    raise SystemExit(f"refusing symlink path: {path}")
PY
}

cpa_kr01_extract_named() {
  local archive="$1"
  local dest="$2"
  local basename_want="$3"
  python3 - "$archive" "$dest" "$basename_want" <<'PY'
import os, sys, tarfile
from pathlib import Path

archive, dest, want = sys.argv[1], sys.argv[2], sys.argv[3]
dest_path = Path(dest)
dest_path.parent.mkdir(parents=True, exist_ok=True)
wanted = None
with tarfile.open(archive, "r:gz") as tf:
    for member in tf.getmembers():
        name = member.name.replace("\\", "/")
        if member.issym() or member.islnk() or not member.isfile():
            continue
        parts = Path(name).parts
        if name.startswith("/") or ".." in parts:
            raise SystemExit(f"refusing unsafe archive member: {name}")
        if Path(name).name == want:
            if wanted is not None:
                raise SystemExit(f"archive contains more than one {want}")
            wanted = member
    if wanted is None:
        raise SystemExit(f"archive has no {want} member")
    src = tf.extractfile(wanted)
    if src is None:
        raise SystemExit("failed to read member")
    tmp = dest_path.with_name(dest_path.name + ".new")
    with src, open(tmp, "wb") as out:
        while True:
            chunk = src.read(1024 * 1024)
            if not chunk:
                break
            out.write(chunk)
    os.chmod(tmp, 0o600)
    os.replace(tmp, dest_path)
PY
}

cpa_kr01_verify_example_v8() {
  python3 - "$1" <<'PY'
from pathlib import Path
import sys
text = Path(sys.argv[1]).read_text()
if "config-version: 8" not in text:
    raise SystemExit("pinned config.example.yaml is not config-version 8")
print("example-v8-ok")
PY
}

cpa_kr01_probe_identity() {
  local bin="$1"
  local expected="$2"
  python3 - "$bin" "$expected" <<'PY'
import re, subprocess, sys
binary, expected = sys.argv[1], sys.argv[2]
try:
    proc = subprocess.run(
        [binary, "--version"],
        capture_output=True,
        text=True,
        timeout=5,
    )
except subprocess.TimeoutExpired:
    raise SystemExit("identity probe timed out")
header = proc.stdout or ""
match = re.search(
    r"CLIProxyAPI Version: ([^,]+), Commit: ([^,]+), BuiltAt: ([^\n]+)",
    header,
)
if not match:
    raise SystemExit("identity header missing from stdout")
version, commit, built = (g.strip() for g in match.groups())
# Go flag.ExitOnError uses 2 for an undefined flag after printing the header.
# 0 is allowed if a real --version flag exists later. Do not treat this as a
# successful --version command.
if proc.returncode not in (0, 2):
    raise SystemExit(f"identity unexpected exit {proc.returncode}")
if version != expected:
    raise SystemExit(f"identity version {version} != {expected}")
print(f"identity version={version} commit={commit} built_at={built} probe_exit={proc.returncode}")
PY
}

cpa_kr01_write_synthetic_config() {
  local config_path="$1"
  local auth_dir="$2"
  local port="$3"
  cpa_kr01_refuse_symlink "$(dirname "$config_path")"
  mkdir -p "$(dirname "$config_path")" "$auth_dir"
  chmod 0700 "$auth_dir"
  python3 - "$config_path" "$auth_dir" "$port" <<'PY'
from pathlib import Path
import os, secrets, sys
config_path, auth_dir, port = sys.argv[1], sys.argv[2], sys.argv[3]
key = "sk-canary-" + secrets.token_hex(24)
text = f"""config-version: 8
server:
  host: "127.0.0.1"
  port: {port}
  tls:
    enable: false
management:
  allow-remote: false
  secret-key: ""
  disable-control-panel: true
access:
  api-keys:
    - "{key}"
oauth:
  auth-dir: "{auth_dir}"
"""
path = Path(config_path)
tmp = path.with_name(path.name + ".tmp")
tmp.write_text(text)
os.chmod(tmp, 0o600)
os.replace(tmp, path)
os.chmod(path, 0o600)
PY
  cpa_kr01_validate_synthetic_config "$config_path" "$auth_dir" "$port"
}

cpa_kr01_validate_synthetic_config() {
  local config_path="$1"
  local auth_dir="$2"
  local port="$3"
  python3 - "$config_path" "$auth_dir" "$port" <<'PY'
from pathlib import Path
import os, stat, sys
path, auth_dir, port = sys.argv[1], sys.argv[2], sys.argv[3]
mode = os.stat(path).st_mode
if stat.S_IMODE(mode) != 0o600:
    raise SystemExit("config mode is not 0600")
text = Path(path).read_text()
required = [
    "config-version: 8",
    'host: "127.0.0.1"',
    f"port: {port}",
    "allow-remote: false",
    'secret-key: ""',
    "access:",
    "api-keys:",
    "sk-canary-",
    f'auth-dir: "{auth_dir}"',
]
for item in required:
    if item not in text:
        raise SystemExit(f"synthetic config missing {item}")
forbidden = ["8317", str(Path(auth_dir).parent.parent / "cliproxyapi" / "auths")]
# Live port must not appear as the listen port. 8317 in comments is absent because we generate a short file.
if "port: 8317" in text:
    raise SystemExit("synthetic config must not listen on live port 8317")
if "/cliproxyapi/auths" in text and "/cliproxyapi-canary/auths" not in text:
    raise SystemExit("synthetic config must not use live auth-dir")
print("config-ok")
PY
}

cpa_kr01_systemctl_capture() {
  python3 - "$@" <<'PY'
import os, subprocess, sys
timeout = float(os.environ.get("CPA_KR01_SYSTEMCTL_CAPTURE_TIMEOUT", "5"))
try:
    result = subprocess.run(
        ["systemctl", *sys.argv[1:]],
        stdin=subprocess.DEVNULL,
        capture_output=True,
        text=True,
        timeout=timeout,
    )
except subprocess.TimeoutExpired:
    print("ERROR: systemctl timed out after %s seconds" % timeout, file=sys.stderr)
    raise SystemExit(1)
except FileNotFoundError:
    print("ERROR: systemctl not found", file=sys.stderr)
    raise SystemExit(1)
sys.stdout.write(result.stdout)
raise SystemExit(result.returncode)
PY
}

cpa_kr01_single_unit_token() {
  python3 -c 'import re, sys
raw = sys.stdin.read()
if raw.endswith("\n"):
    raw = raw[:-1]
if raw == "" or "\n" in raw or "\r" in raw or any(c.isspace() for c in raw):
    raise SystemExit(1)
if not re.fullmatch(r"[a-z0-9-]+", raw):
    raise SystemExit(1)
print(raw)
'
}

# systemctl is-active: exit 0 only for ActiveState=active (reloading is also
# exit 0 in systemd; we reject it as a transition). Exit 3 is LSB "not
# running" and prints inactive or failed. Exit 1/4 and error text are not
# states. "dead" is a SubState, not an ActiveState.
cpa_kr01_read_is_active() {
  local out="" rc=0 token=""
  out="$(cpa_kr01_systemctl_capture "$@")" || rc=$?
  if ! token="$(printf '%s' "$out" | cpa_kr01_single_unit_token)"; then
    return 1
  fi
  case "$rc:$token" in
    0:active) printf '%s\n' "$token" ;;
    3:inactive|3:failed) printf '%s\n' "$token" ;;
    *) return 1 ;;
  esac
}

# After a verified stop, ActiveState must be inactive or failed with is-active
# exit 3. Do not treat SubState=dead as an is-active result.
cpa_kr01_unit_stopped_state() {
  local state="$1"
  case "$state" in
    inactive|failed) return 0 ;;
    *) return 1 ;;
  esac
}

# systemctl is-enabled: exit 0 for enabled/enabled-runtime (disable these) and
# for static/alias/generated/transient/indirect (no persistent enablement to
# clear). Exit 1 for disabled/disabled-runtime. masked, linked, not-found,
# bad, rc 4, garbage, and timeouts refuse.
cpa_kr01_read_is_enabled() {
  local out="" rc=0 token=""
  out="$(cpa_kr01_systemctl_capture "$@")" || rc=$?
  if ! token="$(printf '%s' "$out" | cpa_kr01_single_unit_token)"; then
    return 1
  fi
  case "$rc:$token" in
    0:enabled|0:enabled-runtime) printf '%s\n' "$token" ;;
    1:disabled|1:disabled-runtime) printf '%s\n' "$token" ;;
    0:static|0:alias|0:generated|0:transient|0:indirect) printf '%s\n' "$token" ;;
    *) return 1 ;;
  esac
}

cpa_kr01_unit_mainpid() {
  local unit="$1" pid="" rc=0
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "ERROR: systemctl not found; cannot read MainPID" >&2
    return 1
  fi
  pid="$(cpa_kr01_systemctl_capture --user show "$unit" -p MainPID --value)" || rc=$?
  if [[ "$rc" -ne 0 ]]; then
    echo "ERROR: timed out or failed reading MainPID for $unit" >&2
    return 1
  fi
  pid="$(printf '%s' "$pid" | tr -d '[:space:]')"
  [[ "$pid" =~ ^[0-9]+$ ]] || {
    echo "ERROR: MainPID for $unit is not an integer" >&2
    return 1
  }
  printf '%s\n' "$pid"
}

cpa_kr01_snapshot_live_metadata() {
  local out="$1"
  local pid
  pid="$(cpa_kr01_unit_mainpid "$CPA_KR01_LIVE_UNIT")" || return 1
  python3 - "$out" "$CPA_KR01_LIVE_DIR" "$CPA_KR01_LIVE_BIN" \
    "${CPA_KR01_LIVE_DIR}/config.yaml" "$CPA_KR01_LIVE_UNIT_PATH" "$CPA_KR01_LIVE_DROPIN_PATH" "$pid" <<'PY'
import hashlib, json, os, sys, time
from pathlib import Path

out, live_dir, live_bin, config_path, unit_path, dropin_path, pid = sys.argv[1:8]

def sha256(path):
    if os.path.islink(path) or not os.path.isfile(path):
        return None
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()

def present(path):
    return os.path.isfile(path) and not os.path.islink(path)

def read_text(path):
    if not present(path):
        return None
    return Path(path).read_text().strip()

if not present(live_bin):
    raise SystemExit("live binary missing")
if not present(config_path):
    raise SystemExit("live config.yaml missing")
if not present(unit_path):
    raise SystemExit("live user unit missing")
if not present(dropin_path):
    raise SystemExit("live plugin-store drop-in missing")
st = os.stat(live_bin)
meta = {
    "captured_at_unix": int(time.time()),
    "live_dir": live_dir,
    "version": read_text(os.path.join(live_dir, "version.txt")),
    "version_present": present(os.path.join(live_dir, "version.txt")),
    "asset_variant": read_text(os.path.join(live_dir, "asset-variant.txt")),
    "variant_present": present(os.path.join(live_dir, "asset-variant.txt")),
    "binary_sha256": sha256(live_bin),
    "binary_mtime_ns": getattr(st, "st_mtime_ns", None),
    "binary_size": getattr(st, "st_size", None),
    "config_sha256": sha256(config_path),
    "user_unit_sha256": sha256(unit_path),
    "dropin_sha256": sha256(dropin_path),
    "main_pid": int(pid) if str(pid).isdigit() else 0,
}
Path(out).parent.mkdir(parents=True, exist_ok=True)
tmp = out + ".tmp"
Path(tmp).write_text(json.dumps(meta, indent=2) + "\n")
os.chmod(tmp, 0o600)
os.replace(tmp, out)
print(out)
PY
}

cpa_kr01_concurrency_keys() {
  echo "version asset_variant binary_sha256 binary_mtime_ns binary_size config_sha256 user_unit_sha256 dropin_sha256 main_pid"
}

cpa_kr01_metadata_changed() {
  local old_path="$1"
  local pid
  pid="$(cpa_kr01_unit_mainpid "$CPA_KR01_LIVE_UNIT")" || return 1
  python3 - "$old_path" "$CPA_KR01_LIVE_DIR" "$CPA_KR01_LIVE_BIN" \
    "${CPA_KR01_LIVE_DIR}/config.yaml" "$CPA_KR01_LIVE_UNIT_PATH" "$CPA_KR01_LIVE_DROPIN_PATH" "$pid" <<'PY'
import hashlib, json, os, sys
from pathlib import Path
old_path, live_dir, live_bin, config_path, unit_path, dropin_path, pid = sys.argv[1:8]
old = json.loads(Path(old_path).read_text())

def sha256(path):
    if os.path.islink(path) or not os.path.isfile(path):
        return None
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()

def present(path):
    return os.path.isfile(path) and not os.path.islink(path)

def read_text(path):
    if not present(path):
        return None
    return Path(path).read_text().strip()

st = os.stat(live_bin) if present(live_bin) else None
cur = {
    "version": read_text(os.path.join(live_dir, "version.txt")),
    "asset_variant": read_text(os.path.join(live_dir, "asset-variant.txt")),
    "binary_sha256": sha256(live_bin),
    "binary_mtime_ns": getattr(st, "st_mtime_ns", None),
    "binary_size": getattr(st, "st_size", None),
    "config_sha256": sha256(config_path),
    "user_unit_sha256": sha256(unit_path),
    "dropin_sha256": sha256(dropin_path),
    "main_pid": int(pid) if str(pid).isdigit() else 0,
}
keys = [
    "version", "asset_variant", "binary_sha256", "binary_mtime_ns", "binary_size",
    "config_sha256", "user_unit_sha256", "dropin_sha256", "main_pid",
]
changed = [key for key in keys if old.get(key) != cur.get(key)]
if changed:
    print("CHANGED " + ",".join(changed))
    sys.exit(2)
print("UNCHANGED")
PY
}

cpa_kr01_copy_file_mode() {
  local src="$1" dest="$2" mode="$3"
  python3 - "$src" "$dest" "$mode" <<'PY'
import os, shutil, sys
from pathlib import Path
src, dest, mode = sys.argv[1], sys.argv[2], int(sys.argv[3], 8)
if os.path.islink(src) or os.path.islink(dest):
    raise SystemExit("refusing symlink in copy")
Path(dest).parent.mkdir(parents=True, exist_ok=True)
tmp = dest + ".new"
if os.path.islink(tmp):
    raise SystemExit("refusing symlink temp path")
shutil.copyfile(src, tmp)
os.chmod(tmp, mode)
os.replace(tmp, dest)
PY
}

cpa_kr01_atomic_replace() {
  local src="$1" dest="$2" mode="${3:-0755}"
  cpa_kr01_copy_file_mode "$src" "$dest" "$mode"
}

cpa_kr01_write_text() {
  local path="$1" text="$2" mode="$3"
  printf '%s\n' "$text" >"$path" || return 1
  chmod "$mode" "$path" || return 1
}

cpa_kr01_require_nonempty() {
  local name="$1"
  local value="${2-}"
  [[ -n "$value" ]] || cpa_kr01_die "$name is required and must be nonempty"
}

cpa_kr01_require_ss() {
  command -v ss >/dev/null 2>&1 || cpa_kr01_die "ss is required for bind/PID proofs"
}

cpa_kr01_ss_lptn() {
  python3 -c 'import os, subprocess, sys
timeout = float(os.environ.get("CPA_KR01_SS_TIMEOUT", "5"))
try:
    result = subprocess.run(
        ["ss", "-lptn"],
        stdin=subprocess.DEVNULL,
        capture_output=True,
        text=True,
        timeout=timeout,
    )
except subprocess.TimeoutExpired:
    print("ERROR: ss -lptn timed out after %s seconds" % timeout, file=sys.stderr)
    raise SystemExit(1)
except FileNotFoundError:
    print("ERROR: ss not found", file=sys.stderr)
    raise SystemExit(1)
if result.returncode != 0:
    print("ERROR: ss -lptn failed", file=sys.stderr)
    raise SystemExit(1)
sys.stdout.write(result.stdout)
'
}

cpa_kr01_ss_parse_exact() {
  local host="$1" port="$2"
  python3 -c 'import sys
host, port = sys.argv[1], sys.argv[2]
matched = []
wrong = []
for line in sys.stdin.read().splitlines():
    fields = line.split()
    # ss -lptn: State Recv-Q Send-Q Local-Address:Port Peer-Address:Port Process
    if len(fields) < 4 or fields[0] != "LISTEN":
        continue
    addr, sep, got_port = fields[3].rpartition(":")
    if not sep or got_port != port:
        continue
    if addr == host:
        matched.append(line)
    else:
        wrong.append(fields[3])
if wrong:
    raise SystemExit("port " + port + " bound off " + host + ": " + ", ".join(sorted(set(wrong))))
for line in matched:
    print(line)
' "$host" "$port"
}

cpa_kr01_ss_pids_match_mainpid() {
  local lines="$1" expected_pid="$2"
  python3 -c 'import re, sys
lines, expected = sys.argv[1], sys.argv[2]
if not expected.isdigit() or int(expected) <= 0:
    raise SystemExit("main pid is not a positive integer: " + expected)
pids = set()
for line in lines.splitlines():
    pids.update(int(value) for value in re.findall(r"\bpid=(\d+)\b", line))
if pids != {int(expected)}:
    found = ",".join(str(pid) for pid in sorted(pids)) or "none"
    raise SystemExit("listener pids " + found + " != main pid " + expected)
' "$lines" "$expected_pid"
}

cpa_kr01_healthz() {
  local url="$1"
  python3 - "$url" <<'PY'
import json, sys, urllib.error, urllib.request
url = sys.argv[1]
req = urllib.request.Request(url, method="GET")
try:
    with urllib.request.urlopen(req, timeout=5) as resp:
        body = resp.read()
        status = resp.status
except urllib.error.HTTPError as e:
    print(f"http={e.code}")
    sys.exit(1)
except Exception as e:
    print(f"error={type(e).__name__}")
    sys.exit(1)
if status != 200:
    print(f"http={status}")
    sys.exit(1)
try:
    data = json.loads(body.decode())
except Exception:
    print("body=nonjson")
    sys.exit(1)
if data.get("status") != "ok":
    print("body=unexpected")
    sys.exit(1)
print("healthz=ok")
PY
}

cpa_kr01_parse_canary_keys_count() {
  python3 - "$1" <<'PY'
from pathlib import Path
import re, sys
text = Path(sys.argv[1]).read_text()
in_access = False
in_api = False
count = 0
for raw in text.splitlines():
    if raw.startswith("access:"):
        in_access = True
        continue
    if in_access and raw and not raw.startswith((" ", "\t")):
        in_access = False
        in_api = False
    if in_access and raw.strip() == "api-keys:":
        in_api = True
        continue
    if not in_api:
        continue
    stripped = raw.strip()
    if stripped.startswith("- "):
        val = stripped[2:].strip()
        if len(val) >= 2 and val[0] == val[-1] and val[0] in "\"'":
            val = val[1:-1]
        if re.fullmatch(r"sk-canary-[0-9a-f]{48}", val):
            count += 1
    elif stripped and not raw.startswith((" ", "\t")):
        in_api = False
if count != 1:
    raise SystemExit(f"expected one sk-canary key, found {count}")
print("canary-key-count=1")
PY
}

cpa_kr01_models_check() {
  local url="$1"
  local key_file="$2"
  [[ "$CPA_KR01_CHECK_MODELS" == "1" ]] || {
    echo "models=skipped"
    return 0
  }
  # Parent has not approved a live or canary /v1/models request. Parse only.
  if [[ "$url" == *":${CPA_KR01_LIVE_PORT}/"* ]]; then
    cpa_kr01_die "refusing models check against live port"
  fi
  cpa_kr01_parse_canary_keys_count "$key_file" >/dev/null
  cpa_kr01_die "CPA_KR01_CHECK_MODELS=1 is not approved; no HTTP /v1/models request sent"
}

cpa_kr01_remote_readonly_probe() {
  # Read-only facts. No config/auth/env dump.
  ssh -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=yes "${CPA_KR01_SSH_ALIAS}" 'bash -s' <<'EOS'
set +e
echo "machine_id=$(tr -d '[:space:]' </etc/machine-id 2>/dev/null)"
echo "arch=$(uname -m)"
. /etc/os-release 2>/dev/null
echo "os_id=${ID:-}"
echo "live_version=$(cat /root/cliproxyapi/version.txt 2>/dev/null)"
echo "live_variant=$(cat /root/cliproxyapi/asset-variant.txt 2>/dev/null)"
if command -v sha256sum >/dev/null; then
  echo "live_sha=$(sha256sum /root/cliproxyapi/cli-proxy-api 2>/dev/null | awk '{print $1}')"
fi
echo "installer_owner=$(grep -E '^REPO_OWNER=' /root/cliproxyapi-installer 2>/dev/null | tr -d '"')"
echo "system_unit_file=$(test -f /etc/systemd/system/cliproxyapi.service && echo present || echo absent)"
echo "system_active=$(systemctl is-active cliproxyapi.service 2>/dev/null)"
echo "system_enabled=$(systemctl is-enabled cliproxyapi.service 2>/dev/null)"
echo "user_active=$(systemctl --user is-active cliproxyapi.service 2>/dev/null)"
systemctl --user show cliproxyapi.service -p MainPID -p ActiveEnterTimestamp --no-page 2>/dev/null
echo "listen=$(ss -lptn 2>/dev/null | awk '/127.0.0.1:8317/ {print "127.0.0.1:8317"}')"
echo "canary_listen=$(ss -lptn 2>/dev/null | awk '/127.0.0.1:8318/ {print "127.0.0.1:8318"}')"
echo "canary_unit=$(systemctl --user is-active cliproxyapi-canary.service 2>/dev/null)"
EOS
}

cpa_kr01_user_systemctl() {
  python3 - "$@" <<'PY'
import subprocess, sys
try:
    result = subprocess.run(
        ["systemctl", "--user", *sys.argv[1:]],
        stdin=subprocess.DEVNULL,
        timeout=10,
    )
except subprocess.TimeoutExpired:
    print("ERROR: systemctl --user timed out after 10 seconds", file=sys.stderr)
    raise SystemExit(1)
except FileNotFoundError:
    print("ERROR: systemctl not found", file=sys.stderr)
    raise SystemExit(1)
raise SystemExit(result.returncode)
PY
}

cpa_kr01_expected_canary_exec() {
  printf '%s --config %s --local-model' "$CPA_KR01_CANARY_BIN" "$CPA_KR01_CANARY_DIR/config.yaml"
}

cpa_kr01_write_canary_unit() {
  local unit_path="$1"
  mkdir -p "$(dirname "$unit_path")"
  cat >"$unit_path" <<EOF
[Unit]
Description=CLIProxyAPI canary (isolated loopback)
After=network.target

[Service]
Type=simple
WorkingDirectory=$CPA_KR01_CANARY_DIR
Environment=HOME=$CPA_KR01_CANARY_DIR
Environment=XDG_CONFIG_HOME=$CPA_KR01_CANARY_DIR/.config
Environment=XDG_DATA_HOME=$CPA_KR01_CANARY_DIR/.local/share
UnsetEnvironment=GITHUB_TOKEN HOME_JWT home_jwt DEPLOY
UnsetEnvironment=PGSTORE_DSN pgstore_dsn PGSTORE_SCHEMA pgstore_schema PGSTORE_LOCAL_PATH pgstore_local_path
UnsetEnvironment=GITSTORE_GIT_URL gitstore_git_url GITSTORE_GIT_USERNAME gitstore_git_username GITSTORE_GIT_TOKEN gitstore_git_token GITSTORE_LOCAL_PATH gitstore_local_path GITSTORE_GIT_BRANCH gitstore_git_branch
UnsetEnvironment=OBJECTSTORE_ENDPOINT objectstore_endpoint OBJECTSTORE_ACCESS_KEY objectstore_access_key OBJECTSTORE_SECRET_KEY objectstore_secret_key OBJECTSTORE_BUCKET objectstore_bucket OBJECTSTORE_LOCAL_PATH objectstore_local_path
PrivateTmp=true
ExecStart=$(cpa_kr01_expected_canary_exec)
Restart=no

[Install]
WantedBy=default.target
EOF
  chmod 0644 "$unit_path"
}

cpa_kr01_live_already_pinned() {
  local version sha recorded
  recorded="${CPA_KR01_RECORDED_BIN_SHA}"
  [[ -f "$recorded" ]] || return 1
  recorded="$(tr -d '[:space:]' <"$recorded")"
  [[ "$recorded" =~ ^[0-9a-f]{64}$ ]] || return 1
  version="$(tr -d '[:space:]' <"$CPA_KR01_LIVE_DIR/version.txt" 2>/dev/null || true)"
  [[ "$version" == "$CPA_KR01_PIN_VERSION" ]] || return 1
  sha="$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")"
  [[ "$sha" == "$recorded" ]] || return 1
  return 0
}

cpa_kr01_listen_lines() {
  local host="$1" port="$2"
  cpa_kr01_require_ss
  cpa_kr01_ss_lptn | cpa_kr01_ss_parse_exact "$host" "$port"
}

cpa_kr01_port_free() {
  local host="$1" port="$2" lines
  lines="$(cpa_kr01_listen_lines "$host" "$port")" || return 1
  [[ -z "$lines" ]]
}

cpa_kr01_pid_exe_matches() {
  local pid="$1" expected="$2"
  python3 - "$pid" "$expected" <<'PY'
import os, sys
pid, expected = sys.argv[1], sys.argv[2]
link = os.readlink(f"/proc/{pid}/exe")
got = os.path.realpath(link.split("\x00")[0].replace(" (deleted)", ""))
want = os.path.realpath(expected)
if got != want:
    raise SystemExit(f"pid {pid} exe {got} != {want}")
print(f"exe={got}")
PY
}

cpa_kr01_wait_ready() {
  local host="$1" port="$2" unit="$3" expected_bin="$4"
  local i pid lines n
  cpa_kr01_require_ss
  command -v systemctl >/dev/null 2>&1 || return 1
  i=0
  while [[ "$i" -lt "$CPA_KR01_READY_TRIES" ]]; do
    pid="$(cpa_kr01_unit_mainpid "$unit")"
    if [[ "$pid" =~ ^[0-9]+$ ]] && (( 10#$pid > 0 )) \
      && cpa_kr01_pid_exe_matches "$pid" "$expected_bin" >/dev/null 2>&1 \
      && lines="$(cpa_kr01_ss_lptn | cpa_kr01_ss_parse_exact "$host" "$port")" \
      && n="$(printf '%s\n' "$lines" | sed '/^$/d' | wc -l | tr -d ' ')" \
      && [[ "$n" == "1" ]] \
      && cpa_kr01_ss_pids_match_mainpid "$lines" "$pid" \
      && cpa_kr01_healthz "http://${host}:${port}/healthz" >/dev/null 2>&1; then
      echo "ready host=${host} port=${port} pid=${pid}"
      return 0
    fi
    python3 -c 'import sys,time; time.sleep(int(sys.argv[1])/1000)' "$CPA_KR01_READY_DELAY_MS"
    i=$((i + 1))
  done
  echo "ERROR: readiness failed for ${host}:${port} unit ${unit}" >&2
  return 1
}

cpa_kr01_canary_unit_is_ours() {
  [[ -f "$CPA_KR01_CANARY_UNIT_PATH" ]] || return 1
  grep -Fq "ExecStart=$(cpa_kr01_expected_canary_exec)" "$CPA_KR01_CANARY_UNIT_PATH"
}

cpa_kr01_stop_owned_canary() {
  if [[ -e "$CPA_KR01_CANARY_UNIT_PATH" ]] && [[ ! -f "$CPA_KR01_CANARY_UNIT_PATH" ]]; then
    echo "ERROR: unknown canary unit path type" >&2
    return 1
  fi
  if [[ -f "$CPA_KR01_CANARY_UNIT_PATH" ]] && ! cpa_kr01_canary_unit_is_ours; then
    echo "ERROR: unknown canary unit; will not stop it" >&2
    return 1
  fi
  if [[ ! -f "$CPA_KR01_CANARY_UNIT_PATH" ]]; then
    cpa_kr01_port_free "127.0.0.1" "$CPA_KR01_CANARY_PORT" || {
      echo "ERROR: loopback ${CPA_KR01_CANARY_PORT} occupied by unknown process" >&2
      return 1
    }
    return 0
  fi
  command -v systemctl >/dev/null 2>&1 || {
    echo "ERROR: systemctl required to stop owned canary" >&2
    return 1
  }
  if ! cpa_kr01_user_systemctl stop "$CPA_KR01_CANARY_UNIT"; then
    echo "ERROR: canary stop failed" >&2
    return 1
  fi
  local active enabled
  if ! active="$(cpa_kr01_read_is_active --user is-active "$CPA_KR01_CANARY_UNIT")"; then
    echo "ERROR: cannot determine canary unit state after stop" >&2
    return 1
  fi
  if ! cpa_kr01_unit_stopped_state "$active"; then
    echo "ERROR: canary unit state is ${active} after stop" >&2
    return 1
  fi
  cpa_kr01_port_free "127.0.0.1" "$CPA_KR01_CANARY_PORT" || {
    echo "ERROR: canary port still occupied after stop" >&2
    return 1
  }
  if ! enabled="$(cpa_kr01_read_is_enabled --user is-enabled "$CPA_KR01_CANARY_UNIT")"; then
    echo "ERROR: cannot determine canary unit enablement after stop" >&2
    return 1
  fi
  case "$enabled" in
    enabled|enabled-runtime)
      cpa_kr01_user_systemctl disable "$CPA_KR01_CANARY_UNIT" || return 1
      ;;
    disabled|disabled-runtime|static|alias|generated|transient|indirect) ;;
    *)
      echo "ERROR: unsupported canary enablement state ${enabled}" >&2
      return 1
      ;;
  esac
  cpa_kr01_log "owned canary stopped"
}

cpa_kr01_stop_live_verified() {
  command -v systemctl >/dev/null 2>&1 || {
    echo "ERROR: systemctl required to stop live unit" >&2
    return 1
  }
  cpa_kr01_require_ss
  if ! cpa_kr01_user_systemctl stop "$CPA_KR01_LIVE_UNIT"; then
    cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || true
    echo "ERROR: live stop failed; start attempted" >&2
    return 1
  fi
  local active pid
  if ! active="$(cpa_kr01_read_is_active --user is-active "$CPA_KR01_LIVE_UNIT")"; then
    cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || true
    echo "ERROR: cannot determine live unit state after stop; start attempted" >&2
    return 1
  fi
  if ! cpa_kr01_unit_stopped_state "$active"; then
    cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || true
    echo "ERROR: live unit state is ${active} after stop; start attempted" >&2
    return 1
  fi
  if ! pid="$(cpa_kr01_unit_mainpid "$CPA_KR01_LIVE_UNIT")"; then
    cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || true
    echo "ERROR: cannot read live MainPID after stop; start attempted" >&2
    return 1
  fi
  if [[ "$pid" != "0" && -n "$pid" ]]; then
    cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || true
    echo "ERROR: live still running after stop; start attempted" >&2
    return 1
  fi
  if ! cpa_kr01_port_free "127.0.0.1" "$CPA_KR01_LIVE_PORT"; then
    cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || true
    echo "ERROR: live port still occupied after stop; start attempted" >&2
    return 1
  fi
}

cpa_kr01_canary_preflight() {
  local lines="" preflight_out="" ss_out=""
  cpa_kr01_require_ss
  cpa_kr01_refuse_symlink "$CPA_KR01_CANARY_DIR" || cpa_kr01_die "canary dir symlink check failed"
  cpa_kr01_refuse_symlink "$CPA_KR01_CANARY_BIN" || cpa_kr01_die "canary binary symlink check failed"
  if ! ss_out="$(cpa_kr01_ss_lptn)"; then
    cpa_kr01_die "ss -lptn failed during canary preflight"
  fi
  if ! lines="$(printf '%s\n' "$ss_out" | cpa_kr01_ss_parse_exact "127.0.0.1" "$CPA_KR01_CANARY_PORT")"; then
    cpa_kr01_die "canary port bound off 127.0.0.1"
  fi
  if ! preflight_out="$(python3 - "$CPA_KR01_CANARY_DIR" "$CPA_KR01_CANARY_OWNED_MARKER" \
    "$CPA_KR01_CANARY_UNIT_PATH" "$(cpa_kr01_expected_canary_exec)" <<'PY'
import os, sys
from pathlib import Path
canary_dir, marker, unit_path, expected_exec = sys.argv[1:5]
if os.path.islink(canary_dir):
    raise SystemExit("canary dir is a symlink")
if os.path.lexists(unit_path) and os.path.islink(unit_path):
    raise SystemExit("canary unit path is a symlink")
if os.path.isfile(unit_path):
    text = Path(unit_path).read_text()
    if f"ExecStart={expected_exec}" not in text:
        raise SystemExit("existing canary unit ExecStart is not this tooling")
    print("unit-ours")
elif os.path.lexists(unit_path):
    raise SystemExit("existing unknown canary unit path")
else:
    print("unit-absent")
if os.path.isdir(canary_dir):
    if not os.path.isfile(marker):
        leftover = [name for name in os.listdir(canary_dir) if name not in (".", "..")]
        if leftover:
            raise SystemExit("canary dir exists without ownership marker")
        print("dir-empty")
    else:
        print("dir-ours")
elif os.path.lexists(canary_dir):
    raise SystemExit("canary path exists and is not a directory")
else:
    print("dir-absent")
PY
  )"; then
    cpa_kr01_die "canary preflight safety checks failed"
  fi
  printf '%s\n' "$preflight_out"
  if [[ -n "$lines" ]] && ! cpa_kr01_canary_unit_is_ours; then
    cpa_kr01_die "loopback canary port occupied by unknown process"
  fi
  if [[ -n "$lines" ]]; then
    echo "port-occupied-ours"
  else
    echo "port-free"
  fi
}

cpa_kr01_restore_optional() {
  local src="$1" dest="$2" present_flag="$3" mode="$4"
  if [[ "$present_flag" == "true" ]]; then
    [[ -f "$src" ]] || return 1
    cpa_kr01_copy_file_mode "$src" "$dest" "$mode"
  else
    rm -f "$dest"
  fi
}

cpa_kr01_write_canary_ok() {
  python3 - "$1" "$CPA_KR01_PIN_VERSION" "$2" "${CPA_KR01_STATE_DIR}/live-at-canary.json" <<'PY'
import hashlib, json, os, time, sys
from pathlib import Path
out, version, sha, snap = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
h = hashlib.sha256(Path(snap).read_bytes()).hexdigest()
payload = {
    "version": version,
    "binary_sha256": sha,
    "captured_at_unix": int(time.time()),
    "live_snapshot": snap,
    "live_snapshot_sha256": h,
}
tmp = out + ".tmp"
Path(tmp).write_text(json.dumps(payload) + "\n")
os.chmod(tmp, 0o600)
os.replace(tmp, out)
PY
}

cpa_kr01_promote_apply() {
  cpa_kr01_failpoint atomic_replace || return 1
  cpa_kr01_atomic_replace "$CPA_KR01_CANARY_BIN" "$CPA_KR01_LIVE_BIN" 0755 || return 1
  cpa_kr01_failpoint write_version || return 1
  cpa_kr01_write_text "${CPA_KR01_LIVE_DIR}/version.txt" "$CPA_KR01_PIN_VERSION" 0644 || return 1
  cpa_kr01_failpoint write_variant || return 1
  cpa_kr01_write_text "${CPA_KR01_LIVE_DIR}/asset-variant.txt" "$CPA_KR01_PIN_ASSET_VARIANT" 0644 || return 1
  cpa_kr01_failpoint record_sha || return 1
  cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN" >"$CPA_KR01_RECORDED_BIN_SHA" || return 1
  chmod 0600 "$CPA_KR01_RECORDED_BIN_SHA" || return 1
  cpa_kr01_failpoint start || return 1
  cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || return 1
  cpa_kr01_failpoint health || return 1
  cpa_kr01_wait_ready "127.0.0.1" "$CPA_KR01_LIVE_PORT" "$CPA_KR01_LIVE_UNIT" "$CPA_KR01_LIVE_BIN" || return 1
  cpa_kr01_failpoint identity || return 1
  cpa_kr01_probe_identity "$CPA_KR01_LIVE_BIN" "$CPA_KR01_PIN_VERSION" || return 1
  return 0
}

cpa_kr01_rollback_inner() {
  local snap="" present_version present_variant expect_version meta_sha file_sha
  [[ -f "${CPA_KR01_STATE_DIR}/latest-rollback" ]] || {
    echo "ERROR: no rollback pointer" >&2
    return 1
  }
  snap="$(tr -d '[:space:]' <"${CPA_KR01_STATE_DIR}/latest-rollback")"
  [[ -n "$snap" && -f "${snap}/cli-proxy-api" && -f "${snap}/metadata.json" ]] || {
    echo "ERROR: rollback snapshot incomplete" >&2
    return 1
  }
  meta_sha="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("binary_sha256") or "")' "${snap}/metadata.json")"
  file_sha="$(cpa_kr01_sha256 "${snap}/cli-proxy-api")"
  [[ -n "$meta_sha" && "$meta_sha" == "$file_sha" ]] || {
    echo "ERROR: rollback binary sha does not match snapshot metadata" >&2
    return 1
  }
  present_version="$(python3 -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1])).get("version_present")))' "${snap}/metadata.json")"
  present_variant="$(python3 -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1])).get("variant_present")))' "${snap}/metadata.json")"
  expect_version="$(python3 -c 'import json,sys; v=json.load(open(sys.argv[1])).get("version"); print(v or "")' "${snap}/metadata.json")"
  if ! cpa_kr01_stop_live_verified; then
    echo "ERROR: rollback could not stop live unit cleanly" >&2
    return 1
  fi
  cpa_kr01_atomic_replace "${snap}/cli-proxy-api" "$CPA_KR01_LIVE_BIN" 0755 || return 1
  cpa_kr01_restore_optional "${snap}/version.txt" "${CPA_KR01_LIVE_DIR}/version.txt" "$present_version" 0644 || return 1
  cpa_kr01_restore_optional "${snap}/asset-variant.txt" "${CPA_KR01_LIVE_DIR}/asset-variant.txt" "$present_variant" 0644 || return 1
  cpa_kr01_user_systemctl start "$CPA_KR01_LIVE_UNIT" || {
    echo "ERROR: rollback start failed" >&2
    return 1
  }
  cpa_kr01_wait_ready "127.0.0.1" "$CPA_KR01_LIVE_PORT" "$CPA_KR01_LIVE_UNIT" "$CPA_KR01_LIVE_BIN" || {
    echo "ERROR: rollback readiness failed" >&2
    return 1
  }
  if [[ -n "$expect_version" ]]; then
    cpa_kr01_probe_identity "$CPA_KR01_LIVE_BIN" "$expect_version" || {
      echo "ERROR: rollback identity failed" >&2
      return 1
    }
  fi
  cpa_kr01_log "rollback verified from ${snap}"
  return 0
}

cpa_kr01_require_canary_ok() {
  python3 - "${CPA_KR01_STATE_DIR}/canary-ok" "$CPA_KR01_PIN_VERSION" "$CPA_KR01_CANARY_BIN" \
    "$CPA_KR01_RECORDED_BIN_SHA" "$CPA_KR01_CANARY_MAX_AGE_SEC" "${CPA_KR01_STATE_DIR}/live-at-canary.json" <<'PY'
import hashlib, json, os, time, sys
from pathlib import Path
ok_path, version, canary_bin, recorded_path, max_age, snap = sys.argv[1:7]
if not os.path.isfile(ok_path):
    raise SystemExit("canary-ok missing")
if not os.path.isfile(snap):
    raise SystemExit("live-at-canary snapshot missing")
if not os.path.isfile(recorded_path):
    raise SystemExit("recorded pinned binary hash missing")
ok = json.loads(Path(ok_path).read_text())
if ok.get("version") != version:
    raise SystemExit("canary-ok version mismatch")
age = int(time.time()) - int(ok.get("captured_at_unix") or 0)
if age < 0 or age > int(max_age):
    raise SystemExit("canary-ok stale or future timestamp")
recorded = Path(recorded_path).read_text().strip()
if recorded != ok.get("binary_sha256"):
    raise SystemExit("canary-ok hash does not match recorded pin")
h = hashlib.sha256()
with open(canary_bin, "rb") as f:
    for chunk in iter(lambda: f.read(1024 * 1024), b""):
        h.update(chunk)
if h.hexdigest() != recorded:
    raise SystemExit("canary binary hash does not match recorded pin")
frozen = ok.get("live_snapshot_sha256")
if not frozen:
    raise SystemExit("canary-ok missing live snapshot content hash")
snap_hash = hashlib.sha256(Path(snap).read_bytes()).hexdigest()
if snap_hash != frozen:
    raise SystemExit("live-at-canary snapshot content hash mismatch")
print("canary-ok-valid")
PY
}
