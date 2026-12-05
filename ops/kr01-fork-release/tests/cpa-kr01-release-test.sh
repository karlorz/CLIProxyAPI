#!/usr/bin/env bash
# Pure unit tests with temp dirs. No SSH, no live host, no CPA go tests, no Docker.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck disable=SC1091
source "${ROOT}/lib/cpa-kr01-release.inc.sh"

FAILS=0
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1" >&2; FAILS=$((FAILS + 1)); }

TMP="$(mktemp -d "${TMPDIR:-/tmp}/cpa-kr01-test.XXXXXX")"
READY_SERVER_JOB=""
cleanup_tmp() {
  if [[ -n "${READY_SERVER_JOB:-}" ]]; then
    kill "$READY_SERVER_JOB" 2>/dev/null || true
    wait "$READY_SERVER_JOB" 2>/dev/null || true
  fi
  rm -rf "$TMP"
}
trap cleanup_tmp EXIT

export CPA_KR01_ROOT="$TMP/root"
export HOME="$TMP/home"
mkdir -p "$CPA_KR01_ROOT" "$HOME"
cpa_kr01_load_pin "${ROOT}/pins/v8.1.15-0.env"
cpa_kr01_paths_init

if bash -n "${ROOT}/cpa-kr01-release.sh" && bash -n "${ROOT}/lib/cpa-kr01-release.inc.sh"; then
  pass "bash -n"
else
  fail "bash -n"
fi

if [[ "$CPA_KR01_PIN_TAG" == "v8.1.15-0" && "$CPA_KR01_PIN_ASSET_SHA256" == "1762f05685b0d5469f393949a35ccf38b1b6ca0f058924e2d08e90dba446e8c4" ]]; then
  pass "pin load"
else
  fail "pin load"
fi

bad_pin="$TMP/bad.env"
sed 's/v8.1.15-0/v8.1.99-0/g' "${ROOT}/pins/v8.1.15-0.env" >"$bad_pin"
if ( cpa_kr01_load_pin "$bad_pin" ) 2>/dev/null; then
  fail "refuse other tag"
else
  pass "refuse other tag"
fi

if cpa_kr01_canary_name_avoids_installer_pkill "cpa-canary"; then
  pass "canary name safe"
else
  fail "canary name safe"
fi
if ( cpa_kr01_canary_name_avoids_installer_pkill "cli-proxy-api-canary" ) 2>/dev/null; then
  fail "substring canary name rejected"
else
  pass "substring canary name rejected"
fi

if ( CPA_KR01_EXECUTE= cpa_kr01_require_execute_token ) 2>/dev/null; then
  fail "execute token required"
else
  pass "execute token required"
fi
if ( CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP cpa_kr01_require_execute_token ); then
  pass "execute token accepted"
else
  fail "execute token accepted"
fi

write_elf() {
  python3 - "$1" "$2" <<'PY'
import sys
path, machine = sys.argv[1], int(sys.argv[2])
hdr = bytearray(64)
hdr[0:4] = b"\x7fELF"
hdr[4] = 2
hdr[5] = 1
hdr[6] = 1
hdr[18:20] = machine.to_bytes(2, "little")
open(path, "wb").write(hdr)
PY
}

write_elf_marked() {
  local path="$1" machine="$2" marker="$3"
  write_elf "$path" "$machine"
  printf '%s\n' "$marker" >>"$path"
}

aarch="$TMP/aarch"
x86="$TMP/x86"
write_elf "$aarch" 183
write_elf "$x86" 62
if [[ "$(cpa_kr01_elf_machine "$aarch")" == "aarch64" ]]; then
  pass "elf aarch64"
else
  fail "elf aarch64"
fi
if ( cpa_kr01_require_elf_aarch64 "$x86" ) 2>/dev/null; then
  fail "elf x86_64 rejected"
else
  pass "elf x86_64 rejected"
fi

make_tar() {
  python3 - "$1" "$2" "$3" <<'PY'
import os, tarfile, sys
archive, member, payload = sys.argv[1], sys.argv[2], sys.argv[3]
with tarfile.open(archive, "w:gz") as tf:
    info = tarfile.TarInfo(member)
    data = open(payload, "rb").read()
    info.size = len(data)
    tf.addfile(info, open(payload, "rb"))
PY
}

good_tar="$TMP/good.tar.gz"
make_tar "$good_tar" "CLIProxyAPI_8.1.15-0_linux_aarch64/cli-proxy-api" "$aarch"
inspect="$(cpa_kr01_archive_members_unsafe "$good_tar")"
if [[ "$inspect" == $'OK\nCLIProxyAPI_8.1.15-0_linux_aarch64/cli-proxy-api' ]]; then
  pass "safe archive"
else
  fail "safe archive [$inspect]"
fi

out_bin="$TMP/extracted"
cpa_kr01_extract_binary "$good_tar" "$out_bin"
if [[ -x "$out_bin" ]] && [[ "$(cpa_kr01_elf_machine "$out_bin")" == "aarch64" ]]; then
  pass "extract binary"
else
  fail "extract binary"
fi

dotdot_tar="$TMP/dotdot.tar.gz"
python3 - "$dotdot_tar" "$aarch" <<'PY'
import tarfile, sys
archive, payload = sys.argv[1], sys.argv[2]
with tarfile.open(archive, "w:gz") as tf:
    info = tarfile.TarInfo("../cli-proxy-api")
    data = open(payload, "rb").read()
    info.size = len(data)
    tf.addfile(info, open(payload, "rb"))
PY
if cpa_kr01_archive_members_unsafe "$dotdot_tar" >/dev/null 2>&1; then
  fail "reject dotdot archive"
else
  pass "reject dotdot archive"
fi

abs_tar="$TMP/abs.tar.gz"
python3 - "$abs_tar" "$aarch" <<'PY'
import tarfile, sys
archive, payload = sys.argv[1], sys.argv[2]
with tarfile.open(archive, "w:gz") as tf:
    info = tarfile.TarInfo("/tmp/cli-proxy-api")
    data = open(payload, "rb").read()
    info.size = len(data)
    tf.addfile(info, open(payload, "rb"))
PY
if cpa_kr01_archive_members_unsafe "$abs_tar" >/dev/null 2>&1; then
  fail "reject absolute archive"
else
  pass "reject absolute archive"
fi

link_tar="$TMP/link.tar.gz"
python3 - "$link_tar" <<'PY'
import tarfile, sys
archive = sys.argv[1]
with tarfile.open(archive, "w:gz") as tf:
    info = tarfile.TarInfo("cli-proxy-api")
    info.type = tarfile.SYMTYPE
    info.linkname = "/etc/passwd"
    tf.addfile(info)
PY
if cpa_kr01_archive_members_unsafe "$link_tar" >/dev/null 2>&1; then
  fail "reject symlink archive"
else
  pass "reject symlink archive"
fi

cfg="$TMP/canary/config.yaml"
auth="$TMP/canary/auths"
mkdir -p "$auth"
stdout="$TMP/cfg.out"
if cpa_kr01_write_synthetic_config "$cfg" "$auth" "8318" >"$stdout" 2>"$TMP/cfg.err"; then
  if grep -q 'sk-canary-' "$stdout" "$TMP/cfg.err"; then
    fail "synthetic key leaked to stdout/stderr"
  elif [[ "$(python3 -c 'import os,stat; print(oct(stat.S_IMODE(os.stat("'"$cfg"'").st_mode)))')" == "0o600" ]] && grep -q 'port: 8318' "$cfg" && grep -q 'config-version: 8' "$cfg"; then
    pass "synthetic config"
  else
    fail "synthetic config fields/mode"
  fi
