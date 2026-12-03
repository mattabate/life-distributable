#!/usr/bin/env bash
# The desktop app's Install button (hub: POST /api/v1/app/install lane=mac,
# from the "Install desktop build N" card on any surface). The owner's click,
# not a session's, puts the build in.
#   ops/mac-apply.sh <build>
# A staged build (ops/install-mac.sh with the app open →
# ~/Library/Application Support/life-mac/next) at or past <build> is used as
# it is; otherwise this builds one first (install-mac.sh: staged while the
# app is open, installed and opened when it is not). Then the open app is
# asked to quit — the `apply` flag, which MacUpdate.swift polls; an app that
# does not quit is told to after 15 s — and ops/mac-swap.sh (already holding
# a copy beside the old app) swaps and reopens it within seconds. `relaunch`
# is that reopen request.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd .. && pwd)
# shellcheck disable=SC1091
source ./app-identity.sh
N=${1:?build number}
UPD="$HOME/Library/Application Support/life-mac"
NEXT="$UPD/next/life.app"
staged() { defaults read "$NEXT/Contents/Info.plist" CFBundleVersion 2>/dev/null || echo 0; }
# The installed bundle (app-identity.sh: LIFE_MAC_APP, else
# /Applications/life.app); ops/mac-swap.sh is handed the same path.
MAC_APP="$LIFE_MAC_APP"
# pgrep reads a regex: escape the path so ( [ + . in it match themselves.
MAC_APP_RE=$(printf '%s' "$MAC_APP" | sed 's/[][\.*^$+?(){}|]/\\&/g')
running() { pgrep -f "^$MAC_APP_RE/Contents/MacOS/life" >/dev/null; }
swap_alive() { [ -f "$UPD/swap.pid" ] && kill -0 "$(cat "$UPD/swap.pid")" 2>/dev/null; }

if [ "$(staged)" -lt "$N" ]; then
  echo "▶ nothing staged at build $N (staged: $(staged)); building…"
  bash "$ROOT/ops/install-mac.sh"
  # Not running → install-mac.sh installed and opened it; the app reports
  # its build to the hub on launch and the card closes there.
  [ -d "$NEXT" ] || { echo "✔ installed and opened build $N"; exit 0; }
fi

if ! running; then
  # Staged but the app is closed: the swap runs now, and reopens it.
  swap_alive || { nohup bash "$ROOT/ops/mac-swap.sh" "$MAC_APP" >/dev/null 2>&1 & disown; }
  touch "$UPD/relaunch"
  echo "✔ build $(staged) staged and the app is closed; swapping and opening it"
  exit 0
fi

mkdir -p "$UPD"
swap_alive || { nohup bash "$ROOT/ops/mac-swap.sh" "$MAC_APP" >/dev/null 2>&1 & disown; }
# The OLD app, by pid: the swap reopens the new one within a second of the
# quit, so "is life.app running" read yes again before this loop looked, and
# 15 s later the fallback quit the NEW app with nothing to reopen it. Only
# that pid is ever waited on or stopped.
OLD=$(pgrep -f "^$MAC_APP_RE/Contents/MacOS/life" | head -1 || true)
gone() { ! kill -0 "$OLD" 2>/dev/null; }
touch "$UPD/relaunch" "$UPD/apply"
echo "▶ build $(staged) staged; asked the open app (pid $OLD) to quit and come back on it"
for _ in $(seq 1 15); do gone && { echo "✔ the app quit; the updater swaps and reopens it"; exit 0; }; sleep 1; done
echo "▶ the app did not quit on its own; stopping pid $OLD"
kill -TERM "$OLD" 2>/dev/null || true
for _ in $(seq 1 5); do gone && { echo "✔ the app quit; the updater swaps and reopens it"; exit 0; }; sleep 1; done
kill -KILL "$OLD" 2>/dev/null || true
echo "✔ the app was stopped; the updater swaps and reopens it"
