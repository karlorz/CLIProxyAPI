# kr01 canary-then-promote (selected tag v8.1.15-0)

For the prepared, disabled-by-default single-live automatic pipeline, see [PIPELINE.md](PIPELINE.md). This document retains the reviewed legacy operator path and its regression contract.

Guarded host upgrade for `karlorz/CLIProxyAPI` tag **v8.1.15-0** on kr01. Live unit is user systemd `cliproxyapi.service` on `127.0.0.1:8317`. Canary uses a separate tree, binary name `cpa-canary`, and `127.0.0.1:8318`. Do not run `cliproxyapi-installer upgrade`.

## Operator flow (after parent review and green GitHub CI)

On kr01, with private `CPA_KR01_PIN_MACHINE_ID` set:

```bash
export CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP
export CPA_KR01_PIN_MACHINE_ID=...   # private, never committed
cd /root/cliproxyapi-ops/tooling
bash ./cpa-kr01-release.sh plan
bash ./cpa-kr01-release.sh canary
bash ./cpa-kr01-release.sh promote
bash ./cpa-kr01-release.sh stop-canary
```

Rollback: `bash ./cpa-kr01-release.sh rollback`. Live config, auths, and plugin-store drop-in are not rewritten.

## Safety

- Allowlist is `/etc/machine-id` + `uname -m` + `/etc/os-release` against the pin. Tempdir tests may set `CPA_KR01_TEST_FIXTURE_ROOT` only under `/tmp` or `/var/tmp` with a `.cpa-kr01-test-fixture` sentinel.
- `ss` and `systemctl` calls used for mutate/ready/stop are bounded (ss 5s, capture 5s, user mutate 10s) and fail closed.
- `systemctl is-active` is accepted only as exit 0 + `active`, or exit 3 + `inactive`/`failed` (LSB not-running). Extra lines, extra tokens, rc 1/4, error text, `activating`/`deactivating`, and SubState `dead` are refused. Leftover system unit must be `inactive` before mutate.
- `systemctl is-enabled` is accepted as exit 0 + `enabled`/`enabled-runtime` (then disable), exit 1 + `disabled`/`disabled-runtime`, or exit 0 + `static`/`alias`/`generated`/`transient`/`indirect` (no persistent enablement). `masked`, `not-found`, rc 4, and garbage refuse.
- MainPID must be an integer from `systemctl show` exit 0. Timeouts do not report PID 0.
- Failed canary start cleans only an owned canary. Rollback does not replace the live binary if stop fails.
- Listeners must be exactly `127.0.0.1:port`. IPv6 and wildcards are rejected.

## Tests

```bash
bash ops/kr01-fork-release/tests/cpa-kr01-release-test.sh
```

PR CI: `.github/workflows/pr-test-build.yml` job `ops-kr01-fork-release` (skip `bot/release-pr`). Operators should confirm the current PR head is green before execute.

## Production risks still open

- Plan/status SSH probe is unbounded.
- SIGKILL skips EXIT cleanup.
- Real aarch64 process start is kr01-only.
- `/v1/models` is not approved.
- Host upload and `CPA_KR01_EXECUTE` remain parent-gated.