else
  fail "synthetic config write"
fi

cpa_kr01_paths_init
mkdir -p "$CPA_KR01_LIVE_DIR"
printf '8.1.12-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"
printf 'default\n' >"$CPA_KR01_LIVE_DIR/asset-variant.txt"
write_elf "$CPA_KR01_LIVE_BIN" 183
if ( cpa_kr01_snapshot_live_metadata "$TMP/snap-missing.json" ) >/dev/null 2>&1; then
  fail "snapshot missing config/unit/dropin"
else
  pass "snapshot missing config/unit/dropin"
fi
mkdir -p "$(dirname "$CPA_KR01_LIVE_UNIT_PATH")" "$(dirname "$CPA_KR01_LIVE_DROPIN_PATH")"
printf 'unit\n' >"$CPA_KR01_LIVE_UNIT_PATH"
printf 'dropin\n' >"$CPA_KR01_LIVE_DROPIN_PATH"
printf 'config: 1\n' >"$CPA_KR01_LIVE_DIR/config.yaml"
meta="$TMP/snap.json"
cpa_kr01_snapshot_live_metadata "$meta" >/dev/null
if cpa_kr01_metadata_changed "$meta" >/dev/null; then
  pass "snapshot unchanged"
else
  fail "snapshot unchanged"
fi
printf '8.1.14-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"
if cpa_kr01_metadata_changed "$meta" >/dev/null; then
  fail "snapshot detects version change"
else
  pass "snapshot detects version change"
fi

cpa_kr01_paths_init
cpa_kr01_lock
if ( cpa_kr01_lock ) 2>/dev/null; then
  fail "lock exclusive"
else
  pass "lock exclusive"
fi
cpa_kr01_unlock

if bash "${ROOT}/cpa-kr01-release.sh" upgrade >/tmp/cpa-upgrade.out 2>/tmp/cpa-upgrade.err; then
  fail "upgrade command refused"
else
  if grep -qi 'permission denied' /tmp/cpa-upgrade.err; then
    fail "upgrade command permission denied"
  elif grep -q 'cliproxyapi-installer' /tmp/cpa-upgrade.err; then
    pass "upgrade command refused"
  else
    fail "upgrade command message"
  fi
fi
rm -f /tmp/cpa-upgrade.out /tmp/cpa-upgrade.err

if bash "${ROOT}/cpa-kr01-release.sh" canary >/tmp/cpa-canary.out 2>/tmp/cpa-canary.err; then
  fail "canary without token refused"
else
  if grep -qi 'permission denied' /tmp/cpa-canary.err; then
    fail "canary without token permission denied"
  elif grep -q 'CPA_KR01_EXECUTE' /tmp/cpa-canary.err; then
    pass "canary without token refused"
  else
    fail "canary without token refused"
  fi
fi
rm -f /tmp/cpa-canary.out /tmp/cpa-canary.err

if grep -R "cliproxyapi-installer upgrade" "${ROOT}/cpa-kr01-release.sh" "${ROOT}/lib/cpa-kr01-release.inc.sh" | grep -v 'refusing to execute'; then
  fail "no installer upgrade invocation"
else
  pass "no installer upgrade invocation"
fi

# --- regressions (added 2026-12-05; not executed locally this stage; CI later) ---

mock_ident="$TMP/ident-bin"
cat >"$mock_ident" <<'EOF'
#!/bin/sh
echo "CLIProxyAPI Version: 8.1.15-0, Commit: deadbeef, BuiltAt: 2026-12-04T23:19:03Z"
echo "flag provided but not defined: -version" >&2
exit 2
EOF
chmod 0755 "$mock_ident"
if ident_out="$(cpa_kr01_probe_identity "$mock_ident" "8.1.15-0")"; then
  if [[ "$ident_out" == *"probe_exit=2"* && "$ident_out" != *"succeeded"* ]]; then
    pass "identity probe exit 2"
  else
    fail "identity probe output [$ident_out]"
  fi
else
  fail "identity probe exit 2"
fi

mock_bad="$TMP/ident-bad"
cat >"$mock_bad" <<'EOF'
#!/bin/sh
echo "CLIProxyAPI Version: 8.1.15-0, Commit: x, BuiltAt: y"
exit 1
EOF
chmod 0755 "$mock_bad"
if ( cpa_kr01_probe_identity "$mock_bad" "8.1.15-0" ) >/dev/null 2>&1; then
  fail "identity probe rejects other exits"
else
  pass "identity probe rejects other exits"
fi

cpa_kr01_paths_init
mkdir -p "$CPA_KR01_LIVE_DIR" "$CPA_KR01_STATE_DIR"
printf '8.1.15-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"
write_elf "$CPA_KR01_LIVE_BIN" 183
if ( cpa_kr01_live_already_pinned ); then
  fail "already_pinned requires recorded hash"
else
  pass "already_pinned requires recorded hash"
fi
cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN" >"$CPA_KR01_RECORDED_BIN_SHA"
if cpa_kr01_live_already_pinned; then
  pass "already_pinned with recorded hash"
else
  fail "already_pinned with recorded hash"
fi

if ( cpa_kr01_require_canary_ok ) >/dev/null 2>&1; then
  fail "promote refuses missing canary-ok/snapshot"
else
  pass "promote refuses missing canary-ok/snapshot"
fi

ln -s "$TMP/empty" "$TMP/canary-link"
if ( cpa_kr01_refuse_symlink "$TMP/canary-link" ) >/dev/null 2>&1; then
  fail "refuse symlink"
else
  pass "refuse symlink"
fi

if grep -n 'sys.argv\[4\]' "${ROOT}/lib/cpa-kr01-release.inc.sh" | grep -q key; then
  fail "key not passed as python argv"
else
  pass "key generated inside python"
fi

hex48="$(python3 -c 'print("ab"*24)')"
printf '%s\n' "access:" "  api-keys:" "    - \"sk-canary-${hex48}\"" >"$TMP/struct.yaml"
if cpa_kr01_parse_canary_keys_count "$TMP/struct.yaml" >/dev/null; then
  pass "structural canary key parse"
else
  fail "structural canary key parse"
fi

CPA_KR01_FAIL_AT=atomic_replace
if cpa_kr01_promote_apply >/dev/null 2>&1; then
  fail "failpoint atomic_replace"
else
  pass "failpoint atomic_replace"
fi
unset CPA_KR01_FAIL_AT

# Actual command failure (not only a preceding failpoint): version.txt is a directory.
mkdir -p "$CPA_KR01_CANARY_DIR" "$CPA_KR01_LIVE_DIR"
write_elf "$CPA_KR01_CANARY_BIN" 183
write_elf "$CPA_KR01_LIVE_BIN" 183
rm -f "$CPA_KR01_LIVE_DIR/version.txt"
mkdir -p "$CPA_KR01_LIVE_DIR/version.txt"
if cpa_kr01_promote_apply >/dev/null 2>&1; then
  fail "promote_apply fails when version.txt is a directory"
else
  pass "promote_apply fails when version.txt is a directory"
fi
rmdir "$CPA_KR01_LIVE_DIR/version.txt" 2>/dev/null || rm -rf "$CPA_KR01_LIVE_DIR/version.txt"
printf '8.1.12-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"

