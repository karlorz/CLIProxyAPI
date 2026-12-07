"""Execute draft creation retries with deterministic API/clock fixtures in CI."""
import copy
import importlib.util
from pathlib import Path
import unittest
import urllib.error

SCRIPT = Path(__file__).resolve().parents[3] / ".github/scripts/create-release-draft.py"
spec = importlib.util.spec_from_file_location("create_draft", SCRIPT)
draft = importlib.util.module_from_spec(spec)
spec.loader.exec_module(draft)


class DraftCreationTests(unittest.TestCase):
    def setUp(self):
        self.source = "a" * 40
        self.tag = "v8.1.99-0"
        self.calls = []
        self.delays = []
        self.existing = None
        self.post_failures = []
        self.lost_response = False
        self.bad_tag = False

    @staticmethod
    def error(code):
        return urllib.error.HTTPError("https://api.github.com/mock", code, "fixture", {}, None)

    def request(self, method, path, payload=None):
        self.calls.append((method, path, payload))
        if "/git/ref/tags/" in path:
            return {"object": {"type": "commit", "sha": "b" * 40 if self.bad_tag else self.source}}
        if method == "GET":
            return [] if self.existing is None else [copy.deepcopy(self.existing)]
        self.assertEqual(method, "POST")
        if self.post_failures:
            raise self.post_failures.pop(0)
        self.existing = dict(payload, id=123, assets=[], immutable=False)
        if self.lost_response:
            self.lost_response = False
            raise urllib.error.URLError("response lost after successful create")
        return copy.deepcopy(self.existing)

    def create(self):
        return draft.create_draft("karlorz/CLIProxyAPI", self.tag, self.source, "reviewed notes",
                                  request=self.request, sleep=self.delays.append, nonce="unique-invocation")

    def test_transient_create_failures_then_success(self):
        self.post_failures = [self.error(503), urllib.error.URLError("connection reset")]
        result = self.create()
        self.assertTrue(result["draft"])
        self.assertEqual(self.delays, [5, 10])
        self.assertEqual(len([c for c in self.calls if c[0] == "POST"]), 3)
        self.assertEqual(result["target_commitish"], self.source)

    def test_create_attempts_and_capped_backoff_are_bounded(self):
        self.post_failures = [self.error(503) for _ in range(6)]
        with self.assertRaisesRegex(RuntimeError, "after 6 attempts"):
            self.create()
        self.assertEqual(self.delays, [5, 10, 20, 40, 40])
        self.assertEqual(len([c for c in self.calls if c[0] == "POST"]), 6)

    def test_lost_create_response_reconciles_only_owned_empty_draft(self):
        self.lost_response = True
        result = self.create()
        self.assertEqual(result["id"], 123)
        self.assertEqual(self.delays, [5])
        self.assertEqual(len([c for c in self.calls if c[0] == "POST"]), 1)

    def test_preexisting_draft_and_immutable_release_are_refused(self):
        for immutable in (False, True):
            with self.subTest(immutable=immutable):
                self.existing = dict(tag_name=self.tag, target_commitish=self.source, name=self.tag,
                                     body="reviewed notes\n\n<!-- cpa-draft-owner:unique-invocation -->\n",
                                     draft=not immutable, prerelease=False, assets=[], immutable=immutable)
                with self.assertRaisesRegex(RuntimeError, "existing release refused"):
                    self.create()
                self.assertFalse(any(c[0] == "POST" for c in self.calls))
                self.calls.clear()

    def test_conflicting_draft_after_lost_response_is_refused(self):
        original = self.request
        def request(method, path, payload=None):
            try:
                return original(method, path, payload)
            except urllib.error.URLError:
                if method == "POST" and self.existing:
                    self.existing["assets"] = [{"id": 9}]
                raise
        self.lost_response = True
        with self.assertRaisesRegex(RuntimeError, "existing release refused"):
            draft.create_draft("karlorz/CLIProxyAPI", self.tag, self.source, "reviewed notes",
                               request=request, sleep=self.delays.append, nonce="unique-invocation")
        self.assertEqual(len([c for c in self.calls if c[0] == "POST"]), 1)

    def test_tag_verification_precedes_any_creation(self):
        self.bad_tag = True
        with self.assertRaisesRegex(RuntimeError, "tested source"):
            self.create()
        self.assertEqual(len(self.calls), 1)

    def test_permanent_creation_error_does_not_retry(self):
        self.post_failures = [self.error(403)]
        with self.assertRaises(urllib.error.HTTPError):
            self.create()
        self.assertEqual(self.delays, [])
        self.assertEqual(len([c for c in self.calls if c[0] == "POST"]), 1)


if __name__ == "__main__":
    unittest.main()
