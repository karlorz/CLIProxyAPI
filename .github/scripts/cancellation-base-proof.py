#!/usr/bin/env python3
"""Require the new cancellation regressions to reject the original production code."""
import json
from pathlib import Path
import subprocess

BASE = "3281e398faa59c3aaf682ee569822697eecce349"
REPAIR = "c186e70f681cbf8db9f293e949b3f0229979760d"
CASES = [
    (
        "sdk/cliproxy/auth/conductor_stream.go",
        "./sdk/cliproxy/auth",
        "TestWrapStreamResultCanceledTypedTransientTransport502RecordsOnce",
        "timed out waiting for the canceled upstream result",
    ),
    (
        "internal/runtime/executor/helps/apply_patch.go",
        "./internal/runtime/executor/helps",
        "TestStopTranslatedClaudeStreamCanceledBufferedTerminal",
        "terminal errors = 0, want 1",
    ),
]


def main():
    subprocess.run(["git", "merge-base", "--is-ancestor", REPAIR, "HEAD"], check=True)
    originals = {path: Path(path).read_bytes() for path, *_ in CASES}
    try:
        for path, *_ in CASES:
            Path(path).write_bytes(subprocess.check_output(["git", "show", BASE + ":" + path]))
        for path, package, test, expected in CASES:
            result = subprocess.run(
                ["go", "test", "-json", "-count=1", "-timeout=2m", package, "-run", "^" + test + "$"],
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, check=False,
            )
            print(result.stdout, end="", flush=True)
            events = []
            for line in result.stdout.splitlines():
                try:
                    events.append(json.loads(line))
                except json.JSONDecodeError:
                    continue
            ran = any(e.get("Action") == "run" and e.get("Test") == test for e in events)
            failed = any(e.get("Action") == "fail" and e.get("Test") == test for e in events)
            output = "".join(e.get("Output", "") for e in events if e.get("Test") == test)
            if result.returncode != 1 or not ran or not failed or expected not in output:
                raise RuntimeError("base regression failed to prove the expected assertion: " + path)
            print("Verified original-code assertion failure: " + test, flush=True)
    finally:
        for path, content in originals.items():
            Path(path).write_bytes(content)
    subprocess.run(["git", "diff", "--exit-code", "--", *originals], check=True)


if __name__ == "__main__":
    main()