ss_in="$TMP/ss.txt"
ss_parse() { cpa_kr01_ss_parse_exact "127.0.0.1" "8318"; }
ss_expect_output() {
  local label="$1" needle="$2" out=""
  if out="$(ss_parse <"$ss_in" 2>/dev/null)" && [[ "$out" == *"$needle"* ]]; then
    pass "$label"
  else
    fail "$label [out=$out]"
  fi
}
ss_expect_empty() {
  local label="$1" out=""
  if out="$(ss_parse <"$ss_in" 2>/dev/null)"; then
    if [[ -z "$out" ]]; then
      pass "$label"
    else
      fail "$label [out=$out]"
    fi
  else
    fail "$label [parser rejected]"
  fi
}
ss_expect_reject() {
  local label="$1"
  if ss_parse <"$ss_in" >/dev/null 2>&1; then
    fail "$label"
  else
    pass "$label"
  fi
}

printf '%s\n' 'LISTEN 0 4096 127.0.0.1:83180 0.0.0.0:* users:(("x",pid=1,fd=1))' >"$ss_in"
ss_expect_empty "exact port 8318 does not match 83180"
printf '%s\n' 'LISTEN 0 4096 [::]:83180 [::]:* users:(("x",pid=1,fd=1))' >"$ss_in"
ss_expect_empty "exact port 8318 does not match IPv6 83180"
printf '%s\n' 'LISTEN 0 4096 127.0.0.1:8318 0.0.0.0:* users:(("x",pid=1,fd=1))' >"$ss_in"
ss_expect_output "exact port 8318 matches" '127.0.0.1:8318'
printf '%s\n' 'LISTEN 0 4096 10.1.2.3:9999 127.0.0.1:8318 users:(("x",pid=1,fd=1))' >"$ss_in"
ss_expect_empty "peer-address port is not a local bind match"

for bind in '0.0.0.0:8318' '*:8318' '[::]:8318' ':::8318' '[::1]:8318' '127.0.0.2:8318'; do
  printf 'LISTEN 0 4096 %s 0.0.0.0:* users:(("x",pid=1,fd=1))\n' "$bind" >"$ss_in"
  ss_expect_reject "reject off-loopback bind $bind"
done

printf '%s\n' \
  'LISTEN 0 4096 127.0.0.1:8318 0.0.0.0:* users:(("x",pid=1,fd=1))' \
  'LISTEN 0 4096 [::]:8318 [::]:* users:(("x",pid=2,fd=2))' >"$ss_in"
ss_expect_reject "wildcard bind rejected even when loopback bind present"

snapdir="$TMP/rollback-mismatch"
mkdir -p "$snapdir" "$CPA_KR01_STATE_DIR"
write_elf "$snapdir/cli-proxy-api" 183
printf '%s\n' '{"binary_sha256":"deadbeef","version_present":false,"variant_present":false,"version":"8.1.12-0"}' >"$snapdir/metadata.json"
printf '%s\n' "$snapdir" >"$CPA_KR01_STATE_DIR/latest-rollback"
if ( cpa_kr01_rollback_inner ) >/dev/null 2>&1; then
  fail "rollback refuses sha mismatch before live stop"
else
  pass "rollback refuses sha mismatch before live stop"
fi

if ( PATH="$TMP/empty-bin" cpa_kr01_require_ss ) >/dev/null 2>&1; then
  fail "ss required"
else
  pass "ss required"
fi

absent_dir="$TMP/absent-meta"
mkdir -p "$absent_dir"
printf 'x\n' >"$CPA_KR01_LIVE_DIR/version.txt"
if cpa_kr01_restore_optional "$absent_dir/nope" "$CPA_KR01_LIVE_DIR/version.txt" "false" 0644; then
  if [[ ! -f "$CPA_KR01_LIVE_DIR/version.txt" ]]; then
    pass "restore absent version.txt"
  else
    fail "restore absent version.txt still present"
  fi
else
  fail "restore absent version.txt"
fi

if ( CPA_KR01_CHECK_MODELS=1 cpa_kr01_models_check "http://127.0.0.1:8317/v1/models" "$cfg" >/tmp/cpa-models.out 2>/tmp/cpa-models.err ); then
  fail "models check live refused"
else
  if grep -q 'sk-canary-' /tmp/cpa-models.out /tmp/cpa-models.err 2>/dev/null; then
    fail "models check leaked key"
  else
    pass "models check live refused without leak"
  fi
fi
rm -f /tmp/cpa-models.out /tmp/cpa-models.err

# --- mocked CLI / readiness / preflight / rollback / signal (CI only) ---

if grep -q "trap 'exit 130' INT" "${ROOT}/cpa-kr01-release.sh" \
  && grep -q "trap 'exit 143' TERM" "${ROOT}/cpa-kr01-release.sh" \
  && grep -q "trap cleanup EXIT" "${ROOT}/cpa-kr01-release.sh"; then
  pass "CLI trap lines preserved"
else
  fail "CLI trap lines preserved"
fi

sigdir="$TMP/sig"
mkdir -p "$sigdir"
if bash -c 'cleanup(){ printf "cleaned\n" >"$0"; }; trap cleanup EXIT; trap "exit 130" INT; kill -INT $$' "$sigdir/int.out"; then
  fail "INT trap exit 130"
else
  code=$?
  if [[ "$code" -eq 130 && -f "$sigdir/int.out" && "$(cat "$sigdir/int.out")" == "cleaned" ]]; then
    pass "INT trap exit 130 with cleanup evidence"
  else
    fail "INT trap exit 130 with cleanup evidence [code=$code]"
  fi
fi
if bash -c 'cleanup(){ printf "cleaned\n" >"$0"; }; trap cleanup EXIT; trap "exit 143" TERM; kill -TERM $$' "$sigdir/term.out"; then
  fail "TERM trap exit 143"
else
  code=$?
  if [[ "$code" -eq 143 && -f "$sigdir/term.out" && "$(cat "$sigdir/term.out")" == "cleaned" ]]; then
    pass "TERM trap exit 143 with cleanup evidence"
  else
    fail "TERM trap exit 143 with cleanup evidence [code=$code]"
  fi
fi

if CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP bash "${ROOT}/cpa-kr01-release.sh" stop-canary >/tmp/cpa-stop.out 2>/tmp/cpa-stop.err; then
  fail "CLI stop-canary without machine id"
else
  if grep -qi 'permission denied' /tmp/cpa-stop.err; then
    fail "CLI stop-canary permission denied"
  elif grep -q 'CPA_KR01_PIN_MACHINE_ID' /tmp/cpa-stop.err; then
    pass "CLI stop-canary requires nonempty machine id"
  else
    fail "CLI stop-canary requires nonempty machine id"
  fi
fi
rm -f /tmp/cpa-stop.out /tmp/cpa-stop.err

if CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP bash "${ROOT}/cpa-kr01-release.sh" rollback >/tmp/cpa-rb.out 2>/tmp/cpa-rb.err; then
  fail "CLI rollback without machine id"
else
  if grep -qi 'permission denied' /tmp/cpa-rb.err; then
    fail "CLI rollback permission denied"
  elif grep -q 'CPA_KR01_PIN_MACHINE_ID' /tmp/cpa-rb.err; then
    pass "CLI rollback requires nonempty machine id"
  else
    fail "CLI rollback requires nonempty machine id"
  fi
fi
rm -f /tmp/cpa-rb.out /tmp/cpa-rb.err

