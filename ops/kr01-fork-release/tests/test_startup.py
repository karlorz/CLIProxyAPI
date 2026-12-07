"""Actual Python/start/legacy-wait boundary with deterministic OS probe fixtures."""
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from test_pipeline import ROOT, live


class StartupBoundaryTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.live_dir = self.root / "live"
        self.bundle = self.root / "bundle"
        self.ops = self.root / "ops"
        self.bin_dir = self.root / "bin"
        for directory in (self.live_dir, self.bundle, self.ops, self.bin_dir):
            directory.mkdir()
        self.binary = self.live_dir / "cli-proxy-api"
        self.binary.write_bytes(b"old-executable")
        (self.live_dir / "version.txt").write_text("8.1.15-0\n")
        (self.live_dir / "asset-variant.txt").write_text("default\n")
        (self.bundle / "candidate").write_bytes(b"new-executable")
        manifest = dict(tag="v8.1.99-0", source_sha="a" * 40, run_id=42, run_attempt=1,
                        run_number=10, binary_sha256=live.sha(self.bundle / "candidate"))
        (self.bundle / "manifest.json").write_text(json.dumps(manifest))
        self.state = self.root / "probe.json"
        self.save(dict(polls=0, starts=0, stops=0, running=False, mode="delayed"))
        self.pid = os.getpid()
        script = f'''#!{sys.executable}
import json, sys
from pathlib import Path
state = Path({str(self.state)!r})
s = json.loads(state.read_text())
args = sys.argv[1:]
code = 0
if 'start' in args:
    s.update(starts=s['starts'] + 1, running=True, polls=0)
elif 'stop' in args:
    s.update(stops=s['stops'] + 1, running=False, polls=0)
elif 'is-active' in args:
    active = '--user' not in args and s.get('system_active', False)
    print('active' if active else 'inactive')
    code = 0 if active else 3
elif 'show' in args:
    s['polls'] += 1
    ready = s['running'] and s['polls'] > 2 and s['mode'] != 'timeout'
    print({self.pid} if ready else 0)
else:
    code = 1
state.write_text(json.dumps(s))
sys.exit(code)
'''
        (self.bin_dir / "systemctl").write_text(script)
        (self.bin_dir / "systemctl").chmod(0o755)
        (self.bin_dir / "ss").write_text(f'''#!{sys.executable}
import json
from pathlib import Path
s = json.loads(Path({str(self.state)!r}).read_text())
if s['running']:
    pid = {self.pid} + (1 if s['mode'] == 'wrong-listener' else 0)
    print('LISTEN 0 4096 127.0.0.1:8317 0.0.0.0:* users:(("python",pid=%s,fd=3))' % pid)
if s.get('canary', False):
    print('LISTEN 0 4096 127.0.0.1:8318 0.0.0.0:* users:(("other",pid=9,fd=3))')
''')
        (self.bin_dir / "ss").chmod(0o755)
        helper = (ROOT / "lib/cpa-kr01-release.inc.sh").read_text()
        # Only the health transport is simulated; the original retry and PID/ss checks execute.
        helper += f'''\ncpa_kr01_healthz() {{
  python3 -c 'import json,sys; s=json.load(open(sys.argv[1])); sys.exit(0 if s["polls"] > 3 else 1)' '{self.state}'
}}
'''
        (self.bundle / "legacy.inc.sh").write_text(helper)
        self.real_run = subprocess.run
        self.real_open = open
        self.tx = live.Transaction(self.bundle)
        self.tx.preflight = lambda: None
        self.add_patch(patch.object(live, "LIVE", self.live_dir))
        self.add_patch(patch.object(live, "OPS", self.ops))
        # Transaction paths are bound at construction.
        self.tx.binary = self.binary
        self.tx.state_path = self.ops / "state/single-live.json"
        self.add_patch(patch.object(live.subprocess, "run", side_effect=self.run_boundary))
        self.add_patch(patch.object(live, "processes", side_effect=self.processes))
        self.add_patch(patch("builtins.open", side_effect=self.open_loaded))
        self.add_patch(patch.object(live, "identity", return_value="old-commit"))
        self.add_patch(patch.object(live, "protected", return_value={"config": "same", "plugin": "same"}))

    def add_patch(self, item):
        item.start()
        self.addCleanup(item.stop)

    def save(self, value):
        self.state.write_text(json.dumps(value))

    def read(self):
        return json.loads(self.state.read_text())

    def configure(self, **values):
        state = self.read()
        state.update(values)
        self.save(state)

    def run_boundary(self, args, **kwargs):
        if args[0] == "bash":
            env = kwargs["env"].copy()
            env.update(PATH=str(self.bin_dir) + os.pathsep + env["PATH"],
                       CPA_KR01_READY_TRIES="5", CPA_KR01_READY_DELAY_MS="0")
            kwargs["env"] = env
            args = list(args)
            # The legacy /proc check proves a real process executable in this fixture.
            args[2] = args[2].replace("/root/cliproxyapi/cli-proxy-api", os.path.realpath(sys.executable))
        return self.real_run(args, **kwargs)

    def processes(self):
        state = self.read()
        if not state["running"] or state["polls"] <= 2:
            return []
        executable = str(self.binary)
        if state["mode"] == "wrong-executable":
            executable += "-other"
        entries = [(self.pid, executable)]
        if state["mode"] == "extra-process":
            entries.append((self.pid + 1, executable))
        return entries

    def open_loaded(self, path, *args, **kwargs):
        if str(path) == f"/proc/{self.pid}/exe":
            if self.read()["mode"] == "wrong-hash":
                return io.BytesIO(b"different-loaded-executable")
            return self.real_open(self.binary, *args, **kwargs)
        return self.real_open(path, *args, **kwargs)

    def start_path(self):
        with patch.dict(os.environ, {"PATH": str(self.bin_dir) + os.pathsep + os.environ["PATH"]}):
            self.tx.start()

    def test_delayed_pid_and_health_then_strict_single_success(self):
        self.start_path()
        state = self.read()
        self.assertGreaterEqual(state["polls"], 4)
        self.assertEqual(state["starts"], 1)
        self.assertEqual(self.processes(), [(self.pid, str(self.binary))])

    def legacy_env(self, runtime_env):
        seen = {}
        def capture(args, **kwargs):
            seen.update(kwargs["env"])
            return subprocess.CompletedProcess(args, 0)
        with patch.dict(os.environ, runtime_env), patch.object(live.subprocess, "run", side_effect=capture):
            for name in ("XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"):
                if name not in runtime_env:
                    os.environ.pop(name, None)
            self.tx.legacy("true")
        return seen

    def test_legacy_helpers_receive_runtime_user_bus_environment(self):
        seen = self.legacy_env({"XDG_RUNTIME_DIR": "/run/user/1234", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1234/custom"})
        self.assertEqual(seen["XDG_RUNTIME_DIR"], "/run/user/1234")
        self.assertEqual(seen["DBUS_SESSION_BUS_ADDRESS"], "unix:path=/run/user/1234/custom")

    def test_legacy_helpers_default_user_bus_environment_from_uid(self):
        seen = self.legacy_env({})
        runtime = f"/run/user/{os.getuid()}"
        self.assertEqual(seen["XDG_RUNTIME_DIR"], runtime)
        self.assertEqual(seen["DBUS_SESSION_BUS_ADDRESS"], f"unix:path={runtime}/bus")

    def test_readiness_timeout_stops_before_final_identity(self):
        self.configure(mode="timeout")
        with patch.object(live, "processes") as final_processes:
            with self.assertRaises(subprocess.CalledProcessError):
                self.start_path()
            final_processes.assert_not_called()
        self.assertEqual(self.read()["polls"], 5)

    def test_wrong_listener_pid_rejected_by_real_legacy_wait(self):
        self.configure(mode="wrong-listener")
        with self.assertRaises(subprocess.CalledProcessError):
            self.start_path()
        self.assertEqual(self.read()["polls"], 5)

    def test_wrong_executable_extra_process_and_loaded_hash_rejected(self):
        for mode in ("wrong-executable", "extra-process", "wrong-hash"):
            with self.subTest(mode=mode):
                self.configure(mode=mode)
                with self.assertRaises(RuntimeError):
                    self.start_path()

    def test_system_unit_and_canary_invariants_remain_required(self):
        for values in (dict(system_active=True, canary=False), dict(system_active=False, canary=True)):
            with self.subTest(values=values):
                self.configure(**values)
                with self.assertRaises(subprocess.CalledProcessError):
                    self.start_path()

    def test_failed_candidate_wait_then_delayed_verified_rollback(self):
        self.configure(running=True, polls=4)
        original_command = live.command
        def command(args, timeout=10):
            if "start" in args:
                if self.read()["starts"] == 0:
                    self.configure(mode="timeout")
                else:
                    self.configure(mode="delayed")
            return original_command(args, timeout)
        with patch.dict(os.environ, {"PATH": str(self.bin_dir) + os.pathsep + os.environ["PATH"]}), \
                patch.object(live, "command", side_effect=command):
            with self.assertRaises(subprocess.CalledProcessError):
                self.tx.apply()
        self.assertEqual(self.binary.read_bytes(), b"old-executable")
        self.assertEqual((self.live_dir / "version.txt").read_text(), "8.1.15-0\n")
        self.assertEqual(json.loads(self.tx.state_path.read_text())["status"], "rolled-back")
        self.assertEqual(self.read()["starts"], 2)
        self.assertEqual(self.read()["stops"], 2)
        self.assertGreaterEqual(self.read()["polls"], 4)
        self.assertEqual(self.processes(), [(self.pid, str(self.binary))])


if __name__ == "__main__":
    unittest.main()
