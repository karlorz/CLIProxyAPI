#!/usr/bin/env python3
"""Wait for bot/release-pr skip jobs before merging a fork release PR."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import time
from typing import Any

REQUIRED_SKIP_JOBS = {
    "pr-test-build": "skip-bot-release-pr",
    "translator-path-guard": "skip-bot-release-pr",
}
REQUIRED_WORKFLOW_PATHS = {
    "pr-test-build": ".github/workflows/pr-test-build.yml",
    "translator-path-guard": ".github/workflows/pr-path-guard.yml",
}
TRUSTED_HEAD_BRANCH = "bot/release-pr"
FAILED_CONCLUSIONS = {"failure", "cancelled", "timed_out", "startup_failure"}
DEFAULT_TIMEOUT_SECS = 180
DEFAULT_POLL_SECS = 5


def gh_json(path: str) -> Any:
    return json.loads(subprocess.check_output(["gh", "api", path], text=True))


def is_trusted_waiting_run(run: dict[str, Any], sha: str) -> bool:
    name = str(run.get("name") or "")
    return (
        name in REQUIRED_SKIP_JOBS
        and run.get("path") == REQUIRED_WORKFLOW_PATHS.get(name)
        and run.get("head_branch") == TRUSTED_HEAD_BRANCH
        and run.get("head_sha") == sha
        and (run.get("event") or "") == "pull_request"
        and (run.get("conclusion") or "").lower() == "action_required"
    )


class TrustedRunApprover:
    """POST-approve a waiting run at most once per run ID per helper invocation."""

    def __init__(self) -> None:
        self.attempted: set[int] = set()
        self.denied: set[int] = set()

    def approve(self, repo: str, sha: str, run: dict[str, Any]) -> None:
        if not is_trusted_waiting_run(run, sha):
            return
        run_id = run.get("id")
        if run_id is None:
            return
        run_id = int(run_id)
        if run_id in self.denied:
            raise SystemExit(
                f"approval already denied for trusted run {run_id}; refusing merge"
            )
        if run_id in self.attempted:
            return
        self.attempted.add(run_id)
        try:
            subprocess.check_call(
                [
                    "gh",
                    "api",
                    "--method",
                    "POST",
                    f"repos/{repo}/actions/runs/{run_id}/approve",
                ]
            )
        except subprocess.CalledProcessError as err:
            self.denied.add(run_id)
            raise SystemExit(
                f"approval denied for trusted run {run_id} "
                f"({run.get('name')} {run.get('path')}): {err}"
            ) from err
        print(
            f"approved trusted waiting run {run_id} for {run.get('name')} "
            f"path={run.get('path')} head_branch={run.get('head_branch')} at {sha}",
            flush=True,
        )


def validate_release_pr(repo: str, pr_number: str, sha: str) -> None:
    pull = gh_json(f"repos/{repo}/pulls/{pr_number}")
    head = pull.get("head") or {}
    base = pull.get("base") or {}
    head_sha = str(head.get("sha") or "")
    head_ref = str(head.get("ref") or "")
    head_repo = str(((head.get("repo") or {}).get("full_name")) or "")
    base_ref = str(base.get("ref") or "")
    state = str(pull.get("state") or "").lower()
    if state != "open":
        raise SystemExit(f"release PR #{pr_number} state {state!r} != 'open'")
    if pull.get("draft") is True:
        raise SystemExit(f"release PR #{pr_number} is still a draft")
    if head_sha != sha:
        raise SystemExit(
            f"release PR #{pr_number} head {head_sha} != expected {sha}"
        )
    if head_ref != "bot/release-pr":
        raise SystemExit(
            f"release PR #{pr_number} head ref {head_ref!r} != 'bot/release-pr'"
        )
    if head_repo != repo:
        raise SystemExit(
            f"release PR #{pr_number} head repo {head_repo!r} != {repo!r}"
        )
    if base_ref != "main":
        raise SystemExit(
            f"release PR #{pr_number} base ref {base_ref!r} != 'main'"
        )


def snapshot(
    repo: str,
    sha: str,
    approver: TrustedRunApprover | None = None,
) -> dict[str, dict[str, Any]]:
    runs = gh_json(
        f"repos/{repo}/actions/runs?head_sha={sha}&event=pull_request&per_page=100"
    ).get("workflow_runs") or []
    state: dict[str, dict[str, Any]] = {}
    for workflow_name, job_name in REQUIRED_SKIP_JOBS.items():
        matches = [
            run
            for run in runs
            if run.get("name") == workflow_name and run.get("head_sha") == sha
        ]
        matches.sort(key=lambda run: int(run.get("id") or 0), reverse=True)
        if not matches:
            state[workflow_name] = {"kind": "missing"}
            continue
        run = matches[0]
        jobs = gh_json(
            f"repos/{repo}/actions/runs/{run['id']}/jobs?per_page=100"
        ).get("jobs") or []
        job = next((item for item in jobs if item.get("name") == job_name), None)
        if job is None:
            run_conclusion = (run.get("conclusion") or "").lower()
            if is_trusted_waiting_run(run, sha):
                if approver is not None:
                    approver.approve(repo, sha, run)
                state[workflow_name] = {
                    "kind": "pending_run",
                    "run": run.get("html_url"),
                    "conclusion": run_conclusion,
                }
                continue
            if (
                run.get("status") == "completed"
                and run_conclusion in FAILED_CONCLUSIONS
                and len(jobs) == 0
            ):
                state[workflow_name] = {
                    "kind": "zero_job_failure",
                    "run": run.get("html_url"),
                    "conclusion": run_conclusion,
                }
            elif run.get("status") != "completed":
                state[workflow_name] = {
                    "kind": "pending_run",
                    "run": run.get("html_url"),
                }
            else:
                state[workflow_name] = {
                    "kind": "missing_job",
                    "run": run.get("html_url"),
                    "jobs": [item.get("name") for item in jobs],
                    "conclusion": run_conclusion,
                }
            continue
        conclusion = (job.get("conclusion") or "").lower()
        status = job.get("status")
        if status == "completed" and conclusion == "success":
            state[workflow_name] = {"kind": "success", "job": job.get("html_url")}
        elif status == "completed" and conclusion == "skipped":
            state[workflow_name] = {
                "kind": "skipped_job",
                "job": job.get("html_url"),
            }
        elif status == "completed" and conclusion in FAILED_CONCLUSIONS:
            state[workflow_name] = {
                "kind": "job_failure",
                "job": job.get("html_url"),
                "conclusion": conclusion,
            }
        else:
            state[workflow_name] = {
                "kind": "pending_job",
                "job": job.get("html_url"),
                "status": status,
                "conclusion": conclusion,
            }
    return state


OBSERVED_FAILURE_KINDS = {"job_failure", "zero_job_failure"}


def decide(state: dict[str, dict[str, Any]], token_is_pat: bool, timed_out: bool) -> str:
    """Return success, reject, continue, or proceed_fallback.

    Requires the exact REQUIRED_SKIP_JOBS key set. An empty state never
    succeeds via all([]). proceed_fallback is only for GITHUB_TOKEN event
    suppression: no workflow runs at all for the required names. Observed
    failures or unknown checks never fall through to merge.
    """
    required = tuple(REQUIRED_SKIP_JOBS)
    missing_keys = [name for name in required if name not in state]
    present_kinds = [state[name].get("kind") for name in required if name in state]
    if any(kind in OBSERVED_FAILURE_KINDS for kind in present_kinds):
        return "reject"
    if missing_keys:
        if not timed_out:
            return "continue"
        if token_is_pat:
            return "reject"
        if not present_kinds:
            return "proceed_fallback"
        return "reject"
    kinds = [state[name].get("kind") for name in required]
    if all(kind == "success" for kind in kinds):
        return "success"
    if not timed_out:
        return "continue"
    if token_is_pat:
        return "reject"
    if all(kind == "missing" for kind in kinds):
        return "proceed_fallback"
    return "reject"


def main() -> int:
    repo = os.environ.get("GITHUB_REPOSITORY", "").strip()
    sha = os.environ.get("EXPECTED_HEAD_SHA", "").strip()
    pr_number = os.environ.get("PR_NUMBER", "").strip()
    token_is_pat = bool(os.environ.get("FORK_SYNC_TOKEN", "").strip())
    timeout_secs = int(os.environ.get("WAIT_PR_CI_TIMEOUT_SECS", str(DEFAULT_TIMEOUT_SECS)))
    poll_secs = int(os.environ.get("WAIT_PR_CI_POLL_SECS", str(DEFAULT_POLL_SECS)))

    if not repo or not sha or not pr_number:
        print(
            "wait_pr_ci missing GITHUB_REPOSITORY, EXPECTED_HEAD_SHA, or PR_NUMBER",
            file=sys.stderr,
        )
        return 1

    validate_release_pr(repo, pr_number, sha)
    print(
        "Waiting for skip-bot-release-pr on pr-test-build and translator-path-guard "
        f"for PR {pr_number} head {sha} (pat={token_is_pat})",
        flush=True,
    )
    approver = TrustedRunApprover()
    deadline = time.monotonic() + timeout_secs
    last: dict[str, dict[str, Any]] | None = None
    while time.monotonic() < deadline:
        last = snapshot(repo, sha, approver)
        print("pr_ci_wait snapshot: " + json.dumps(last), flush=True)
        decision = decide(last, token_is_pat, timed_out=False)
        if decision == "success":
            validate_release_pr(repo, pr_number, sha)
            print(f"required skip jobs succeeded for {sha}")
            return 0
        if decision == "reject":
            print(
                "required skip job failed; refusing merge: " + json.dumps(last),
                file=sys.stderr,
            )
            return 1
        time.sleep(poll_secs)

    print(
        f"timed out after {timeout_secs}s waiting for skip jobs on {sha}: "
        + json.dumps(last),
        file=sys.stderr,
    )
    decision = decide(last or {}, token_is_pat, timed_out=True)
    if decision == "success":
        validate_release_pr(repo, pr_number, sha)
        return 0
    if decision == "proceed_fallback":
        validate_release_pr(repo, pr_number, sha)
        print("no usable skip jobs for GITHUB_TOKEN fallback; proceeding to merge")
        return 0
    print(
        "unknown or incomplete skip-job checks with FORK_SYNC_TOKEN; refusing merge",
        file=sys.stderr,
    )
    return 1


if __name__ == "__main__":
    sys.exit(main())
