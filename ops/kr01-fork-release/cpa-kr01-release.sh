#!/usr/bin/env bash
# Guarded kr01 canary-then-promote for pinned karlorz/CLIProxyAPI v8.1.15-0.
# Default is plan/dry-run. Mutations require CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP
# on the allowlisted host. Never runs cliproxyapi-installer.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC1091
source "${SCRIPT_DIR}/lib/cpa-kr01-release.inc.sh"

usage() {
  cat >&2 <<'USAGE'
Usage: cpa-kr01-release.sh <command>

Commands:
  plan            Read-only plan (default). SSH probe if not on kr01.
  status          Read-only local/host facts.
  canary          Isolated loopback canary on 127.0.0.1:8318 (execute token required).
  stop-canary     Stop and disable the canary unit (execute token required).
  promote         Stop canary, snapshot live, replace live binary, prove health (execute token).
  rollback        Restore the latest rollback snapshot binary/version/variant (execute token).
  install-runbook Archive host UPGRADE-RUNBOOK.md and install the proposed file (execute token).

Pinned tag: v8.1.15-0 (karlorz/CLIProxyAPI linux_aarch64). Does not float to latest.
Mutations require: CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP
CPA_KR01_CHECK_MODELS remains unapproved; no /v1/models HTTP request is sent.
USAGE
}

COMMAND="${1:-plan}"
PIN_FILE="${SCRIPT_DIR}/pins/v8.1.15-0.env"
PROPOSED_RUNBOOK="${SCRIPT_DIR}/host/UPGRADE-RUNBOOK.md"

cpa_kr01_umask
cpa_kr01_load_pin "$PIN_FILE"
cpa_kr01_paths_init
cpa_kr01_canary_name_avoids_installer_pkill

cleanup() {
  if [[ "${CPA_KR01_CANARY_GUARD:-0}" == 1 ]]; then
    CPA_KR01_CANARY_GUARD=0
    cpa_kr01_stop_owned_canary || echo "ERROR: canary cleanup failed" >&2
  fi
  if [[ "${CPA_KR01_PROMOTE_GUARD:-0}" == 1 ]]; then
    CPA_KR01_PROMOTE_GUARD=0
    cpa_kr01_log "promote guard: rolling back after signal or failure"
    cpa_kr01_rollback_inner || echo "ERROR: promote guard rollback failed" >&2
  fi
  cpa_kr01_unlock
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

prepare_ops_dirs() {
  mkdir -p "$CPA_KR01_OPS_DIR" "$CPA_KR01_CACHE_DIR" "$CPA_KR01_ROLLBACK_DIR" "$CPA_KR01_STATE_DIR" "$CPA_KR01_RUNBOOK_ARCHIVE_DIR"
  chmod 0700 "$CPA_KR01_OPS_DIR" "$CPA_KR01_CACHE_DIR" "$CPA_KR01_ROLLBACK_DIR" "$CPA_KR01_STATE_DIR" "$CPA_KR01_RUNBOOK_ARCHIVE_DIR"
}

print_plan() {
  cat <<EOF
PINNED_RELEASE ${CPA_KR01_PIN_TAG} ${CPA_KR01_PIN_REPO}
ASSET ${CPA_KR01_PIN_ASSET}
ASSET_SHA256 ${CPA_KR01_PIN_ASSET_SHA256}
CHECKSUMS_SHA256 ${CPA_KR01_PIN_CHECKSUMS_SHA256}
URL ${CPA_KR01_PIN_ASSET_URL}
LIVE_DIR ${CPA_KR01_LIVE_DIR}
CANARY_DIR ${CPA_KR01_CANARY_DIR} bin=${CPA_KR01_CANARY_BIN_NAME} port=${CPA_KR01_CANARY_PORT}
ROLLBACK_DIR ${CPA_KR01_ROLLBACK_DIR} (outside installer 2-version cleanup)
LOCK ${CPA_KR01_LOCK_PATH}.d
LIVE_UNIT user ${CPA_KR01_LIVE_UNIT} (stop/start only; drop-in preserved)
SYSTEM_UNIT leftover file preserved if disabled; refuse if active
INSTALLER never execute ${CPA_KR01_INSTALLER_PATH} upgrade/install
INTERRUPTION live promote stops user ${CPA_KR01_LIVE_UNIT}; in-flight sessions drop for a few seconds
MODELS_CHECK default off (CPA_KR01_CHECK_MODELS=1 after parent approval)
EXECUTE_TOKEN required for canary/promote/rollback/stop-canary/install-runbook
EOF
}

cmd_plan() {
  print_plan
  if cpa_kr01_on_allowlisted_host; then
    echo "HOST allowlisted-local"
    cmd_status
  else
    echo "HOST not-allowlisted; attempting read-only ssh ${CPA_KR01_SSH_ALIAS}"
    if cpa_kr01_remote_readonly_probe; then
      echo "PROBE ok"
    else
      echo "PROBE failed (read-only); live facts unavailable this run"
    fi
  fi
  echo "NEXT parent reviews this tooling, then on kr01: CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP $0 canary"
}

cmd_status() {
  echo "live_version=$(tr -d '[:space:]' <"${CPA_KR01_LIVE_DIR}/version.txt" 2>/dev/null || echo missing)"
  echo "live_variant=$(tr -d '[:space:]' <"${CPA_KR01_LIVE_DIR}/asset-variant.txt" 2>/dev/null || echo missing)"
  if [[ -f "$CPA_KR01_LIVE_BIN" ]]; then
    echo "live_sha=$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")"
  fi
  cpa_kr01_system_unit_state
  if command -v systemctl >/dev/null 2>&1; then
    echo "user_active=$(systemctl --user is-active "${CPA_KR01_LIVE_UNIT}" 2>/dev/null || echo unknown)"
    echo "canary_active=$(systemctl --user is-active "${CPA_KR01_CANARY_UNIT}" 2>/dev/null || echo unknown)"
  fi
  if [[ -f "$CPA_KR01_INSTALLER_PATH" ]]; then
    echo "installer_owner=$(grep -E '^REPO_OWNER=' "$CPA_KR01_INSTALLER_PATH" | tr -d '"')"
  fi
}

