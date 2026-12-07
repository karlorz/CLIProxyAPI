"""Offline provenance and transaction regressions; executed only in GitHub CI."""
import copy
import importlib.util
import io
import json
import os
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, ROOT / filename)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


pipeline = load("pipeline", "pipeline.py")
live = load("single_live", "single-live.py")


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        self.sha = "a" * 40
        self.tag = "v8.1.99-0"
        self.name = f"CLIProxyAPI_{self.tag[1:]}_linux_aarch64.tar.gz"
        binary = bytearray(64)
        binary[:6] = b"\x7fELF\x02\x01"
        binary[18:20] = (183).to_bytes(2, "little")
        self.binary = bytes(binary)
        self.archive = self.tar("cli-proxy-api", self.binary)
        self.checksums = f"{pipeline.digest(self.archive)}  {self.name}\n".encode()
        self.manifest = dict(schema=1, repository=pipeline.REPO, tag=self.tag,
                             source_sha=self.sha, run_id=42, run_attempt=1, run_number=10,
                             architecture="aarch64", variant="default", archive=self.name,
                             archive_sha256=pipeline.digest(self.archive),
                             checksums_sha256=pipeline.digest(self.checksums),
                             binary_sha256=pipeline.digest(self.binary))
        self.run = dict(repository={"full_name": pipeline.REPO}, head_repository={"full_name": pipeline.REPO},
                        workflow_id=7, path=".github/workflows/release.yaml", event="workflow_dispatch",
                        head_branch="main", status="completed", conclusion="success", head_sha=self.sha,
                        run_attempt=1, run_number=10)
        self.release = dict(tag_name=self.tag, draft=False, prerelease=False, immutable=True)
        self.extra = {}

    @staticmethod
    def tar(name, binary):
        output = io.BytesIO()
        with tarfile.open(fileobj=output, mode="w:gz") as tf:
            info = tarfile.TarInfo(name)
            info.size = len(binary)
            tf.addfile(info, io.BytesIO(binary))
        return output.getvalue()

    def verify(self):
        data = {self.name: self.archive, "checksums.txt": self.checksums,
                "kr01-manifest.json": json.dumps(self.manifest).encode()}
        self.release["assets"] = [dict(name=name, size=len(value), digest="sha256:" + pipeline.digest(value),
                                       state="uploaded", browser_download_url=name) for name, value in data.items()]
        def api(path):
            paths = {f"repos/{pipeline.REPO}/actions/runs/42": self.run,
                     f"repos/{pipeline.REPO}/actions/workflows/release.yaml": {"id": 7},
                     f"repos/{pipeline.REPO}/commits/main": {"sha": self.sha},
                     f"repos/{pipeline.REPO}/releases/latest": self.release,
                     f"repos/{pipeline.REPO}/git/ref/tags/{self.tag}": {"object": {"type": "commit", "sha": self.sha}},
                     f"repos/{pipeline.REPO}/compare/{self.sha}...{self.sha}": {"status": "identical"}}
            paths.update(self.extra)
            return paths[path]
        with tempfile.TemporaryDirectory() as tmp, patch.object(pipeline, "gh", side_effect=api), \
                patch.object(pipeline, "download", side_effect=lambda asset: data[asset["name"]]), \
                patch.dict(os.environ, {"GITHUB_REPOSITORY": pipeline.REPO}):
            result = pipeline.verify("42", Path(tmp))
            self.assertEqual((Path(tmp) / "candidate").read_bytes(), self.binary)
            return result

    def test_complete_evidence(self):
        self.assertEqual(self.verify(), self.manifest)

    def test_reject_run_identity_failures(self):
        for key, value in (("workflow_id", 8), ("event", "pull_request"), ("head_branch", "evil"),
                           ("conclusion", "failure"), ("head_sha", "b" * 40),
                           ("path", ".github/workflows/evil.yml")):
            with self.subTest(key=key):
                saved = self.run[key]
                self.run[key] = value
                with self.assertRaises(RuntimeError):
                    self.verify()
                self.run[key] = saved

    def test_reject_release_policy_failures(self):
        for key, value in (("draft", True), ("prerelease", True), ("immutable", False)):
            with self.subTest(key=key):
                saved = self.release[key]
                self.release[key] = value
                with self.assertRaises(RuntimeError):
                    self.verify()
                self.release[key] = saved

    def test_reject_manifest_failures(self):
        for key, value in (("run_id", 43), ("run_attempt", 2), ("run_number", 11),
                           ("source_sha", "b" * 40), ("variant", "no-plugin"),
                           ("architecture", "amd64"), ("binary_sha256", "b" * 64),
                           ("archive_sha256", "b" * 64), ("checksums_sha256", "b" * 64)):
            with self.subTest(key=key):
                saved = self.manifest[key]
                self.manifest[key] = value
                with self.assertRaises(RuntimeError):
                    self.verify()
                self.manifest[key] = saved

    def test_reject_moved_tag(self):
        self.extra[f"repos/{pipeline.REPO}/git/ref/tags/{self.tag}"] = {
            "object": {"type": "commit", "sha": "b" * 40}}
        with self.assertRaises(RuntimeError):
            self.verify()

    def test_reject_unsafe_archive(self):
        self.archive = self.tar("../cli-proxy-api", self.binary)
        self.manifest["archive_sha256"] = pipeline.digest(self.archive)
        self.checksums = f"{pipeline.digest(self.archive)}  {self.name}\n".encode()
        self.manifest["checksums_sha256"] = pipeline.digest(self.checksums)
        with self.assertRaisesRegex(RuntimeError, "unsafe archive"):
            self.verify()

    def test_closed_deployment_gate(self):
        with patch.dict(os.environ, {"CPA_KR01_AUTO_DEPLOY": "false"}), \
                patch.object(pipeline.subprocess, "run") as transport:
            with self.assertRaisesRegex(RuntimeError, "gate closed"):
                pipeline.deploy("42")
            transport.assert_not_called()

    def test_mac_private_pin_required(self):
        with patch.dict(os.environ, {"CPA_KR01_AUTO_DEPLOY": "true", "CPA_KR01_PIN_MACHINE_ID": ""}):
            with self.assertRaisesRegex(RuntimeError, "private"):
                pipeline.deploy("42")

    def test_empty_pr_list_still_evaluates_release(self):
        with patch.object(pipeline, "gh", side_effect=[dict(tag_name="v8.1.99-0", immutable=True), []]), \
                patch.object(pipeline.subprocess, "check_output", return_value="8.1.15-0\ndefault\n123\n"), \
                patch("sys.stdout", new_callable=io.StringIO) as output:
            pipeline.precheck()
            status = json.loads(output.getvalue())
            self.assertTrue(status["release_differs"])
            self.assertEqual(status["maintenance_prs"], [])


class TransactionTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.live = self.root / "live"
        self.ops = self.root / "ops"
        self.bundle = self.root / "bundle"
        for path in (self.live, self.ops, self.bundle):
            path.mkdir()
        for name, value in (("cli-proxy-api", b"old-binary"), ("version.txt", b"8.1.15-0\n"),
                            ("asset-variant.txt", b"default\n")):
            (self.live / name).write_bytes(value)
        (self.bundle / "candidate").write_bytes(b"new-binary")
        self.manifest = dict(tag="v8.1.99-0", source_sha="a" * 40, run_id=42, run_attempt=1,
                             run_number=10, binary_sha256=live.sha(self.bundle / "candidate"))
        (self.bundle / "manifest.json").write_text(json.dumps(self.manifest))
        self.patches = [patch.object(live, "LIVE", self.live), patch.object(live, "OPS", self.ops),
                        patch.object(live, "protected", return_value={"config": "same", "plugins": "same"}),
                        patch.object(live, "identity", return_value="old-commit")]
        for item in self.patches:
            item.start()
            self.addCleanup(item.stop)
        self.tx = live.Transaction(self.bundle)
        self.tx.preflight = lambda: None
        self.calls = []
        self.tx.single = lambda: self.calls.append("single")
        self.tx.stopped = lambda: self.calls.append("stop")
        self.tx.start = lambda: self.calls.append("start")

    def test_success_and_replay(self):
        self.tx.apply()
        self.assertEqual((self.live / "cli-proxy-api").read_bytes(), b"new-binary")
        self.assertEqual(json.loads(self.tx.state_path.read_text())["status"], "success")
        self.assertEqual(self.calls, ["single", "stop", "start"])
        self.calls.clear()
        self.tx.apply()
        self.assertEqual(self.calls, [])

    def test_failed_start_verified_rollback(self):
        def start():
            self.calls.append("start")
            if len([c for c in self.calls if c == "start"]) == 1:
                raise RuntimeError("new service unhealthy")
        self.tx.start = start
        with self.assertRaisesRegex(RuntimeError, "unhealthy"):
            self.tx.apply()
        self.assertEqual((self.live / "cli-proxy-api").read_bytes(), b"old-binary")
        self.assertEqual((self.live / "version.txt").read_text(), "8.1.15-0\n")
        self.assertEqual(json.loads(self.tx.state_path.read_text())["status"], "rolled-back")
        self.assertEqual(self.calls.count("stop"), 2)
        self.assertEqual(self.calls.count("start"), 2)

    def test_snapshot_corruption_blocks_restore(self):
        def start():
            snapshot = next((self.ops / "rollbacks").iterdir())
            (snapshot / "version.txt").write_text("corrupt")
            raise RuntimeError("failed")
        self.tx.start = start
        with self.assertRaisesRegex(RuntimeError, "rollback unverified"):
            self.tx.apply()
        self.assertEqual(json.loads(self.tx.state_path.read_text())["status"], "rollback-unverified")

    def test_stop_failure_preserves_original(self):
        self.tx.stopped = lambda: (_ for _ in ()).throw(RuntimeError("stop failed"))
        with self.assertRaises(RuntimeError):
            self.tx.apply()
        self.assertEqual((self.live / "cli-proxy-api").read_bytes(), b"old-binary")
        self.assertNotIn("start", self.calls)

    def test_stale_and_unsettled_refused(self):
        self.tx.state_path.parent.mkdir()
        for status, number in (("prepared", 9), ("rolled-back", 9), ("success", 11)):
            live.write_state(self.tx.state_path, dict(status=status, run_number=number))
            with self.assertRaises(RuntimeError):
                self.tx.apply()
        self.assertEqual(self.calls, [])

    def test_lock_conflict(self):
        (self.ops / "upgrade.lock.d").mkdir()
        with self.assertRaises(FileExistsError):
            live.main(self.bundle)
        self.assertEqual((self.live / "cli-proxy-api").read_bytes(), b"old-binary")


class WorkflowTests(unittest.TestCase):
    def test_release_barriers(self):
        text = (ROOT.parents[1] / ".github/workflows/release.yaml").read_text()
        self.assertIn("go test ./...", text)
        self.assertNotIn("refresh-model-catalogs", text)
        self.assertNotIn("--clobber", text)
        self.assertNotIn("always()", text)
        self.assertIn("python3 .github/scripts/create-release-draft.py", text)
        self.assertIn("--draft=false", text)
        self.assertIn("needs.prepare-release.outputs.source_sha", text)

    def test_trusted_deployment_boundary(self):
        text = (ROOT / "pipeline.py").read_text()
        self.assertIn('StrictHostKeyChecking=yes', text)
        self.assertIn('UpdateHostKeys=no', text)
        self.assertIn('deployment code must be reviewed current main', text)
        self.assertIn('deployment tooling must be clean', text)
        self.assertNotIn('KR01_SSH_KEY', text)
        self.assertFalse((ROOT.parents[1] / '.github/workflows/kr01-deploy.yml').exists())


if __name__ == "__main__":
    unittest.main()
