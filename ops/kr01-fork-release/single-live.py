#!/usr/bin/env python3
"""One existing user-systemd service; no installer, canary, or unit creation."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import time

LIVE = Path("/root/cliproxyapi")
OPS = Path("/root/cliproxyapi-ops")
UNIT = "cliproxyapi.service"
UNIT_PATH = Path("/root/.config/systemd/user/cliproxyapi.service")
DROPIN = Path(str(UNIT_PATH) + ".d/plugin-store.conf")


def need(value, reason):
    if not value:
        raise RuntimeError(reason)


def sha(path):
    need(path.is_file() and not path.is_symlink(), "expected regular file")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def command(args, timeout=10):
    return subprocess.check_output(args, timeout=timeout, stderr=subprocess.DEVNULL, text=True).strip()


def identity(binary, version, commit=None):
    result = subprocess.run([str(binary), "--version"], capture_output=True, text=True,
                            timeout=5, cwd="/", env={"PATH": "/usr/bin:/bin", "HOME": "/nonexistent"})
    match = re.search(r"CLIProxyAPI Version: ([^,]+), Commit: ([^,]+), BuiltAt: ([^\n]+)", result.stdout)
    need(result.returncode in (0, 2) and match and match[1] == version, "binary version probe failed")
    if commit is not None:
        need(match[2] == commit, "binary commit probe failed")
    return match[2]


def protected():
    paths = [LIVE / "config.yaml", LIVE / ".env.plugin-store", UNIT_PATH, DROPIN]
    paths += sorted((LIVE / "plugins").rglob("*"))
    result = {}
    for path in paths:
        need(not path.is_symlink(), "protected symlink refused")
        if path.is_dir():
            continue
        result[str(path)] = sha(path)
    return result


def processes():
    found = []
    for proc in Path("/proc").iterdir():
        if not proc.name.isdigit():
            continue
        try:
            exe = os.readlink(proc / "exe")
            name = Path(exe.removesuffix(" (deleted)")).name
            if name in ("cli-proxy-api", "cpa-canary"):
                found.append((int(proc.name), exe))
        except (FileNotFoundError, PermissionError, ProcessLookupError):
            continue
    return found


def atomic_copy(source, target, mode):
    need(not target.is_symlink() and not target.with_suffix(".pipeline-new").exists(), "unsafe replacement path")
    temp = target.with_suffix(".pipeline-new")
    with source.open("rb") as src, temp.open("xb") as dest:
        shutil.copyfileobj(src, dest)
        dest.flush()
        os.fsync(dest.fileno())
    temp.chmod(mode)
    os.replace(temp, target)


def write_state(path, state):
    temp = path.with_suffix(".new")
    with temp.open("w") as stream:
        json.dump(state, stream, sort_keys=True)
        stream.write("\n")
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(temp, path)


class Transaction:
    def __init__(self, bundle):
        self.bundle = bundle
        self.manifest = json.loads((bundle / "manifest.json").read_text())
        self.binary = LIVE / "cli-proxy-api"
        self.state_path = OPS / "state/single-live.json"

    def legacy(self, expression):
        script = 'source "$1"; cpa_kr01_paths_init; ' + expression
        runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
        bus = os.environ.get("DBUS_SESSION_BUS_ADDRESS") or f"unix:path={runtime}/bus"
        subprocess.run(["bash", "-euc", script, "pipeline", str(self.bundle / "legacy.inc.sh")],
                       check=True, timeout=180,
                       env={"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/root",
                            "XDG_RUNTIME_DIR": runtime, "DBUS_SESSION_BUS_ADDRESS": bus})

    def single(self):
        self.legacy('cpa_kr01_refuse_active_system_unit; cpa_kr01_port_free 127.0.0.1 8318; '
                    'cpa_kr01_wait_ready 127.0.0.1 8317 cliproxyapi.service /root/cliproxyapi/cli-proxy-api')
        pid = int(command(["systemctl", "--user", "show", UNIT, "-p", "MainPID", "--value"]))
        need(processes() == [(pid, str(self.binary))], "single exact live process required")
        with open(f"/proc/{pid}/exe", "rb") as loaded:
            need(hashlib.file_digest(loaded, "sha256").hexdigest() == sha(self.binary),
                 "loaded executable differs from disk")

    def stopped(self):
        self.legacy('cpa_kr01_stop_live_verified')
        need(processes() == [], "CPA process survived verified stop")

    def start(self):
        command(["systemctl", "--user", "start", UNIT])
        self.single()

    def preflight(self):
        m = self.manifest
        need(m["repository"] == "karlorz/CLIProxyAPI" and m["schema"] == 1 and
             re.fullmatch(r"v\d+\.\d+\.\d+-\d+", m["tag"]) and
             re.fullmatch(r"[0-9a-f]{40}", m["source_sha"]) and
             m["architecture"] == "aarch64" and m["variant"] == "default", "invalid manifest")
        need((self.bundle / "identity").read_text().strip() and
             Path("/etc/machine-id").read_text().strip() == (self.bundle / "identity").read_text().strip(),
             "machine identity mismatch")
        need(command(["uname", "-m"]) == "aarch64" and
             "ID=debian" in Path("/etc/os-release").read_text().splitlines(), "platform mismatch")
        for path in (LIVE, OPS, OPS / "state", OPS / "rollbacks", UNIT_PATH.parent, DROPIN.parent, LIVE / "plugins"):
            need(path.is_dir() and not path.is_symlink() and path.resolve() == path, "unsafe host directory")
        need(command(["systemctl", "--user", "show", UNIT, "-p", "FragmentPath", "--value"]) == str(UNIT_PATH), "unit path mismatch")
        need(command(["systemctl", "--user", "show", UNIT, "-p", "DropInPaths", "--value"]) == str(DROPIN), "unexpected drop-ins")
        need(command(["systemctl", "--user", "show", UNIT, "-p", "WorkingDirectory", "--value"]) == str(LIVE), "working directory mismatch")
        execution = command(["systemctl", "--user", "show", UNIT, "-p", "ExecStart", "--value"])
        need(f"path={self.binary} ; argv[]={self.binary} ;" in execution and execution.count("path=") == 1,
             "unit command mismatch")
        need((LIVE / "asset-variant.txt").read_text().strip() == "default", "live variant mismatch")
        need(sha(self.bundle / "candidate") == m["binary_sha256"], "candidate checksum mismatch")
        self.bundle.joinpath("candidate").chmod(0o755)
        identity(self.bundle / "candidate", m["tag"][1:], m["source_sha"])
        self.single()

    def apply(self):
        self.preflight()
        m = self.manifest
        self.state_path.parent.mkdir(mode=0o700, exist_ok=True)
        need(not self.state_path.is_symlink(), "unsafe state")
        prior = json.loads(self.state_path.read_text()) if self.state_path.exists() else None
        if prior:
            need(prior["status"] == "success", "unsettled prior transaction requires operator review")
            if prior["run_number"] == m["run_number"]:
                need(prior["manifest"] == m and sha(self.binary) == m["binary_sha256"], "replay differs")
                print("already deployed; single-instance health verified")
                return
            need(prior["run_number"] < m["run_number"], "stale release replay")
        preserved = protected()
        old_version = (LIVE / "version.txt").read_text().strip()
        need(re.fullmatch(r"\d+\.\d+\.\d+-\d+", old_version), "unrecognized live version")
        version_key = lambda value: tuple(int(part) for part in re.split(r"[.-]", value))
        need(version_key(m["tag"][1:]) > version_key(old_version), "same-version replacement or downgrade refused")
        old_commit = identity(self.binary, old_version)
        old_sha = sha(self.binary)
        need(shutil.disk_usage(LIVE).free > self.binary.stat().st_size * 3 + 100_000_000, "insufficient rollback space")
        snapshot = OPS / "rollbacks" / f"single-live-{m['run_id']}-{m['run_attempt']}"
        snapshot.mkdir(mode=0o700, parents=True, exist_ok=False)
        hashes = {}
        for name in ("cli-proxy-api", "version.txt", "asset-variant.txt"):
            source = LIVE / name
            need(not source.is_symlink(), "snapshot symlink refused")
            shutil.copy2(source, snapshot / name)
            hashes[name] = sha(snapshot / name)
            need(hashes[name] == sha(source), "snapshot changed during copy")
        state = dict(status="prepared", run_number=m["run_number"], manifest=m,
                     snapshot=str(snapshot), snapshot_hashes=hashes,
                     protected=preserved, old_version=old_version, old_commit=old_commit)
        write_state(snapshot / "receipt.json", state)
        receipt_hash = sha(snapshot / "receipt.json")
        write_state(self.state_path, state)
        changed = False
        try:
            need(protected() == preserved and sha(self.binary) == old_sha, "pre-stop drift")
            self.single()
            changed = True
            self.stopped()
            need(protected() == preserved, "protected files drifted before replace")
            atomic_copy(self.bundle / "candidate", self.binary, 0o755)
            for name, text in (("version.txt", m["tag"][1:]), ("asset-variant.txt", "default")):
                source = self.bundle / name
                source.write_text(text + "\n")
                atomic_copy(source, LIVE / name, 0o644)
            self.start()
            identity(self.binary, m["tag"][1:], m["source_sha"])
            need(sha(self.binary) == m["binary_sha256"] and protected() == preserved, "post-start content drift")
            state["status"] = "success"
            write_state(self.state_path, state)
            print("deployment verified: exact binary, version, health, one process and listener")
        except BaseException:
            if changed:
                # Once recovery begins, bounded commands finish independently of SSH disconnects.
                signal.signal(signal.SIGTERM, signal.SIG_IGN)
                signal.signal(signal.SIGINT, signal.SIG_IGN)
                try:
                    need(sha(snapshot / "receipt.json") == receipt_hash, "rollback receipt changed")
                    need(all(sha(snapshot / name) == value for name, value in hashes.items()), "rollback snapshot changed")
                    self.stopped()
                    for name in hashes:
                        atomic_copy(snapshot / name, LIVE / name, 0o755 if name == "cli-proxy-api" else 0o644)
                    self.start()
                    identity(self.binary, old_version, old_commit)
                    need(sha(self.binary) == old_sha and protected() == preserved, "rollback preservation proof failed")
                    state["status"] = "rolled-back"
                    write_state(self.state_path, state)
                    print("rollback verified: original bytes, identity, health and single instance", file=sys.stderr)
                except BaseException:
                    state["status"] = "rollback-unverified"
                    write_state(self.state_path, state)
                    raise RuntimeError("rollback unverified; operator recovery required")
            raise


def main(bundle):
    os.umask(0o077)
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
    def interrupted(_signum, _frame):
        raise RuntimeError("transaction interrupted")
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGINT, interrupted)
    need(OPS.is_dir() and not OPS.is_symlink(), "existing ops directory required")
    lock = OPS / "upgrade.lock.d"
    lock.mkdir(mode=0o700)
    try:
        Transaction(bundle).apply()
    finally:
        lock.rmdir()


if __name__ == "__main__":
    try:
        main(Path(sys.argv[1]))
    except BaseException as error:
        print(f"ERROR: {error}", file=sys.stderr)
        sys.exit(1)
