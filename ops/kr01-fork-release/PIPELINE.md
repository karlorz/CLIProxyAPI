# Prepared Mac-orchestrated kr01 release deployment

Production enablement requires a separate owner/coordinator review. `CPA_KR01_AUTO_DEPLOY` is absent by default, so preparation and GitHub CI have no production mutation authority. Owner selected this Mac's existing Orca routine and authorized SSH alias; GitHub remains the test/build/release artifact producer. No GitHub deployment environment, SSH secret or runner is needed.

## Source and release completion

The existing upstream-sync and release-PR machinery remains responsible for selecting reviewed source within its existing authority. This change continues PR #213 from immutable commit `bdc6afe411a51c82bd6fd06e67b1ed880e5caea9`, incorporating fork main `554ffbebd63275509fabb0d6fa546e5d6be45fd4`. PR #213 remains separately open; its legacy helper and regression assertions are preserved.

`fork-tag.yml` checks an existing tag against the requested commit and explicitly dispatches `release.yaml` on `main`. GitHub supports `workflow_dispatch` with `GITHUB_TOKEN`; token-created tag/release events alone do not provide reliable chaining. The release workflow tests and compiles the exact tag commit, requires equality with current main, and retains committed model catalogs. Catalog updates must enter source review before release.

All platform builds depend on those tests and verify the resolved commit. The release stays draft until every matrix succeeds. Parallel partial-checksum publication and asset overwrites are removed. The final job publishes checksums and `kr01-manifest.json`, binding the archive and executable digests to the source, release workflow run, attempt and sequence number. Draft creation retains six attempts with 5/10/20/40/40-second capped backoff for transient failures. A fresh invocation refuses every existing draft/final release; within one invocation, a lost create response can be reconciled only to an empty draft bearing its unique marker and exact tag/source/notes. Authenticated bounded release inventory includes drafts, and creation verifies the existing tag resolves to the tested source. No existing release is edited or overwritten. Failed runs leave a draft for attended review.

The Mac discovers the manifest from the latest stable immutable release and independently verifies repository, workflow ID/path, event, default branch, successful completion, run/attempt/sequence, tag resolution, ancestry/current main, uploaded GitHub asset digests, unique checksum entry, archive safety, ELF architecture, and binary digest. The successful release run contains exact-source tests/compile and all complete build jobs; a release event alone is insufficient. Currentness is checked again immediately before SSH. A concurrent main update after that final API check remains a narrow distributed-system race; host sequence checks prevent reversal.

## Trusted Mac execution

`pipeline.py deploy latest` requires all of:
- Explicit process-local `CPA_KR01_AUTO_DEPLOY=true` after production review.
- Existing private `CPA_KR01_PIN_MACHINE_ID`, never printed or committed.
- macOS execution and clean deployment tooling at the exact current fork-main commit.
- Existing SSH alias `kr01`, BatchMode, StrictHostKeyChecking=yes, UpdateHostKeys=no, and the Mac's existing known_hosts/access.
- Complete immutable latest release and successful source-specific release run evidence.

Only reviewed current-main tooling is sent over the existing SSH channel. PR source/artifacts never receive production credentials or execute privileged deployment logic. There is no GitHub privileged deployment job. The earlier GitHub SSH/environment draft is preserved in PR history and superseded by the owner’s Mac execution choice.

The fixed bounded transport sends candidate/manifest/private identity plus trusted transaction code to a temporary host directory. It creates no persistent service or access. SSH disconnects produce an unknown outcome; inspect the host receipt before retrying. Existing host keys are never scanned, accepted opportunistically or changed.

## Single existing service transaction

`single-live.py` uses the reviewed legacy helper's bounded systemd/listener/health assertions. It never invokes the installer, creates a unit, starts a canary, or binds8318. Both operator paths contend on `/root/cliproxyapi-ops/upgrade.lock.d`; unknown/stale locks require inspection.

Preflight binds private machine ID, Debian/aarch64, fixed working directory, exact existing user unit fragment/drop-in/command, default variant, one exact live executable/PID, one exact loopback8317listener, free8318, inactive system unit, health, and candidate content. Non-serving `--version` probes are bounded5seconds; the version prints its banner and may exit2for the unsupported flag. The loaded live executable is checked through `/proc/<MainPID>/exe` and disk. Numeric stable version comparison refuses downgrade and same-version replacement; a recorded successful identical run verifies health and exits idempotently.

