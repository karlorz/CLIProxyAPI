# kr01 CLIProxyAPI upgrade runbook (proposed)

- **Host:** kr01 (reviewed machine ID supplied through private `CPA_KR01_PIN_MACHINE_ID` operator state, Debian aarch64)
- **Live tree:** `/root/cliproxyapi`
- **Live binary:** `/root/cliproxyapi/cli-proxy-api`
- **Live listen:** `127.0.0.1:8317`
- **Service manager (only):** user systemd `systemctl --user … cliproxyapi.service`
- **Pinned selected release:** `karlorz/CLIProxyAPI` **v8.1.15-0** (stable, non-draft). Do not float to GitHub latest.

This file replaces the 2026-07-13 runbook that pointed at `router-for-me/cliproxyapi-installer`. The live on-host installer is already `REPO_OWNER=karlorz`, but it has no tag pin, no checksum, and `pgrep -f cli-proxy-api`. Do not run it.

## Forbidden

- `cliproxyapi-installer`, `cliproxyapi-installer upgrade`, `cliproxyapi-installer install`
- `curl … | bash` or any unverified installer download
- Refreshing the installer from `router-for-me/cliproxyapi-installer` (that retargets live at upstream)
- `systemctl start/enable cliproxyapi.service` (system manager)
- Deleting `/etc/systemd/system/cliproxyapi.service` in this change (leave the disabled leftover file)
- Binding canary or live on `0.0.0.0`, DNS, firewall, packages, containers
- Copying live `config.yaml`, `auths/`, or `.env.plugin-store` into canary, logs, or git

## Supported path (after parent releases the execute step)

Tooling lives in the repo as `ops/kr01-fork-release/` and on host as `/root/cliproxyapi-ops/tooling/` once copied.

```bash
# on kr01 as root, after parent review
export CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP
cd /root/cliproxyapi-ops/tooling
bash ./cpa-kr01-release.sh canary
# prove: curl -sS -m 5 http://127.0.0.1:8318/healthz  → {"status":"ok"}
bash ./cpa-kr01-release.sh promote
bash ./cpa-kr01-release.sh stop-canary
# optional, after review of this file:
bash ./cpa-kr01-release.sh install-runbook
```

Rollback (binary/version/variant only; live config stays unless an operator restores the snapshot copy by hand):

```bash
export CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP
bash ./cpa-kr01-release.sh rollback
```

Snapshots are under `/root/cliproxyapi-ops/rollbacks/` (outside the installer 2-version cleanup window).

## Live interruption

`promote` and `rollback` stop `systemctl --user cliproxyapi.service`, replace `/root/cliproxyapi/cli-proxy-api`, then start that same unit. In-flight user sessions drop for a short window (seconds). Plugin-store drop-in and live config/auth are not rewritten.

## Checks after promote

```bash
systemctl --user is-active cliproxyapi.service
# Identity is the stdout header plus allowed probe exit 0 or 2; do not treat --version as a successful flag.
cat /root/cliproxyapi/version.txt
ss -lptn 'sport = :8317'
curl -sS -m 5 http://127.0.0.1:8317/healthz
test "$(systemctl is-active cliproxyapi.service)" != active
```

Authenticated `/v1/models` requests require a separately reviewed implementation and owner approval. The current tooling refuses them even when `CPA_KR01_CHECK_MODELS=1` is supplied. Health and version checks send no generation requests.

## Linger

Root linger must stay enabled: `loginctl show-user root -p Linger` → `Linger=yes`.
