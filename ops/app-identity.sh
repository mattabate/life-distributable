# Sourced by ops/ota.sh, ops/install-phone.sh and ops/screens.sh (not run).
# Reads the app's identity from app/local.xcconfig (setup writes it,
# git-ignored), falling back to the defaults in app/Identity.xcconfig — the
# same two files the Xcode build reads, so scripts and build always agree.
# Sets LIFE_BUNDLE_ID, LIFE_APP_GROUP, LIFE_TEAM_ID; and sources ops/app.env
# (from ops/app.env.example: the phone's device id) when it exists.
# LIFE_MAC_APP is the installed desktop app: the environment, else app.env,
# else /Applications/life.app (a second install on one Mac, under another
# macOS user, names its own, such as ~/Applications/life.app).
_APP_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../app" && pwd)"
_xcval() { # $1 = key; local.xcconfig first, then the defaults
  local f v
  for f in "$_APP_DIR/local.xcconfig" "$_APP_DIR/Identity.xcconfig"; do
    [ -f "$f" ] || continue
    v=$(sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*//p" "$f" | tail -1 | sed 's/[[:space:]]*$//')
    if [ -n "$v" ]; then echo "$v"; return; fi
  done
}
LIFE_BUNDLE_ID=$(_xcval LIFE_BUNDLE_ID)
LIFE_APP_GROUP=$(_xcval LIFE_APP_GROUP)
LIFE_TEAM_ID=$(_xcval DEVELOPMENT_TEAM)
_APP_ENV="$(dirname "${BASH_SOURCE[0]}")/app.env"
_MAC_APP="${LIFE_MAC_APP:-}"
# shellcheck disable=SC1090
[ -f "$_APP_ENV" ] && source "$_APP_ENV"
LIFE_MAC_APP="${_MAC_APP:-${LIFE_MAC_APP:-/Applications/life.app}}"
LIFE_MAC_APP="${LIFE_MAC_APP/#\~\//$HOME/}"
# The scripts rm -rf this path before an install: only a .app bundle, by its
# absolute path, is ever taken.
case "$LIFE_MAC_APP" in
  /*.app) ;;
  *) echo "LIFE_MAC_APP must be an absolute path to a .app bundle, not: $LIFE_MAC_APP" >&2; return 1 ;;
esac
unset _APP_ENV _MAC_APP
