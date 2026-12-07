#!/usr/bin/env python3
"""Wait for actual required PR checks, then merge the exact owner-attended release."""
from __future__ import annotations

import json
import os
import subprocess
import sys
import time

REQUIRED_JOBS = {
    "pr-test-build": {"build", "ops-kr01-fork-release"},
    "translator-path-guard": {"ensure-no-translator-changes"},
    "agents-md-guard": {"check-agents-md-changes"},
}
REQUIRED_WORKFLOW_PATHS = {
    "pr-test-build": ".github/workflows/pr-test-build.yml",
    "translator-path-guard": ".github/workflows/pr-path-guard.yml",
    "agents-md-guard": ".github/workflows/agents-md-guard.yml",
}
DEFAULT_TIMEOUT_SECS = 180
DEFAULT_POLL_SECS = 5


def gh_json(path):
    return json.loads(subprocess.check_output(["gh", "api", path], text=True))


def validate_release_pr(repo, pr_number, expected_base, head_sha):
    pull = gh_json(f"repos/{repo}/pulls/{pr_number}")
    head = pull.get("head") or {}
    base = pull.get("base") or {}
    if (pull.get("state") != "open" or pull.get("draft") is not False or
            head.get("sha") != head_sha or head.get("ref") != "bot/release-pr" or
            (head.get("repo") or {}).get("full_name") != repo or base.get("ref") != "main" or
            (base.get("repo") or {}).get("full_name") != repo or base.get("sha") != expected_base):
        raise SystemExit("release PR exact state/head/base/repository validation failed")


def snapshot(repo, head_sha, expected_base, pr_number):
    validate_release_pr(repo, pr_number, expected_base, head_sha)
    data = gh_json(f"repos/{repo}/actions/runs?head_sha={head_sha}&event=pull_request&per_page=100")
    runs = data.get("workflow_runs") or []
    if data.get("total_count") != len(runs):
        return {"kind": "invalid", "reason": "incomplete workflow run inventory"}
    state = {}
    for workflow, required in REQUIRED_JOBS.items():
        matches = [run for run in runs if run.get("name") == workflow and run.get("head_sha") == head_sha]
        if not matches:
            state[workflow] = {"kind": "missing"}
            continue
        matches.sort(key=lambda run: int(run.get("id") or 0), reverse=True)
        run = matches[0]
        if (run.get("path") != REQUIRED_WORKFLOW_PATHS[workflow] or run.get("event") != "pull_request" or
                run.get("head_branch") != "bot/release-pr" or
                (run.get("repository") or {}).get("full_name") != repo or
                (run.get("head_repository") or {}).get("full_name") != repo):
            state[workflow] = {"kind": "invalid", "run": run.get("html_url")}
            continue
        data = gh_json(f"repos/{repo}/actions/runs/{run['id']}/jobs?per_page=100")
        jobs = data.get("jobs") or []
        if data.get("total_count") != len(jobs):
            state[workflow] = {"kind": "invalid", "reason": "incomplete job inventory"}
            continue
        actual = [job.get("name") for job in jobs]
        if len(actual) != len(set(actual)) or set(actual) != required:
            state[workflow] = {"kind": "invalid", "run": run.get("html_url"), "jobs": actual}
            continue
        if run.get("status") != "completed" or any(job.get("status") != "completed" for job in jobs):
            state[workflow] = {"kind": "pending", "run": run.get("html_url")}
        elif run.get("conclusion") == "success" and all(job.get("conclusion") == "success" for job in jobs):
            state[workflow] = {"kind": "success", "run": run.get("html_url")}
        else:
            state[workflow] = {"kind": "failed", "run": run.get("html_url"), "conclusion": run.get("conclusion")}
    return state


def decide(state, timed_out=False):
    if set(state) != set(REQUIRED_JOBS):
        return "reject"
    if all(value.get("kind") == "success" for value in state.values()):
        return "success"
    if any(value.get("kind") in ("failed", "invalid") for value in state.values()):
        return "reject"
    return "reject" if timed_out else "continue"


def merge(repo, pr_number, expected_base, head_sha, merge_sha, release_tag):
    main = gh_json(f"repos/{repo}/commits/main")["sha"]
    if main != merge_sha:
        raise SystemExit("main changed after CI; require a fresh owner-attended release gate")
    validate_release_pr(repo, pr_number, expected_base, head_sha)
    subprocess.check_call(["gh", "pr", "merge", pr_number, "--repo", repo, "--merge",
                           "--match-head-commit", head_sha, "--subject", f"release: {release_tag}"])


def main():
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    merge_sha = os.environ.get("RELEASE_MERGE_SHA", "")
    if not repo or not merge_sha:
        return 1
    pulls = gh_json(f"repos/{repo}/pulls?state=open&base=main&per_page=100")
    candidates = [pr for pr in pulls if pr.get("head", {}).get("ref") == "bot/release-pr" and
                  (pr.get("head", {}).get("repo") or {}).get("full_name") == repo]
    if not candidates:
        return 0
    if len(candidates) != 1:
        return 1
    pr = candidates[0]
    pr_number = str(pr["number"])
    expected_base = pr.get("base", {}).get("sha", "")
    head_sha = pr.get("head", {}).get("sha", "")
    if expected_base != merge_sha or len(head_sha) != 40:
        raise SystemExit("release PR base must equal exact owner-attended main push")
    body = pr.get("body") or ""
    tags = [line.removeprefix("Release Tag: ") for line in body.splitlines() if line.startswith("Release Tag: v")]
    if len(tags) != 1:
        raise SystemExit("exactly one release tag declaration required")
    release_tag = tags[0]
    deadline = time.monotonic() + int(os.environ.get("WAIT_PR_CI_TIMEOUT_SECS", str(DEFAULT_TIMEOUT_SECS)))
    delay = int(os.environ.get("WAIT_PR_CI_POLL_SECS", str(DEFAULT_POLL_SECS)))
    last = {}
    while True:
        last = snapshot(repo, head_sha, expected_base, pr_number)
        decision = decide(last, timed_out=time.monotonic() >= deadline)
        if decision == "success":
            merge(repo, pr_number, expected_base, head_sha, merge_sha, release_tag)
            return 0
        if decision == "reject":
            print("required real checks are missing, pending, failed or invalid: " + json.dumps(last), file=sys.stderr)
            return 1
        time.sleep(delay)


if __name__ == "__main__":
    sys.exit(main())