fake="$TMP/fakebin"
mkdir -p "$fake"
cpa_kr01_paths_init
rm -rf "$CPA_KR01_CANARY_DIR"
rm -f "$CPA_KR01_CANARY_UNIT_PATH"
mkdir -p "$CPA_KR01_CANARY_DIR"
cat >"$fake/ss" <<'EOF'
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:8318 0.0.0.0:* users:(("other",pid=9,fd=1))
SS
EOF
chmod 0755 "$fake/ss"
if ( PATH="$fake:$PATH" cpa_kr01_canary_preflight ) >"$TMP/preflight-unknown.out" 2>"$TMP/preflight-unknown.err"; then
  fail "preflight unknown occupant via ss parse"
else
  if grep -q 'loopback canary port occupied by unknown process' "$TMP/preflight-unknown.err"; then
    pass "preflight unknown occupant via ss parse"
  else
    fail "preflight unknown occupant via ss parse [wrong reason]"
  fi
fi
cat >"$fake/ss" <<'EOF'
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:83180 0.0.0.0:* users:(("other",pid=9,fd=1))
SS
EOF
chmod 0755 "$fake/ss"
rm -rf "$CPA_KR01_CANARY_DIR"
mkdir -p "$CPA_KR01_CANARY_DIR"
if preflight_out="$(PATH="$fake:$PATH" cpa_kr01_canary_preflight 2>"$TMP/preflight-free.err")"; then
  if [[ "$preflight_out" == *"port-free"* ]]; then
    pass "preflight 83180 is not 8318"
  else
    fail "preflight 83180 is not 8318 [output=$preflight_out]"
  fi
else
  fail "preflight 83180 is not 8318 [$(cat "$TMP/preflight-free.err")]"
fi

# Conditional callers must not mask safety-check failures.
rm -rf "$CPA_KR01_CANARY_DIR"
ln -s "$TMP/not-a-canary" "$CPA_KR01_CANARY_DIR"
if ( if PATH="$fake:$PATH" cpa_kr01_canary_preflight >/dev/null 2>"$TMP/preflight-symlink.err"; then exit 0; else exit 1; fi ); then
  fail "preflight propagates canary dir symlink failure in conditional context"
else
  if grep -q 'canary dir symlink check failed' "$TMP/preflight-symlink.err"; then
    pass "preflight propagates canary dir symlink failure in conditional context"
  else
    fail "preflight propagates canary dir symlink failure in conditional context [wrong reason]"
  fi
fi
rm -f "$CPA_KR01_CANARY_DIR"
mkdir -p "$CPA_KR01_CANARY_DIR"
printf 'leftover\n' >"$CPA_KR01_CANARY_DIR/leftover"
if ( if PATH="$fake:$PATH" cpa_kr01_canary_preflight >/dev/null 2>"$TMP/preflight-unowned.err"; then exit 0; else exit 1; fi ); then
  fail "preflight propagates unowned canary dir failure in conditional context"
else
  if grep -q 'canary dir exists without ownership marker' "$TMP/preflight-unowned.err"; then
    pass "preflight propagates unowned canary dir failure in conditional context"
  else
    fail "preflight propagates unowned canary dir failure in conditional context [wrong reason]"
  fi
fi
rm -rf "$CPA_KR01_CANARY_DIR"
mkdir -p "$CPA_KR01_CANARY_DIR"
mkdir -p "$(dirname "$CPA_KR01_CANARY_UNIT_PATH")"
printf '[Service]\nExecStart=/bin/true\n' >"$CPA_KR01_CANARY_UNIT_PATH"
if ( if PATH="$fake:$PATH" cpa_kr01_canary_preflight >/dev/null 2>"$TMP/preflight-unit.err"; then exit 0; else exit 1; fi ); then
  fail "preflight propagates unknown unit failure in conditional context"
else
  if grep -q 'existing canary unit ExecStart is not this tooling' "$TMP/preflight-unit.err"; then
    pass "preflight propagates unknown unit failure in conditional context"
  else
    fail "preflight propagates unknown unit failure in conditional context [wrong reason]"
  fi
fi
rm -f "$CPA_KR01_CANARY_UNIT_PATH"

cat >"$fake/ss" <<'EOF'
#!/bin/sh
exit 1
EOF
chmod 0755 "$fake/ss"
rm -rf "$CPA_KR01_CANARY_DIR"
mkdir -p "$CPA_KR01_CANARY_DIR"
if ( if PATH="$fake:$PATH" cpa_kr01_canary_preflight >/dev/null 2>"$TMP/preflight-ss.err"; then exit 0; else exit 1; fi ); then
  fail "preflight propagates ss failure in conditional context"
else
  if grep -q 'ss -lptn failed during canary preflight' "$TMP/preflight-ss.err"; then
    pass "preflight propagates ss failure in conditional context"
  else
    fail "preflight propagates ss failure in conditional context [wrong reason]"
  fi
fi
cat >"$fake/ss" <<'EOF'
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:83180 0.0.0.0:* users:(("other",pid=9,fd=1))
SS
EOF
chmod 0755 "$fake/ss"

cat >"$fake/systemctl" <<'EOF'
#!/bin/sh
for a in "$@"; do
  case "$a" in
    start)
      if [ -n "${CPA_KR01_TEST_START_FAIL:-}" ] && [ -f "${CPA_KR01_TEST_START_FAIL}" ]; then
        exit 1
      fi
      exit 0
      ;;
    stop)
      if [ -n "${CPA_KR01_TEST_STOP_FAIL:-}" ] && [ -f "${CPA_KR01_TEST_STOP_FAIL}" ]; then
        printf 'stop\n' >> "${CPA_KR01_TEST_STOP_FAIL}.invoked"
        exit 1
      fi
      exit 0
      ;;
    show)
      if [ -n "${CPA_KR01_TEST_MAINPID:-}" ]; then
        echo "$CPA_KR01_TEST_MAINPID"
      else
        echo 0
      fi
      exit 0
      ;;
    is-active)
      echo "${CPA_KR01_TEST_ACTIVE:-inactive}"
      case "${CPA_KR01_TEST_ACTIVE:-inactive}" in
        active|reloading) exit 0 ;;
        *) exit 3 ;;
      esac
      ;;
    is-enabled)
      echo "${CPA_KR01_TEST_ENABLED:-disabled}"
      case "${CPA_KR01_TEST_ENABLED:-disabled}" in
        enabled|enabled-runtime|static|alias|generated|transient|indirect) exit 0 ;;
        disabled|disabled-runtime) exit 1 ;;
        *) exit 4 ;;
      esac
      ;;
    disable|daemon-reload) exit 0 ;;
  esac
done
exit 0
EOF
chmod 0755 "$fake/systemctl"
cpa_kr01_paths_init
mkdir -p "$CPA_KR01_CANARY_DIR" "$CPA_KR01_LIVE_DIR" "$CPA_KR01_STATE_DIR"
write_elf "$CPA_KR01_CANARY_BIN" 183
write_elf "$CPA_KR01_LIVE_BIN" 183
printf '8.1.12-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"
printf 'default\n' >"$CPA_KR01_LIVE_DIR/asset-variant.txt"
touch "$TMP/start-fail"
if ( PATH="$fake:$PATH" CPA_KR01_TEST_START_FAIL="$TMP/start-fail" cpa_kr01_promote_apply ) >/dev/null 2>&1; then
  fail "CLI-path start fail via mocked systemctl"
else
  pass "CLI-path start fail via mocked systemctl"
