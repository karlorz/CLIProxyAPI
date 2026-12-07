# Prepared automatic kr01 release deployment

Production enablement requires a separate owner decision. The repository gate is absent by default, so preparation and pull-request CI have no production access.

## Source and event chain

The existing upstream-sync and release-PR review/merge machinery remains responsible for selecting source. This change continues PR #213 from immutable commit `bdc6afe411a51c82bd6fd06e67b1ed880e5caea9`, incorporating fork main `554ffbebd63275509fabb0d6fa546e5d6be45fd4`. PR #213 remains separately open for review; this follow-up contains its unchanged helper and regression files.

`fork-tag.yml` checks an existing tag against the requested commit and explicitly dispatches `release.yaml` on `main`. GitHub supports `workflow_dispatch` with `GITHUB_TOKEN`; a token-created tag/release alone does not reliably initiate another workflow. The release workflow tests and compiles the exact tag commit, requires equality with current main, and retains committed model catalogs. Catalog updates must enter source review before release.

All platform builds depend on those tests and check the resolved commit. The release stays a draft until every matrix succeeds. Parallel partial-checksum publication and asset overwrites are removed. The final job publishes checksums and `kr01-manifest.json`, binding the archive and executable digests to the source, release workflow run, attempt and sequence number. Failed runs leave a draft for operator review; automatic retries never overwrite it.

`kr01-deploy.yml` listens to successful `release` **workflow completion**, with a default-branch filter. It loads deployment code only from the immutable default-branch SHA supplied by the `workflow_run` event. It never checks out triggering source or downloads executable workflow artifacts. The verifier independently checks repository, workflow ID/path, event, default branch, success, run/attempt/sequence, latest stable release, immutable publication, tag resolution, ancestry, current main, uploaded asset digests, unique checksum entry, archive paths, ELF architecture, and binary digest. Source currentness is checked again immediately before SSH. A concurrent main update after that final API check remains a narrow distributed-system race; host replay checks still prevent sequence reversal.

References:
- https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_run
- https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow
- https://docs.github.com/en/repositories/releasing-projects-on-github/about-releases#immutable-releases

## Single existing service transaction

The production entrypoint is `single-live.py`. It uses the reviewed helper's bounded systemd, listener, and health assertions. It never invokes the installer, creates a unit, starts a canary, or binds 8318. Both the legacy operator path and this transaction contend on `/root/cliproxyapi-ops/upgrade.lock.d`; unknown/stale locks require operator inspection.

Preflight binds the private machine ID, Debian/aarch64, fixed working directory, exact existing user unit fragment/drop-in/command, default variant, one exact live executable/PID, one exact loopback8317 listener, free8318, inactive system unit, health, and a content-verified candidate. Version probes use the non-serving `--version` invocation with a five-second bound; this version prints its banner and may exit2 for that unsupported flag. These probes never start another serving instance. The live binary is checked through `/proc/<MainPID>/exe` as well as disk.

Config, plugin-store environment, unit/drop-in and plugin files are hashed for preservation. Auth and plugin data remain in place; credentials can legitimately refresh while the service runs, so auth contents are never copied back. No config, auth, environment, plugin or store migration is performed. The transaction requires existing regular host paths and sufficient rollback space.

Before stopping, it copies binary/version/variant into a unique rollback directory and content-binds every copied file into a private receipt. It records a prepared state, checks drift, stops only the exact user unit, proves MainPID zero and no CPA process/listener, atomically replaces the three deployment files, and starts that same unit. Acceptance requires candidate version/full source commit, executable digest, health, unchanged protected files, and exactly one process/listener.

Any caught failure or interrupt after stop invokes bounded rollback from the in-memory content-bound snapshot. Recovery checks the snapshot receipt and every restored file, stops the same unit, restores binary/version/variant, starts it, and repeats old identity/health/single-instance/preservation proof. Failure remains a failed workflow even after verified rollback. Unverified rollback or an unsettled receipt blocks subsequent automatic runs. A successful duplicate run must match its full manifest and current binary; older release sequence numbers are refused. GitHub concurrency queues without cancelling an active transaction, and the host lock protects against operator overlap.

This replaces the former simultaneous canary with exact-source tests, complete immutable artifact provenance, static ELF/archive checks, non-serving version probes, and a maintenance-window single-service switch with rollback. **Availability and plugin runtime compatibility are first exercised when the existing service starts the candidate.** There is a bounded service interruption. Host power loss, SIGKILL, disk failure, external config/plugin mutation and SSH outcome ambiguity require attended inspection; a prepared/failed receipt is deliberately sticky. No claim of an upstream inference smoke test is made by `/healthz`.

## Owner enablement checklist (names only)

1. Review this follow-up PR and the unchanged PR #213 helper/assertions. Require green `pr-test-build`, including full Go tests/compile, Solaris cross-build, legacy shell regressions, new provenance/transaction regressions and workflow syntax checks. Review `release.yaml` on the default branch before any real release.
2. Protect `main` and review changes to release/deployment code. The preflight observed main unprotected; default-branch trust depends on the owner's branch controls. Merge remains separately authorized.
3. Enable GitHub immutable releases through an owner-approved repository setting. The observed latest release `v8.1.16-0` is mutable and will be refused. A new complete release using the reviewed workflow is required; this preparation publishes none.
4. Choose approved restricted SSH access, or keep the gate off. This patch provisions no key, authorized_keys entry, runner, connector, webhook or access. The receiver uses one fixed Python bundle command over standard input; an operator-created forced-command restriction must explicitly support that protocol and reject unrelated commands. This access choice remains open.
5. Create **`kr01-production`** only after approval, with required reviewers, self-review prevention, administrator bypass disabled, and exactly one custom deployment branch policy: branch `main`. The pre-environment job verifies these controls before selecting the environment. Required reviewers make execution attended; a fully unattended production rollout requires a separate security-design decision.
6. Put only the approved environment-scoped values under secret names **`KR01_SSH_TARGET`**, **`KR01_SSH_KEY`**, **`KR01_KNOWN_HOSTS`**, and **`KR01_MACHINE_ID`**. Pin a verified SSH host key; runtime key scanning is prohibited. A private machine identity must match the existing host. Keep values out of commits, comments and logs. Missing values fail closed.
7. Inspect existing ops/state/rollbacks directories, upgrade lock, fixed user unit and plugin data; confirm legacy canary inactive with8318free. Recheck baseline binary/version/health, one live process, and rollback ownership. Resolve any sticky receipt with an attended recovery review; automatic code never clears unknown state.
8. After explicit production approval, set repository variable **`CPA_KR01_AUTO_DEPLOY=true`**. Every other value, including absence, skips privileged jobs. Review the first environment approval and release evidence. Turning the variable off blocks future starts; it leaves any active transaction to complete or roll back safely.

## Validation and remaining coverage

All validation commands run exclusively in GitHub CI. Local editing and read-only source/host inspection provide implementation evidence. The new regression suite uses fake GitHub responses and temporary host trees; the unchanged legacy tests cover bounded systemd/ss parsing, locks, signal cleanup, path guards and restore failures. CI does not deploy to kr01 or exercise real SSH access, immutable release publication, production plugins or rollback under power loss. Those acceptance steps remain owner-gated.