verify_installer_not_retargeted() {
  if [[ -f "$CPA_KR01_INSTALLER_PATH" ]]; then
    grep -q 'REPO_OWNER="karlorz"' "$CPA_KR01_INSTALLER_PATH" || \
      cpa_kr01_die "on-host installer REPO_OWNER is not karlorz; refuse"
  fi
}

stage_verified_binary() {
  local dest="$1"
  local cache_asset="${CPA_KR01_CACHE_DIR}/${CPA_KR01_PIN_ASSET}"
  local cache_sums="${CPA_KR01_CACHE_DIR}/${CPA_KR01_PIN_CHECKSUMS}"
  prepare_ops_dirs
  if [[ ! -f "$cache_sums" ]] || [[ "$(cpa_kr01_sha256 "$cache_sums")" != "$CPA_KR01_PIN_CHECKSUMS_SHA256" ]]; then
    cpa_kr01_require_cmd curl
    curl -fsSL --proto '=https' --tlsv1.2 -o "${cache_sums}.tmp" "$CPA_KR01_PIN_CHECKSUMS_URL"
    mv "${cache_sums}.tmp" "$cache_sums"
  fi
  cpa_kr01_verify_checksums_file "$cache_sums"
  if [[ ! -f "$cache_asset" ]] || [[ "$(cpa_kr01_sha256 "$cache_asset")" != "$CPA_KR01_PIN_ASSET_SHA256" ]]; then
    cpa_kr01_require_cmd curl
    curl -fsSL --proto '=https' --tlsv1.2 -o "${cache_asset}.tmp" "$CPA_KR01_PIN_ASSET_URL"
    mv "${cache_asset}.tmp" "$cache_asset"
  fi
  cpa_kr01_verify_asset_file "$cache_asset"
  local inspect
  inspect="$(cpa_kr01_archive_members_unsafe "$cache_asset" || true)"
  [[ "$inspect" == OK*$'\n'* ]] || {
    echo "$inspect" >&2
    cpa_kr01_die "archive failed traversal-safe inspection"
  }
  cpa_kr01_extract_binary "$cache_asset" "$dest"
  cpa_kr01_require_elf_aarch64 "$dest"
  chmod 0755 "$dest"
  cpa_kr01_extract_named "$cache_asset" "$CPA_KR01_EXAMPLE_CACHE" "config.example.yaml"
  cpa_kr01_verify_example_v8 "$CPA_KR01_EXAMPLE_CACHE"
}

record_binary_sha() {
  local bin="$1"
  prepare_ops_dirs
  cpa_kr01_sha256 "$bin" >"$CPA_KR01_RECORDED_BIN_SHA"
  chmod 0600 "$CPA_KR01_RECORDED_BIN_SHA"
}