fi
rm -f "$TMP/start-fail"

# Positive readiness: real HTTP server, real PID, fake ss/systemctl wiring.
ready_state="$TMP/ready.state"
python3 - "$ready_state" <<'PY' &
import os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b'{"status":"ok"}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass

server = HTTPServer(("127.0.0.1", 0), Handler)
with open(sys.argv[1], "w") as f:
    f.write(str(server.server_port) + "\n" + str(os.getpid()) + "\n")
server.serve_forever()
PY
READY_SERVER_JOB=$!
ready_port=""
ready_pid=""
for _ in {1..100}; do
  if [[ -s "$ready_state" ]]; then
    ready_port="$(sed -n '1p' "$ready_state")"
    ready_pid="$(sed -n '2p' "$ready_state")"
    [[ -n "$ready_port" && -n "$ready_pid" ]] && break
  fi
  sleep 0.05
done
if [[ -z "$ready_port" || -z "$ready_pid" ]]; then
  fail "readiness mock HTTP server start"
else
  ready_exe="$(python3 -c 'import os; print(os.path.realpath("/proc/self/exe"))')"
  cat >"$fake/ss" <<EOF
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:${ready_port} 0.0.0.0:* users:(("python3",pid=${ready_pid},fd=3))
SS
EOF
  chmod 0755 "$fake/ss"
  if ready_out="$(PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID="$ready_pid" CPA_KR01_READY_TRIES=3 CPA_KR01_READY_DELAY_MS=1 cpa_kr01_wait_ready "127.0.0.1" "$ready_port" "$CPA_KR01_LIVE_UNIT" "$ready_exe")"; then
    if [[ "$ready_out" == *"pid=${ready_pid}"* ]]; then
      pass "wait_ready positive with exact listener pid"
    else
      fail "wait_ready positive output [$ready_out]"
    fi
  else
    fail "wait_ready positive with exact listener pid"
  fi

  cat >"$fake/ss" <<EOF
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:${ready_port} 0.0.0.0:* users:(("python3",pid=${ready_pid}0,fd=3))
SS
EOF
  chmod 0755 "$fake/ss"
  if ( PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID="$ready_pid" CPA_KR01_READY_TRIES=1 CPA_KR01_READY_DELAY_MS=1 cpa_kr01_wait_ready "127.0.0.1" "$ready_port" "$CPA_KR01_LIVE_UNIT" "$ready_exe" ) >/dev/null 2>&1; then
    fail "wait_ready rejects pid prefix with present MainPID"
  else
    pass "wait_ready rejects pid prefix with present MainPID"
  fi

  cat >"$fake/ss" <<EOF
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:${ready_port} 0.0.0.0:* users:(("python3",pid=${ready_pid},fd=3),("other",pid=$((ready_pid + 1)),fd=4))
SS
EOF
  chmod 0755 "$fake/ss"
  if ( PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID="$ready_pid" CPA_KR01_READY_TRIES=1 CPA_KR01_READY_DELAY_MS=1 cpa_kr01_wait_ready "127.0.0.1" "$ready_port" "$CPA_KR01_LIVE_UNIT" "$ready_exe" ) >/dev/null 2>&1; then
    fail "wait_ready rejects a second listener pid"
  else
    pass "wait_ready rejects a second listener pid"
  fi

  kill "$READY_SERVER_JOB" 2>/dev/null || true
  wait "$READY_SERVER_JOB" 2>/dev/null || true
  READY_SERVER_JOB=""
fi

cat >"$fake/ss" <<'EOF'
#!/bin/sh
cat <<'SS'
LISTEN 0 4096 127.0.0.1:83180 0.0.0.0:* users:(("other",pid=9,fd=1))
SS
EOF
chmod 0755 "$fake/ss"

write_elf_marked "$CPA_KR01_LIVE_BIN" 183 "live-before-rollback"
pre_sha="$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")"
printf '8.1.12-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"
printf 'default\n' >"$CPA_KR01_LIVE_DIR/asset-variant.txt"

stop_snap="$TMP/rollback-stop-fail"
mkdir -p "$stop_snap"
write_elf_marked "$stop_snap/cli-proxy-api" 183 "stop-fail-snapshot"
stop_sha="$(cpa_kr01_sha256 "$stop_snap/cli-proxy-api")"
if [[ "$stop_sha" == "$pre_sha" ]]; then
  fail "stop-fail snapshot bytes distinguishable from live bytes"
else
  pass "stop-fail snapshot bytes distinguishable from live bytes"
fi
printf '%s\n' "{\"binary_sha256\":\"${stop_sha}\",\"version_present\":false,\"variant_present\":false,\"version\":\"\"}" >"$stop_snap/metadata.json"
printf '%s\n' "$stop_snap" >"$CPA_KR01_STATE_DIR/latest-rollback"
touch "$TMP/stop-fail"
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STOP_FAIL="$TMP/stop-fail" CPA_KR01_READY_TRIES=1 CPA_KR01_READY_DELAY_MS=1 cpa_kr01_rollback_inner ) >"$TMP/rb-stop.out" 2>"$TMP/rb-stop.err"; then
  fail "rollback refuses replace after stop failure"
