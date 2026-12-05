# kr01 guarded canary-then-promote (v8.1.15-0)

Source-only review against published PR 213 head `2ebdb07144eb96c026089cb61e655ef76a769a60` (all GitHub checks green on that head). These edits are unpublished. Do not treat the prior green run as coverage of this patch.

## Unpublished parent edits reviewed

`cpa_kr01_user_systemctl` and `cpa_kr01_unit_mainpid` were local-only vs `2ebdb071`. MainPID timeout previously printed `0` (looked inactive). Mutation `systemctl --user` had a 10s timeout but no stdin close and no missing-binary error.

## Changes relative to `2ebdb071`

| Location | Change |
|---|---|
| `lib/cpa-kr01-release.inc.sh:480` | `cpa_kr01_systemctl_capture` — 5s timeout, `stdin=DEVNULL`, stdout kept, timeout/missing fail closed |
| `lib/cpa-kr01-release.inc.sh:504` | `cpa_kr01_unit_mainpid` — integer PID only; timeout/missing/garbage return 1, never fake `0` |
| `lib/cpa-kr01-release.inc.sh:165` | `cpa_kr01_refuse_active_system_unit` — bounded capture; unknown state refuses |
| `lib/cpa-kr01-release.inc.sh:678` | `cpa_kr01_ss_lptn` — 5s timeout; listen/preflight/ready use it |
| `lib/cpa-kr01-release.inc.sh:847` | `cpa_kr01_user_systemctl` — 10s timeout, `stdin=DEVNULL`, timeout/missing stderr + exit 1 |
| `lib/cpa-kr01-release.inc.sh:967` / `:1016` | stop paths use capture for is-active/enablement; unknown state does not continue |
| `lib/cpa-kr01-release.inc.sh:523` / `:590` | snapshot/concurrency fail if MainPID cannot be read |
| `lib/cpa-kr01-release.inc.sh:109` | optional `CPA_KR01_MACHINE_ID_FILE` / `CPA_KR01_OS_RELEASE_FILE` for tempdir CLI |
| `cpa-kr01-release.sh:187` | failed canary `start` stops owned unit only, then dies |
| `tests/cpa-kr01-release-test.sh` | real-entrypoint canary (live not ready), promote stop-fail (no binary replace), INT 130 |

Preserved from `2ebdb071`: exact local-column `ss` parse and IPv6/wildcard reject, exact PID set + `/proc/PID/exe`, conditional preflight failures, rollback stop before replace, canary cleanup guard, inherited backend `UnsetEnvironment`, EXIT/INT 130/TERM 143. User Go files and `?? .cursor/` untouched.

## CI commands (UNRUN this stage)

```bash
bash ops/kr01-fork-release/tests/cpa-kr01-release-test.sh
```

PR job: `.github/workflows/pr-test-build.yml` job `ops-kr01-fork-release` (pull_request, skip `bot/release-pr`). Manual: `.github/workflows/ops-kr01-release-tempdir.yml` with `tempdir_token=tempdir-mocked-only`.

## Remaining production risks

- Plan/status remote probe still uses unbounded `ss`/`systemctl` (read-only).
- SIGKILL cannot run EXIT rollback/canary cleanup.
- Tempdir CLI still cannot execute the aarch64 binary or download the pin tarball; start/ready of the real unit is kr01-only.
- `/v1/models` remains unapproved.
- Parent must API-publish, wait for GitHub CI on the new head, then authorize `CPA_KR01_EXECUTE` on kr01. No host upload/deploy/restart in this stage.