cmd_canary() {
  cpa_kr01_require_execute_token
  cpa_kr01_require_allowlisted_host
  cpa_kr01_lock
  cpa_kr01_require_ss
  cpa_kr01_refuse_active_system_unit
  verify_installer_not_retargeted
  prepare_ops_dirs
  cpa_kr01_wait_ready "127.0.0.1" "$CPA_KR01_LIVE_PORT" "$CPA_KR01_LIVE_UNIT" "$CPA_KR01_LIVE_BIN"
  rm -f "${CPA_KR01_STATE_DIR}/canary-ok"
  cpa_kr01_canary_preflight
  if cpa_kr01_canary_unit_is_ours; then
    cpa_kr01_stop_owned_canary || cpa_kr01_die "owned canary stop failed"
  elif [[ -e "$CPA_KR01_CANARY_UNIT_PATH" ]]; then
    cpa_kr01_die "unknown canary unit present; will not stop it"
  fi
  cpa_kr01_port_free "127.0.0.1" "$CPA_KR01_CANARY_PORT" || \
    cpa_kr01_die "port ${CPA_KR01_CANARY_PORT} occupied or bind check failed; refuse before writing tree"
  cpa_kr01_snapshot_live_metadata "${CPA_KR01_STATE_DIR}/live-at-canary.json"
  mkdir -p "${CPA_KR01_CANARY_DIR}/auths" "${CPA_KR01_CANARY_DIR}/data" \
    "${CPA_KR01_CANARY_DIR}/.config" "${CPA_KR01_CANARY_DIR}/.local/share"
  chmod 0700 "$CPA_KR01_CANARY_DIR" "${CPA_KR01_CANARY_DIR}/auths" "${CPA_KR01_CANARY_DIR}/data"
  printf '%s\n' "$CPA_KR01_PIN_TAG cpa-canary" >"$CPA_KR01_CANARY_OWNED_MARKER"
  chmod 0600 "$CPA_KR01_CANARY_OWNED_MARKER"
  stage_verified_binary "$CPA_KR01_CANARY_BIN"
  record_binary_sha "$CPA_KR01_CANARY_BIN"
  cpa_kr01_probe_identity "$CPA_KR01_CANARY_BIN" "$CPA_KR01_PIN_VERSION"
  cpa_kr01_write_synthetic_config "${CPA_KR01_CANARY_DIR}/config.yaml" "${CPA_KR01_CANARY_DIR}/auths" "$CPA_KR01_CANARY_PORT"
  cpa_kr01_parse_canary_keys_count "${CPA_KR01_CANARY_DIR}/config.yaml" >/dev/null
  cpa_kr01_write_canary_unit "$CPA_KR01_CANARY_UNIT_PATH"
  cpa_kr01_user_systemctl daemon-reload
  CPA_KR01_CANARY_GUARD=1
  if ! cpa_kr01_user_systemctl start "${CPA_KR01_CANARY_UNIT}"; then
    if ! cpa_kr01_stop_owned_canary; then
      cpa_kr01_die "canary start failed and owned stop failed"
    fi
    CPA_KR01_CANARY_GUARD=0
    cpa_kr01_die "canary start failed; owned unit stopped"
  fi
  if ! cpa_kr01_wait_ready "127.0.0.1" "$CPA_KR01_CANARY_PORT" "$CPA_KR01_CANARY_UNIT" "$CPA_KR01_CANARY_BIN"; then
    if ! cpa_kr01_stop_owned_canary; then
      cpa_kr01_die "canary readiness failed and owned stop failed"
    fi
    cpa_kr01_die "canary readiness failed; owned unit stopped"
  fi
  local sha
  sha="$(cpa_kr01_sha256 "$CPA_KR01_CANARY_BIN")"
  cpa_kr01_write_canary_ok "${CPA_KR01_STATE_DIR}/canary-ok" "$sha"
  CPA_KR01_CANARY_GUARD=0
  cpa_kr01_log "canary ready on 127.0.0.1:${CPA_KR01_CANARY_PORT} pin ${CPA_KR01_PIN_VERSION}"
}

cmd_stop_canary() {
  cpa_kr01_require_execute_token
  cpa_kr01_require_allowlisted_host
  cpa_kr01_lock
  cpa_kr01_stop_owned_canary || cpa_kr01_die "owned canary stop failed"
}

save_rollback_snapshot() {
  local stamp
  stamp="$(date -u +%Y%m%dT%H%M%SZ)"
  local dest="${CPA_KR01_ROLLBACK_DIR}/${stamp}-pre-${CPA_KR01_PIN_VERSION}"
  mkdir -p "$dest"
  chmod 0700 "$dest"
  cpa_kr01_copy_file_mode "$CPA_KR01_LIVE_BIN" "${dest}/cli-proxy-api" 0755
  if [[ -f "${CPA_KR01_LIVE_DIR}/version.txt" ]]; then
    cpa_kr01_copy_file_mode "${CPA_KR01_LIVE_DIR}/version.txt" "${dest}/version.txt" 0600
  fi
  if [[ -f "${CPA_KR01_LIVE_DIR}/asset-variant.txt" ]]; then
    cpa_kr01_copy_file_mode "${CPA_KR01_LIVE_DIR}/asset-variant.txt" "${dest}/asset-variant.txt" 0600
  fi
  if [[ -f "${CPA_KR01_LIVE_DIR}/config.yaml" ]]; then
    cpa_kr01_copy_file_mode "${CPA_KR01_LIVE_DIR}/config.yaml" "${dest}/config.yaml" 0600
  fi
  cpa_kr01_snapshot_live_metadata "${dest}/metadata.json" >/dev/null
  printf '%s\n' "$dest" >"${CPA_KR01_STATE_DIR}/latest-rollback"
  chmod 0600 "${CPA_KR01_STATE_DIR}/latest-rollback"
  printf '%s\n' "$dest"
}

