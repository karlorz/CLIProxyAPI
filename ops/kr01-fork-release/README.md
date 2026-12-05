# kr01 guarded canary-then-promote (v8.1.15-0)

Uncommitted. **No remote host mutation. No GitHub mutation this stage.** Parent publishes an isolated branch via API.

## This revision

Promote `if ! apply` no longer relies on bash errexit: every write/chmod/hash/start/ready/identity uses `|| return 1`. Tests include an actual `version.txt`-as-directory failure, not only `CPA_KR01_FAIL_AT`. Live stop is verified (inactive, no loopback listener) or start is attempted. `CPA_KR01_PROMOTE_GUARD` on EXIT/INT/TERM rolls back from after verified live-stop through final verification.

`ss` is required. Port match is an exact `host:port` field (`8318` does not match `83180`). Readiness checks `/proc/PID/exe` against the expected binary. Snapshot fails if live `config.yaml`, user unit, or plugin-store drop-in is missing. `canary-ok` freezes the live-at-canary **content** sha256. Rollback compares snapshot binary sha to metadata **before** stopping live. Unknown loopback occupants and unknown units are refused; only an owned canary unit is stopped, and a failed canary start runs owned-only cleanup.

## Tests and workflow

- **Prior local ALL_PASS (2026-12-05, this Mac):** pre-fix script. Not evidence for later revisions.
- **Previous fix stage:** regressions added unrun.
- **This stage:** no local test, bash -n, lint, format, install, or build.
- PR job `ops-kr01-fork-release` in `pr-test-build.yml` is preserved (pull_request, not `bot/release-pr`).
- New manual workflow `.github/workflows/ops-kr01-release-tempdir.yml`: `workflow_dispatch` input `tempdir_token` must be `tempdir-mocked-only`; `run-name` `kr01-ops-tempdir <token> <run_id>`; Ubuntu temp-dir mocks only; no secrets/SSH/restarts.

## Git facts for parent API publish (no local commit/hook)

- Default branch: `main` (`origin/HEAD` → `refs/heads/main`).
- Local HEAD: `2bc55662c2f1d38ffd1411fee3d9823949c89d25` (branch `main`).
- Local `origin/main`: `00caed26dd9199c17b8bd5ae14c31a2b6e621135`.
- Remote `HEAD` at last ls-remote: `d935a5633819b9d577ad4043e38ae05e11383a19`.
- `core.hooksPath` = `/Users/karlchow/Desktop/code/CLIProxyAPI/.git/hooks`.
- Native hooks: **sample files only** (`*.sample`). No executable non-sample hook. No hook edits this stage.
- `?? .cursor/` preserved. AGENTS.md still requires `gofmt` after Go changes (none here), no Docker, no translator-only edits.

## Remaining limitations

- `wait_ready` / owned stop need real `ss` and `systemctl --user` on kr01; temp-dir tests cover parse/sha/errexit, not a live systemd PID.
- `/proc/PID/exe` is Linux-only (kr01 and Ubuntu CI).
- `/v1/models` HTTP still unapproved.
- Guard rollback on SIGKILL cannot run.
- Parent still must set `CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP` on kr01 after review.