else
  rb_status=$?
  if [[ "$rb_status" -eq 1 && "$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")" == "$pre_sha" ]] && grep -q 'could not stop live unit cleanly' "$TMP/rb-stop.err"; then
    pass "rollback refuses replace after stop failure"
  else
    fail "rollback refuses replace after stop failure [status=$rb_status]"
  fi
fi
rm -f "$TMP/stop-fail"
unset CPA_KR01_TEST_STOP_FAIL

if ( PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID="$$" CPA_KR01_READY_TRIES=1 CPA_KR01_READY_DELAY_MS=1 cpa_kr01_rollback_inner ) >"$TMP/rb-partial.out" 2>"$TMP/rb-partial.err"; then
  fail "rollback refuses replace when MainPID survives stop"
else
  rb_status=$?
  if [[ "$rb_status" -eq 1 && "$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")" == "$pre_sha" ]] && grep -q 'live still running after stop' "$TMP/rb-partial.err"; then
    pass "rollback refuses replace when MainPID survives stop"
  else
    fail "rollback refuses replace when MainPID survives stop [status=$rb_status]"
  fi
fi
unset CPA_KR01_TEST_MAINPID

snapdir2="$TMP/rollback-ok"
mkdir -p "$snapdir2"
write_elf_marked "$snapdir2/cli-proxy-api" 183 "rollback-ok-snapshot"
oksha="$(cpa_kr01_sha256 "$snapdir2/cli-proxy-api")"
if [[ "$oksha" == "$pre_sha" ]]; then
  fail "rollback snapshot bytes distinguishable from live bytes"
else
  pass "rollback snapshot bytes distinguishable from live bytes"
fi
printf '%s\n' "{\"binary_sha256\":\"${oksha}\",\"version_present\":false,\"variant_present\":false,\"version\":\"\"}" >"$snapdir2/metadata.json"
printf '%s\n' "$snapdir2" >"$CPA_KR01_STATE_DIR/latest-rollback"
if ( PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID=0 CPA_KR01_READY_TRIES=1 CPA_KR01_READY_DELAY_MS=1 cpa_kr01_rollback_inner ) >"$TMP/rb-ok.out" 2>"$TMP/rb-ok.err"; then
  fail "rollback mock does not claim success without PID/health proof"
else
  rb_status=$?
  if [[ "$rb_status" -eq 1 && "$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")" == "$oksha" ]] && grep -q 'readiness failed' "$TMP/rb-ok.err"; then
    pass "rollback restores distinguishable snapshot bytes and reports unverified readiness"
  else
    fail "rollback restores distinguishable snapshot bytes and reports unverified readiness [status=$rb_status]"
  fi
fi

CPA_KR01_READY_TRIES=1
CPA_KR01_READY_DELAY_MS=1
if ( PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID=0 cpa_kr01_wait_ready "127.0.0.1" "8317" "$CPA_KR01_LIVE_UNIT" "$CPA_KR01_LIVE_BIN" ) >/dev/null 2>&1; then
  fail "wait_ready rejects zero MainPID"
else
  pass "wait_ready rejects zero MainPID"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_MAINPID=not-a-pid cpa_kr01_wait_ready "127.0.0.1" "8317" "$CPA_KR01_LIVE_UNIT" "$CPA_KR01_LIVE_BIN" ) >/dev/null 2>&1; then
  fail "wait_ready rejects nonnumeric MainPID"
else
  pass "wait_ready rejects nonnumeric MainPID"
fi

unit_test_path="$TMP/generated-canary.service"
cpa_kr01_write_canary_unit "$unit_test_path"
for name in HOME_JWT home_jwt PGSTORE_DSN pgstore_dsn GITSTORE_GIT_URL gitstore_git_url OBJECTSTORE_ENDPOINT objectstore_endpoint; do
  if grep '^UnsetEnvironment=' "$unit_test_path" | tr '= ' '\n' | grep -Fxq "$name"; then
    pass "canary clears inherited $name"
  else
    fail "canary clears inherited $name"
  fi
done

# Real CLI entrypoint transaction/cleanup (tempdir, no GitHub download).
cli_root="$TMP/cli-root"
cli_home="$TMP/cli-home"
fixture="$TMP/cpa-fixture"
mkdir -p "$cli_root" "$cli_home" "$fake" "$fixture"
printf 'test-machine\n' >"$fixture/machine-id"
printf 'ID=debian\n' >"$fixture/os-release"
touch "$fixture/.cpa-kr01-test-fixture"
cat >"$fake/uname" <<'EOF'
#!/bin/sh
if [ "$1" = "-m" ]; then
  echo aarch64
  exit 0
fi
exec /usr/bin/uname "$@"
EOF
chmod 0755 "$fake/uname"

cpa_kr01_test_clear_derived_paths() {
  unset CPA_KR01_LIVE_DIR CPA_KR01_CANARY_DIR CPA_KR01_OPS_DIR \
    CPA_KR01_LOCK_PATH CPA_KR01_CACHE_DIR CPA_KR01_ROLLBACK_DIR \
    CPA_KR01_STATE_DIR CPA_KR01_RUNBOOK_ARCHIVE_DIR CPA_KR01_LIVE_BIN \
    CPA_KR01_CANARY_BIN CPA_KR01_USER_UNIT_DIR CPA_KR01_INSTALLER_PATH \
    CPA_KR01_CANARY_OWNED_MARKER CPA_KR01_LIVE_UNIT_PATH \
    CPA_KR01_LIVE_DROPIN_PATH CPA_KR01_CANARY_UNIT_PATH \
    CPA_KR01_RECORDED_BIN_SHA CPA_KR01_EXAMPLE_CACHE
}

cpa_kr01_test_bind_cli_paths() {
  export CPA_KR01_ROOT="$cli_root" HOME="$cli_home"
  cpa_kr01_test_clear_derived_paths
  cpa_kr01_paths_init
  export CPA_KR01_ROOT HOME \
    CPA_KR01_LIVE_DIR CPA_KR01_CANARY_DIR CPA_KR01_OPS_DIR \
    CPA_KR01_LOCK_PATH CPA_KR01_CACHE_DIR CPA_KR01_ROLLBACK_DIR \
    CPA_KR01_STATE_DIR CPA_KR01_RUNBOOK_ARCHIVE_DIR CPA_KR01_LIVE_BIN \
    CPA_KR01_CANARY_BIN CPA_KR01_CANARY_BIN_NAME \
    CPA_KR01_USER_UNIT_DIR CPA_KR01_INSTALLER_PATH \
    CPA_KR01_CANARY_OWNED_MARKER CPA_KR01_LIVE_UNIT_PATH \
    CPA_KR01_LIVE_DROPIN_PATH CPA_KR01_CANARY_UNIT_PATH \
    CPA_KR01_RECORDED_BIN_SHA CPA_KR01_EXAMPLE_CACHE
}

cli_env() {
  env \
    PATH="$fake:$PATH" \
    HOME="$cli_home" \
    CPA_KR01_ROOT="$cli_root" \
    CPA_KR01_EXECUTE=I_REVIEWED_AND_RELEASE_THIS_STEP \
    CPA_KR01_PIN_MACHINE_ID=test-machine \
    CPA_KR01_TEST_FIXTURE_ROOT="$fixture" \
    CPA_KR01_READY_TRIES="${CPA_KR01_READY_TRIES:-1}" \
    CPA_KR01_READY_DELAY_MS="${CPA_KR01_READY_DELAY_MS:-1}" \
    CPA_KR01_TEST_MAINPID="${CPA_KR01_TEST_MAINPID:-0}" \
    CPA_KR01_TEST_ACTIVE="${CPA_KR01_TEST_ACTIVE:-inactive}" \
    CPA_KR01_TEST_STOP_FAIL="${CPA_KR01_TEST_STOP_FAIL:-}" \
    "$@"
}

cpa_kr01_test_bind_cli_paths
expected_state="$cli_root/cliproxyapi-ops/state"
if [[ "$CPA_KR01_STATE_DIR" == "$expected_state" ]]; then
  pass "library state dir is cli-root derived"
else
  fail "library state dir is cli-root derived [$CPA_KR01_STATE_DIR]"
fi
mkdir -p "$CPA_KR01_LIVE_DIR" "$CPA_KR01_CANARY_DIR" "$CPA_KR01_STATE_DIR" \
  "$(dirname "$CPA_KR01_LIVE_UNIT_PATH")" "$(dirname "$CPA_KR01_LIVE_DROPIN_PATH")"
write_elf "$CPA_KR01_LIVE_BIN" 183
write_elf "$CPA_KR01_CANARY_BIN" 183
chmod 0755 "$CPA_KR01_LIVE_BIN" "$CPA_KR01_CANARY_BIN"
printf '8.1.12-0\n' >"$CPA_KR01_LIVE_DIR/version.txt"
printf 'default\n' >"$CPA_KR01_LIVE_DIR/asset-variant.txt"
printf 'config: 1\n' >"$CPA_KR01_LIVE_DIR/config.yaml"
printf '[Service]\nExecStart=/root/cliproxyapi/cli-proxy-api\n' >"$CPA_KR01_LIVE_UNIT_PATH"
printf 'plugin=1\n' >"$CPA_KR01_LIVE_DROPIN_PATH"
live_sha_before="$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")"

if cli_env CPA_KR01_READY_TRIES=1 bash "${ROOT}/cpa-kr01-release.sh" canary >"$TMP/cli-canary.out" 2>"$TMP/cli-canary.err"; then
  fail "CLI canary refuses when live is not ready"
else
  if grep -qi 'permission denied' "$TMP/cli-canary.err"; then
    fail "CLI canary permission denied"
  elif [[ ! -f "${CPA_KR01_STATE_DIR}/canary-ok" ]] && [[ ! -f "$CPA_KR01_CANARY_OWNED_MARKER" ]] && grep -q 'readiness failed' "$TMP/cli-canary.err"; then
    pass "CLI canary refuses when live is not ready without writing canary tree"
  else
    fail "CLI canary refuses when live is not ready without writing canary tree"
  fi
fi

cpa_kr01_sha256 "$CPA_KR01_CANARY_BIN" >"$CPA_KR01_RECORDED_BIN_SHA"
if ! pid0="$(PATH="$fake:$PATH" cpa_kr01_unit_mainpid "$CPA_KR01_LIVE_UNIT")"; then
  fail "unit_mainpid reads fake show"
else
  pass "unit_mainpid reads fake show"
fi
PATH="$fake:$PATH" cpa_kr01_snapshot_live_metadata "${CPA_KR01_STATE_DIR}/live-at-canary.json" >/dev/null
cpa_kr01_write_canary_ok "${CPA_KR01_STATE_DIR}/canary-ok" "$(cpa_kr01_sha256 "$CPA_KR01_CANARY_BIN")"
if [[ -f "${expected_state}/live-at-canary.json" ]]; then
  pass "promote snapshot exists at child state path"
else
  fail "promote snapshot exists at child state path"
fi
if ( PATH="$fake:$PATH" cpa_kr01_require_canary_ok ) >/dev/null 2>&1; then
  pass "canary-ok valid before promote"
else
  fail "canary-ok valid before promote"
fi
eval "$(sed -n '/^save_rollback_snapshot() {/,/^}$/p' "${ROOT}/cpa-kr01-release.sh")"
mkdir -p "$CPA_KR01_ROLLBACK_DIR" "$CPA_KR01_STATE_DIR"
snap_out="$(PATH="$fake:$PATH" save_rollback_snapshot)"
snap_lines="$(printf '%s\n' "$snap_out" | sed '/^$/d' | wc -l | tr -d ' ')"
if [[ "$snap_lines" == "1" && -d "$snap_out" && -f "$snap_out/metadata.json" && -f "$snap_out/cli-proxy-api" ]]; then
  snap_meta_sha="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("binary_sha256") or "")' "$snap_out/metadata.json")"
  snap_bin_sha="$(cpa_kr01_sha256 "$snap_out/cli-proxy-api")"
  if [[ "$snap_meta_sha" == "$snap_bin_sha" && -n "$snap_meta_sha" ]]; then
    pass "save_rollback_snapshot stdout is one dest with matching metadata and binary"
  else
    fail "save_rollback_snapshot stdout is one dest with matching metadata and binary"
  fi
else
  fail "save_rollback_snapshot stdout is one dest with matching metadata and binary [out=$(printf '%s' "$snap_out" | tr '\n' '|')]"
fi
touch "$TMP/cli-stop-fail"
rm -f "$TMP/cli-stop-fail.invoked"
if cli_env CPA_KR01_TEST_STOP_FAIL="$TMP/cli-stop-fail" bash "${ROOT}/cpa-kr01-release.sh" promote >"$TMP/cli-promote.out" 2>"$TMP/cli-promote.err"; then
  fail "CLI promote stop failure does not replace live binary"
else
  live_sha_after="$(cpa_kr01_sha256 "$CPA_KR01_LIVE_BIN")"
  if grep -qi 'permission denied' "$TMP/cli-promote.err"; then
    fail "CLI promote permission denied"
  elif [[ ! -f "$TMP/cli-stop-fail.invoked" ]]; then
    fail "CLI promote stop mock was invoked [err=$(tr '\n' ' ' <"$TMP/cli-promote.err")]"
  elif [[ "$live_sha_after" == "$live_sha_before" && "$live_sha_before" =~ ^[0-9a-f]{64}$ ]] && grep -q 'live stop failed' "$TMP/cli-promote.err"; then
    pass "CLI promote stop failure does not replace live binary"
  else
    fail "CLI promote stop failure does not replace live binary [err=$(tr '\n' ' ' <"$TMP/cli-promote.err")]"
  fi
fi
rm -f "$TMP/cli-stop-fail" "$TMP/cli-stop-fail.invoked"

# Isolated INT fixture: production does not delete a proven canary-ok before live wait_ready.
rm -f "${CPA_KR01_STATE_DIR}/canary-ok" "$CPA_KR01_CANARY_OWNED_MARKER"
if [[ ! -f "${CPA_KR01_STATE_DIR}/canary-ok" ]]; then
  pass "INT baseline has no canary-ok"
else
  fail "INT baseline has no canary-ok"
fi
PATH="$fake:$PATH" HOME="$cli_home" CPA_KR01_ROOT="$cli_root" \
  CPA_KR01_TEST_FIXTURE_ROOT="$fixture" \
  python3 - "$ROOT" "$TMP/cli-int.out" "$TMP/cli-int.err" "$TMP/cli-int.rc" <<'PY'
import os, signal, subprocess, sys, time
script_root, out_path, err_path, rc_path = sys.argv[1:5]
env = os.environ.copy()
env["CPA_KR01_EXECUTE"] = "I_REVIEWED_AND_RELEASE_THIS_STEP"
env["CPA_KR01_PIN_MACHINE_ID"] = "test-machine"
env["CPA_KR01_READY_TRIES"] = "40"
env["CPA_KR01_READY_DELAY_MS"] = "200"
env["CPA_KR01_TEST_MAINPID"] = "0"
proc = None
rc = 124
try:
    with open(out_path, "w") as out, open(err_path, "w") as err:
        proc = subprocess.Popen(
            ["bash", os.path.join(script_root, "cpa-kr01-release.sh"), "canary"],
            stdout=out,
            stderr=err,
            env=env,
            start_new_session=True,
        )
        time.sleep(0.3)
        os.killpg(proc.pid, signal.SIGINT)
        try:
            rc = proc.wait(timeout=8)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            try:
                proc.wait(timeout=2)
            except subprocess.TimeoutExpired:
                pass
            rc = 124
finally:
    if proc is not None and proc.poll() is None:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        try:
            proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            pass
open(rc_path, "w").write(str(rc))
PY
cli_code="$(cat "$TMP/cli-int.rc")"
if [[ "$cli_code" -eq 130 ]]; then
  pass "CLI INT during live wait_ready exits 130"
else
  fail "CLI INT during live wait_ready exits 130 [code=$cli_code err=$(tr '\n' ' ' <"$TMP/cli-int.err")]"
fi
if [[ ! -f "${CPA_KR01_STATE_DIR}/canary-ok" ]]; then
  pass "CLI INT run created no canary-ok"
else
  fail "CLI INT run created no canary-ok"
fi

# Fail-closed unit state / timeout regressions.
if ! cpa_kr01_unit_stopped_state activating && ! cpa_kr01_unit_stopped_state deactivating && ! cpa_kr01_unit_stopped_state unknown; then
  pass "transitioning/unknown states are not stopped"
else
  fail "transitioning/unknown states are not stopped"
fi
if cpa_kr01_unit_stopped_state inactive && cpa_kr01_unit_stopped_state failed && ! cpa_kr01_unit_stopped_state dead; then
  pass "inactive and failed are stopped ActiveStates; dead is SubState"
else
  fail "inactive and failed are stopped ActiveStates; dead is SubState"
fi

cat >"$fake/systemctl" <<'EOF'
#!/bin/sh
for a in "$@"; do
  case "$a" in
    is-active)
      if [ -n "${CPA_KR01_TEST_ACTIVE:-}" ]; then
        echo "$CPA_KR01_TEST_ACTIVE"
        exit 3
      fi
      echo inactive
      exit 3
      ;;
    show)
      if [ -n "${CPA_KR01_TEST_SHOW_HANG:-}" ] && [ -f "${CPA_KR01_TEST_SHOW_HANG}" ]; then
        sleep 30
      fi
      if [ -n "${CPA_KR01_TEST_MAINPID:-}" ]; then
        echo "$CPA_KR01_TEST_MAINPID"
        exit 0
      fi
      echo garbage-pid
      exit 0
      ;;
  esac