cmd_promote() {
  cpa_kr01_require_execute_token
  cpa_kr01_require_allowlisted_host
  cpa_kr01_lock
  cpa_kr01_refuse_active_system_unit
  verify_installer_not_retargeted
  prepare_ops_dirs
  [[ -f "${CPA_KR01_STATE_DIR}/live-at-canary.json" ]] || cpa_kr01_die "live-at-canary snapshot missing; refuse promote"
  if cpa_kr01_live_already_pinned; then
    cpa_kr01_log "live already ${CPA_KR01_PIN_VERSION} with recorded sha; idempotent skip"
    cpa_kr01_stop_owned_canary || cpa_kr01_die "owned canary stop failed on idempotent skip"
    return 0
  fi
  cpa_kr01_require_canary_ok
  [[ -x "$CPA_KR01_CANARY_BIN" ]] || cpa_kr01_die "canary binary missing"
  cpa_kr01_require_elf_aarch64 "$CPA_KR01_CANARY_BIN"
  if ! cpa_kr01_metadata_changed "${CPA_KR01_STATE_DIR}/live-at-canary.json"; then
    cpa_kr01_die "live state changed since canary snapshot; competing operator suspected"
  fi
  cpa_kr01_stop_owned_canary || cpa_kr01_die "owned canary stop failed before promote"
  local snap
  snap="$(save_rollback_snapshot)"
  cpa_kr01_log "rollback snapshot ${snap}"
  local meta_sha file_sha
  meta_sha="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("binary_sha256") or "")' "${snap}/metadata.json")"
  file_sha="$(cpa_kr01_sha256 "${snap}/cli-proxy-api")"
  [[ "$meta_sha" == "$file_sha" && -n "$meta_sha" ]] || cpa_kr01_die "rollback snapshot binary sha mismatch before live stop"
  cpa_kr01_log "stopping user unit ${CPA_KR01_LIVE_UNIT}; live sessions will drop"
  cpa_kr01_stop_live_verified || cpa_kr01_die "live stop failed or partial; live start attempted"
  CPA_KR01_PROMOTE_GUARD=1
  if ! cpa_kr01_promote_apply; then
    CPA_KR01_PROMOTE_GUARD=0
    if ! cpa_kr01_rollback_inner; then
      cpa_kr01_die "promote failed and rollback failed"
    fi
    cpa_kr01_die "promote failed; rollback verified"
  fi
  CPA_KR01_PROMOTE_GUARD=0
  cpa_kr01_log "promote complete ${CPA_KR01_PIN_VERSION}; live config/auth/plugin-store drop-in untouched"
}

cmd_rollback() {
  cpa_kr01_require_execute_token
  cpa_kr01_require_allowlisted_host
  cpa_kr01_lock
  cpa_kr01_refuse_active_system_unit
  if ! cpa_kr01_rollback_inner; then
    cpa_kr01_die "rollback failed verification"
  fi
}

cmd_install_runbook() {
  cpa_kr01_require_execute_token
  cpa_kr01_require_allowlisted_host
  cpa_kr01_lock
  prepare_ops_dirs
  [[ -f "$PROPOSED_RUNBOOK" ]] || cpa_kr01_die "proposed runbook missing"
  local live_runbook="${CPA_KR01_LIVE_DIR}/UPGRADE-RUNBOOK.md"
  if [[ -f "$live_runbook" ]]; then
    cpa_kr01_copy_file_mode "$live_runbook" "${CPA_KR01_RUNBOOK_ARCHIVE_DIR}/UPGRADE-RUNBOOK.md.pre-${CPA_KR01_PIN_VERSION}" 0600
  fi
  cpa_kr01_copy_file_mode "$PROPOSED_RUNBOOK" "$live_runbook" 0644
  cpa_kr01_log "installed proposed runbook; previous file archived under ${CPA_KR01_RUNBOOK_ARCHIVE_DIR}"
}

case "$COMMAND" in
  -h|--help|help) usage ;;
  plan|dry-run|dryrun) cmd_plan ;;
  status) cmd_status ;;
  canary) cmd_canary ;;
  stop-canary) cmd_stop_canary ;;
  promote) cmd_promote ;;
  rollback) cmd_rollback ;;
  install-runbook) cmd_install_runbook ;;
  upgrade|install)
    cpa_kr01_installer_forbidden
    ;;
  *)
    usage
    cpa_kr01_die "unknown command: $COMMAND"
    ;;
esac
