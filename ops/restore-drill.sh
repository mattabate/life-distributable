#!/usr/bin/env bash
# Restore drill (life-distributable #312): proves the newest nightly snapshot
# brings life.db back usable. backup.sh's `restic check` proves the
# repository is consistent, not that the database restores and opens; over
# months a key, a path or the schema can drift. This restores the snapshot's
# data/snapshots/life.db into a fresh private temporary folder, runs
# integrity_check on it and stamps ops/logs/restore.ok on a pass. The folder
# goes on every exit path. The decrypted copy lives only there, readable by
# the owner alone, for the seconds the check takes; the live database next to
# it is the same data, unencrypted, all the time.
# backup.sh runs it after a clean night once restore.ok is 5.5 days old, so
# weekly; once one has passed, the hub asks when restore.ok is over 8 days old
# (hub/cmd/hub/backupage.go). By hand: bash ops/restore-drill.sh
# Self-test: bash ops/restore-drill.sh --test (make check runs it; a stub
# restic, no repository needed).
set -euo pipefail
# Appended, not prepended: launchd's PATH lacks Homebrew, and the self-test's
# stub restic must come first.
export PATH="$PATH:/opt/homebrew/bin:/usr/local/bin"
OPS=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$OPS/.." && pwd)

if [[ "${1:-}" == "--test" ]]; then
  t=$(mktemp -d); trap 'rm -rf "$t"' EXIT
  mkdir -p "$t/root/ops/secrets" "$t/bin" "$t/tmp"
  cp "$0" "$t/root/ops/restore-drill.sh"
  : > "$t/root/ops/secrets/restic.env"
  sqlite3 "$t/good.db" "CREATE TABLE x (a); INSERT INTO x VALUES (1);"
  printf 'not a database' > "$t/bad.db"
  # The stub restores $SRC at the path the snapshot holds it under.
  cat > "$t/bin/restic" <<'EOF'
#!/usr/bin/env bash
[[ $1 == restore ]] || exit 0
while [[ $# -gt 0 ]]; do case $1 in --include) inc=$2; shift ;; --target) tgt=$2; shift ;; esac; shift; done
[[ -n ${SRC:-} ]] || exit 0
mkdir -p "$tgt$(dirname "$inc")"; cp "$SRC" "$tgt$inc"
EOF
  chmod +x "$t/bin/restic"
  run() { SRC=$1 TMPDIR="$t/tmp" PATH="$t/bin:$PATH" bash "$t/root/ops/restore-drill.sh" >/dev/null 2>&1; }
  ok="$t/root/ops/logs/restore.ok"
  run "$t/good.db" || { echo "FAIL: a good snapshot did not pass"; exit 1; }
  [[ "$(cat "$ok")" =~ ^[0-9]+$ ]] || { echo "FAIL: a pass wrote no stamp"; exit 1; }
  rm -f "$ok"
  if run "$t/bad.db"; then echo "FAIL: a corrupt restore passed"; exit 1; fi
  [[ ! -e "$ok" ]] || { echo "FAIL: a corrupt restore stamped"; exit 1; }
  if run ""; then echo "FAIL: a snapshot with no life.db passed"; exit 1; fi
  [[ ! -e "$ok" ]] || { echo "FAIL: a missing life.db stamped"; exit 1; }
  [[ -z "$(ls -A "$t/tmp")" ]] || { echo "FAIL: a restored copy was left behind"; exit 1; }
  echo "restore-drill: OK"
  exit 0
fi

cd "$OPS"
mkdir -p logs
source secrets/restic.env
COPY="$ROOT/data/snapshots/life.db" # where backup.sh's VACUUM INTO puts it
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
# --host: this computer's newest, not another's sharing the repository.
restic restore latest --tag nightly --host "$(hostname)" --include "$COPY" --target "$T" >/dev/null
R="$T$COPY"
[[ -f "$R" ]] || { echo "restore drill: no life.db in the newest nightly snapshot" >&2; exit 1; }
# immutable: the copy has no -shm beside it, and nothing may write to it.
ic=$(sqlite3 "file:$R?immutable=1" 'pragma integrity_check' 2>&1) || true
[[ "$ic" == ok ]] || { echo "restore drill: integrity_check on the restored life.db said: $ic" >&2; exit 1; }
echo "restore drill: the newest snapshot's life.db restores, integrity ok ($(du -h "$R" | cut -f1))"
date +%s > logs/restore.ok