done
exit 0
EOF
chmod 0755 "$fake/systemctl"
if ( PATH="$fake:$PATH" CPA_KR01_TEST_ACTIVE=activating cpa_kr01_refuse_active_system_unit ) >/dev/null 2>"$TMP/active-activating.err"; then
  fail "refuse activating system unit"
else
  pass "refuse activating system unit"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_ACTIVE=unknown cpa_kr01_refuse_active_system_unit ) >/dev/null 2>"$TMP/active-unknown.err"; then
  fail "refuse unknown system unit state"
else
  pass "refuse unknown system unit state"
fi
if ( PATH="$fake:$PATH" cpa_kr01_unit_mainpid cliproxyapi.service ) >/dev/null 2>"$TMP/pid-garbage.err"; then
  fail "MainPID rejects garbage stdout"
else
  pass "MainPID rejects garbage stdout"
fi
touch "$TMP/show-hang"
if ( PATH="$fake:$PATH" CPA_KR01_TEST_SHOW_HANG="$TMP/show-hang" CPA_KR01_SYSTEMCTL_CAPTURE_TIMEOUT=1 cpa_kr01_unit_mainpid cliproxyapi.service ) >/dev/null 2>"$TMP/pid-timeout.err"; then
  fail "MainPID timeout fails closed"