Config, plugin-store environment, unit/drop-in and plugin files are hashed for preservation. Auth and plugin data remain in place; credentials may refresh legitimately, so auth files are never copied back. No config, credential, environment, plugin or store migration is performed. Existing regular host paths and rollback disk headroom are required.

Before stopping, binary/version/variant are copied to a unique rollback directory and every copied file is content-bound into a private receipt. A prepared state is recorded. After drift and single-instance checks, only the exact user unit stops; MainPID zero and no CPA process/listener are required before atomic replacement of those three deployment files. Starting the same unit must prove candidate version/full source commit, digest, health, unchanged protected files and exactly one process/listener.

Caught failure/interrupt after stop invokes bounded rollback from the in-memory content-bound snapshot. Recovery checks the receipt and every restored file, stops the same unit, restores the three files, starts it and repeats original identity/health/single-instance/preservation proof. A verified rollback remains a failed deployment. Unverified rollback or an unsettled receipt blocks later runs. The existing lock protects against operator overlap; successful duplicate and older-sequence handling prevent replay.

Single-live preflight replaces simultaneous canary assurance with exact-source tests, complete immutable provenance, static ELF/archive checks, non-serving probes, and a maintenance-window switch with rollback. **Availability and plugin runtime compatibility are first exercised when the existing service starts the candidate.** There is a bounded service interruption. Host power loss, SIGKILL, disk failure, external config/plugin mutation and SSH ambiguity need attended inspection; prepared/failed receipts are sticky. `/healthz` provides no upstream inference smoke-test coverage.

## Existing Orca routine and owner checklist

See [ORCA-PROMPT.md](ORCA-PROMPT.md) for the proposed prompt/precheck, independent maintenance-PR and release eligibility, and exact automation ID. Only the coordinator changes that routine after review. No additional automation, schedule, recurring polling, connector or webhook is created. Existing02:00/12:00Asia/Tokyo cadence remains a scheduled check; instant after-sync execution requires a supported trigger selected separately by the owner.

1. Review PR #215 and preserved PR #213 assertions; require green exact-head GitHub full Go tests/server compile/Solaris cross-build, legacy shell tests, new provenance/transaction tests and workflow syntax checks. Keep merge/tag/release authority separate from deployment approval.
2. Protect current-main release/deployment code through owner-approved branch controls. The observed main is unprotected; trusted-main assumptions depend on those controls.
3. Enable immutable releases only through an approved repository-setting decision. Observed latest `v8.1.16-0` is mutable, lacks the new manifest and will be refused. This preparation publishes no release.
4. Confirm existing Mac gh access, strict known_hosts and authorized `kr01` SSH alias. Securely supply the existing private machine pin by name only. No access/credential changes are needed or authorized here.
5. Inspect existing ops/state/rollbacks directories, lock, fixed user unit, baseline binary/version/health, one live process, inactive system unit and free8318. Resolve unknown receipt/lock states through attended recovery; automatic code never clears them.
6. Coordinator updates the existing routine/precheck after review and authorizes the one process-local enable variable only when production acceptance is ready. Missing/false gate remains report-only. An active transaction owns completion or rollback even if future runs are disabled.

## Read-only AGENTS.md guard bootstrap

Owner selected a fail-only `pull_request` guard. Its sole token permission is `pull-requests: read`; it runs inline GitHub API logic with no checkout, comments, close operation, production secrets or policy change. Paginated base-repository PR file inspection checks current and previous filenames, including nested AGENTS.md deletion/rename, and fails closed for incomplete/duplicate listings or head/base movement during inspection. More than GitHub's file-list cap is refused through total-count comparison.

The restricted `pull_request_target` definition on current main can still produce its old zero-job startup failure until the replacement reaches the trusted base. Branch syntax/contract tests establish the replacement's logic; actual new guard execution must be observed before claiming the bootstrap resolved. Parent must inspect and separately authorize any merge/bootstrap, with required-check configuration unchanged.

## Validation and limits

All validation runs exclusively in GitHub CI. Read-only local Git/SSH/source inspection supports implementation. New tests use fake GitHub responses and temporary host trees; unchanged legacy tests cover bounded systemd/ss parsing, locks, signal cleanup, path guards and restore failures. Real SSH execution, immutable publication, production plugins and power-loss recovery remain gated coverage. No local test/build/lint, Docker invocation, production deployment/restart or automation edit is part of this preparation.

References:
- https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_dispatch
- https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow
- https://docs.github.com/en/repositories/releasing-projects-on-github/about-releases#immutable-releases
