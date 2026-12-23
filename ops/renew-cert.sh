#!/usr/bin/env bash
# Re-mint the Tailscale HTTPS cert into ops/secrets and restart the hub.
set -euo pipefail
cd "$(dirname "$0")"
# launchd runs with a minimal PATH; the restart below builds the hub, so
# Homebrew's go must be found (life-distributable#307).
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
# A failed renewal reaches the owner as an ask on the "hub" thread, the way
# backup.sh's does: it used to leave one line in logs/renew-cert.log and
# nothing else until TLS broke (life-distributable#64). The hub's daily cert
# check (hub/cmd/hub/cert.go) also asks at 21 days left, in case this never
# runs at all. If the hub itself is down the trap only logs.
LIFECTL=./bin/lifectl
on_fail() {
  local rc=$?
  echo "renew-cert FAILED (exit $rc) $(date '+%F %T')" >&2
  "$LIFECTL" ask add "Renew the hub's TLS cert: ops/renew-cert.sh failed (exit $rc)" \
    --thread hub --kind other \
    --detail "ops/renew-cert.sh exited $rc at $(date '+%F %T'). Run it again on the Mac the hub runs on; see ops/logs/renew-cert.log for the error." \
    2>/dev/null || echo "renew-cert: could not raise the ask (hub down?)" >&2
}
trap on_fail ERR
if [[ $(uname -s) == Darwin ]]; then HOST=$(plutil -extract public_host raw -o - hub.json) # host:port — the one place it lives
else HOST=$(jq -er .public_host hub.json); fi # Linux; `tailscale cert` needs `sudo tailscale set --operator=$USER` once
HOST=${HOST%%:*} # hub.json cert_file/key_file must name secrets/<HOST>.crt|.key
TS=/Applications/Tailscale.app/Contents/MacOS/Tailscale
command -v tailscale >/dev/null && TS=tailscale
echo "$(date -Iseconds) renewing cert for $HOST"
# --min-validity: left alone, Tailscale re-mints only late in the cert's life
# and a run before that answers "unchanged", so the hub's 21-day ask could be
# up with nothing failed. Weekly at 30 days, a working run never leaves under
# 23 (hub/cmd/hub/cert_test.go holds the two together).
"$TS" cert --min-validity 720h --cert-file "secrets/$HOST.crt" --key-file "secrets/$HOST.key" "$HOST"
chmod 600 "secrets/$HOST.key"
# hub.sh restart, not a bare kickstart: it waits for approved actions still
# running (a kickstart kills them mid-run and they come back "uncertain")
# (#220). A failed restart fails the job: the ERR trap logs it and raises
# the ask, since the hub would keep serving the old cert from memory (#307).
./hub.sh restart
