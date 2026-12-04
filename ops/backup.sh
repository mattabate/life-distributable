#!/usr/bin/env bash
# Nightly encrypted backup of the repo's data/ via restic. The repository (bucket),
# its credentials and the encryption password all come from
# ops/secrets/restic.env (see ops/restic.env.example).
# First run (after filling ops/secrets/restic.env): ./backup.sh init
set -euo pipefail
# launchd runs with a minimal PATH; make sure Homebrew's restic/sqlite3 are found.
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
cd "$(dirname "$0")"
ROOT=$(cd .. && pwd)
mkdir -p logs
LIFECTL="$ROOT/ops/bin/lifectl"

# The session user's wall, nightly, before anything here can exit early (a
# missing restic.env included); its own ask on a FAIL, never this script's
# failure card (#163). A no-op with session_user off.
bash ./wall-audit.sh || true

# A failed night reaches the owner as an ask, not a line in logs/backup.log
# nobody reads. The hub raises it on its own "hub" thread; if the hub itself
# is down the trap only logs — and the next run tries again.
on_fail() {
  local rc=$?
  echo "backup FAILED (exit $rc) $(date '+%F %T')" >&2
  "$LIFECTL" ask add "Backup failed last night (exit $rc)" \
    --thread hub --kind other \
    --detail "ops/backup.sh exited $rc at $(date '+%F %T'). See ops/logs/backup.log." \
    2>/dev/null || echo "backup: could not raise the ask (hub down?)" >&2
}
trap on_fail ERR
# After the trap, so a missing or broken restic.env raises the ask too.
source secrets/restic.env

if [[ "${1:-}" == "init" ]]; then
  restic init
  exit 0
fi

# Consistent SQLite snapshot first (WAL mode: never copy the raw file).
# VACUUM INTO + integrity_check (ops/sqlite-snap.sh): a missing live DB, a
# failed or a corrupt copy stops here, before restic, and the trap raises
# the ask. A missing DB used to be skipped, so an old snapshot rode the
# night as if fresh (#127).
DB="$ROOT/data/life.db"
mkdir -p "$ROOT/data/snapshots"
source "$ROOT/ops/sqlite-snap.sh"
snap "$DB" "$ROOT/data/snapshots/life.db"

# A bundle of every ref of the repo rides the encrypted backup too, so a dead
# disk never costs local commits. Restore: git clone data/mirrors/life.bundle life
# A failed bundle renames the old one life.bundle.stale (ops/git-bundle-snap.sh)
# and raises an ask; it never blocks the data backup below.
mkdir -p "$ROOT/data/mirrors"
source "$ROOT/ops/git-bundle-snap.sh"
bundle_snap "$ROOT" "$ROOT/data/mirrors/life.bundle" || \
  "$LIFECTL" ask add "Code bundle failed last night" \
    --thread hub --kind other \
    --detail "ops/backup.sh $(date '+%F %T'): git bundle of the repo failed; the last good one is data/mirrors/life.bundle.stale. See ops/logs/backup.log." \
    2>/dev/null || echo "bundle: failed and could not raise the ask (hub down?)" >&2

# This Mac's own config, in no git repo, rides too when present: ops/secrets
# (the APNs key downloads once only), ops/hub.json, app/local.xcconfig. restic
# encrypts it client-side under the repository password; keep that password
# somewhere off this Mac (a password manager), or a dead disk takes both.
roots=("$ROOT/data")
for f in "$ROOT/ops/secrets" "$ROOT/ops/hub.json" "$ROOT/app/local.xcconfig"; do
  [[ -e "$f" ]] && roots+=("$f")
done
restic backup "${roots[@]}" --exclude "$DB" --exclude "$DB-wal" --exclude "$DB-shm" --tag nightly
restic check --read-data-subset=5%

# No prune here, deliberately: forget/prune is the only step that deletes, so
# it is the only step that needs a key with delete rights — and any key on this
# Mac is a key a rogue session can use. Prune by hand, with a separate key
# (ops/b2.sh prune). A key that could delete fails the run, so it gets an ask.
if [[ "$RESTIC_REPOSITORY" == b2:* ]]; then ./b2.sh check; fi

# A clean finish stamps the time; the hub raises an ask when this goes stale
# (hub/cmd/hub/backupage.go), so a night that never runs is seen too.
date +%s > logs/backup.ok

# About weekly, after a clean night: the restore drill (#312) restores the
# snapshot just taken and checks life.db opens. It has its own stamp
# (restore.ok) and its own age in the hub; a failure is its own ask, never
# this night's backup failure (an `if` never fires the ERR trap).
last=$(cat logs/restore.ok 2>/dev/null || echo 0)
[[ "$last" =~ ^[0-9]+$ ]] || last=0
# 5.5 days, not 6: the stamp lands after that night's backup, so a night's
# finish a minute early must not push the drill a day; drills land 6 nights
# apart, well inside the hub's 8.
if (( $(date +%s) - 10#$last >= 475200 )); then
  if ! bash ./restore-drill.sh; then
    "$LIFECTL" ask add "The weekly restore drill failed" \
      --thread hub --kind other \
      --detail "ops/restore-drill.sh $(date '+%F %T'): the newest nightly snapshot's life.db did not restore and pass integrity_check. The backup itself finished. See ops/logs/backup.log; run \`bash ops/restore-drill.sh\` in a Terminal to try again." \
      2>/dev/null || echo "restore drill: failed and could not raise the ask (hub down?)" >&2
  fi
fi