else
  if grep -q 'timed out' "$TMP/pid-timeout.err"; then
    pass "MainPID timeout fails closed"
  else
    fail "MainPID timeout fails closed [$(tr '\n' ' ' <"$TMP/pid-timeout.err")]"
  fi
fi
rm -f "$TMP/show-hang"
cat >"$fake/ss" <<'EOF'
#!/bin/sh
sleep 30
EOF
chmod 0755 "$fake/ss"
if ( PATH="$fake:$PATH" CPA_KR01_SS_TIMEOUT=1 cpa_kr01_ss_lptn ) >/dev/null 2>"$TMP/ss-timeout.err"; then
  fail "ss timeout fails closed"
else
  if grep -q 'timed out' "$TMP/ss-timeout.err"; then
    pass "ss timeout fails closed"
  else
    fail "ss timeout fails closed [$(tr '\n' ' ' <"$TMP/ss-timeout.err")]"
  fi
fi
if ( CPA_KR01_TEST_FIXTURE_ROOT=/etc cpa_kr01_on_allowlisted_host ); then
  fail "fixture root outside temp is ignored"
else
  pass "fixture root outside temp is ignored"
fi

cat >"$fake/systemctl" <<'EOF'
#!/bin/sh
printf '%s' "${CPA_KR01_TEST_STDOUT-}"
exit "${CPA_KR01_TEST_RC:-0}"
EOF
chmod 0755 "$fake/systemctl"
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='inactive' CPA_KR01_TEST_RC=1 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects rc1 stdout inactive"
else
  pass "is-active rejects rc1 stdout inactive"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='inactive' CPA_KR01_TEST_RC=4 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects rc4 stdout inactive"
else
  pass "is-active rejects rc4 stdout inactive"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='inactive
garbage' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects multiline inactive"
else
  pass "is-active rejects multiline inactive"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='inactive extra' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects trailing garbage"
else
  pass "is-active rejects trailing garbage"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='' CPA_KR01_TEST_RC=0 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects empty success"
else
  pass "is-active rejects empty success"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='activating' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects transitioning activating"
else
  pass "is-active rejects transitioning activating"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='deactivating' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects transitioning deactivating"
else
  pass "is-active rejects transitioning deactivating"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='dead' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u ) >/dev/null 2>&1; then
  fail "is-active rejects SubState dead"
else
  pass "is-active rejects SubState dead"
fi
if token="$(PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='failed' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u)"; then
  if [[ "$token" == "failed" ]]; then
    pass "is-active accepts rc3 failed"
  else
    fail "is-active accepts rc3 failed [token=$token]"
  fi
else
  fail "is-active accepts rc3 failed"
fi
if token="$(PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='inactive' CPA_KR01_TEST_RC=3 cpa_kr01_read_is_active is-active u)"; then
  if [[ "$token" == "inactive" ]]; then
    pass "is-active accepts rc3 inactive"
  else
    fail "is-active accepts rc3 inactive [token=$token]"
  fi
else
  fail "is-active accepts rc3 inactive"
fi
if token="$(PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='active' CPA_KR01_TEST_RC=0 cpa_kr01_read_is_active is-active u)"; then
  if [[ "$token" == "active" ]]; then
    pass "is-active accepts rc0 active"
  else
    fail "is-active accepts rc0 active [token=$token]"
  fi
else
  fail "is-active accepts rc0 active"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='masked' CPA_KR01_TEST_RC=1 cpa_kr01_read_is_enabled is-enabled u ) >/dev/null 2>&1; then
  fail "is-enabled rejects masked"
else
  pass "is-enabled rejects masked"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='not-found' CPA_KR01_TEST_RC=4 cpa_kr01_read_is_enabled is-enabled u ) >/dev/null 2>&1; then
  fail "is-enabled rejects not-found rc4"
else
  pass "is-enabled rejects not-found rc4"
fi
if ( PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='garbage' CPA_KR01_TEST_RC=0 cpa_kr01_read_is_enabled is-enabled u ) >/dev/null 2>&1; then
  fail "is-enabled rejects unsupported enablement state"
else
  pass "is-enabled rejects unsupported enablement state"
fi
if token="$(PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='disabled' CPA_KR01_TEST_RC=1 cpa_kr01_read_is_enabled is-enabled u)"; then
  if [[ "$token" == "disabled" ]]; then
    pass "is-enabled accepts rc1 disabled"
  else
    fail "is-enabled accepts rc1 disabled [token=$token]"
  fi
else
  fail "is-enabled accepts rc1 disabled"
fi
if token="$(PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='enabled' CPA_KR01_TEST_RC=0 cpa_kr01_read_is_enabled is-enabled u)"; then
  if [[ "$token" == "enabled" ]]; then
    pass "is-enabled accepts rc0 enabled"
  else
    fail "is-enabled accepts rc0 enabled [token=$token]"
  fi
else
  fail "is-enabled accepts rc0 enabled"
fi
if token="$(PATH="$fake:$PATH" CPA_KR01_TEST_STDOUT='static' CPA_KR01_TEST_RC=0 cpa_kr01_read_is_enabled is-enabled u)"; then
  if [[ "$token" == "static" ]]; then
    pass "is-enabled accepts rc0 static"
  else
    fail "is-enabled accepts rc0 static [token=$token]"
  fi
else
  fail "is-enabled accepts rc0 static"
fi

if [[ "$FAILS" -ne 0 ]]; then
  echo "FAILED $FAILS" >&2
  exit 1
fi
echo "ALL_PASS"
