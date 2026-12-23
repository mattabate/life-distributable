#!/usr/bin/env bash
# One-command hub lifecycle.
#   hub.sh install   build + (re)load launchd agents (hub, keepawake, renewcert, ear)
#   hub.sh install-backup  (re)load the nightly backup agent (after backup.sh init)
#   hub.sh restart   rebuild + restart the hub only (after running actions; --now: not)
#   hub.sh stop      unload the hub agent
#   hub.sh status    launchd state + healthz
#   hub.sh logs      tail the hub log
#   hub.sh url       print the console URL with a one-minute login code (first visit; a Terminal only)
#   hub.sh web       open the console in the browser (sets the cookie for a year)
#   hub.sh token     print the owner's hub token, for Apple Passwords (a Terminal only)
#   hub.sh daemon    Mac, optional: run the hub with no one signed in (a Terminal, sudo)
#   hub.sh agent     back from daemon to launch agents (a Terminal, sudo)
# On Linux the same commands drive systemd user units in ~/.config/systemd/user
# (life-hub.service, life-renewcert.timer, life-backup.timer) instead.
set -euo pipefail
cd "$(dirname "$0")"
SELF="$PWD/hub.sh"
ROOT=$(cd .. && pwd)
UID_=$(id -u)
ME=$(id -un)
OS=$(uname -s)
AGENTS=~/Library/LaunchAgents
# Daemon mode (SETUP.md, "Optional: keep the hub up with no one signed in"):
# a launch agent runs only while its user is signed in, and macOS signs in
# one user by itself after a restart, so a second owner on a shared Mac lost
# their hub at every restart. `hub.sh daemon` moves the hub, keepawake,
# renewcert (and backup, if loaded) to /Library/LaunchDaemons as
# com.life.<job>.<user>, run as this user: they start at boot. The suffix
# keeps two owners' daemons apart. What a daemon has no login session for:
# the login Keychain (so Claude signs in from ~/.claude-token, a
# `claude setup-token` token, exported to the hub and so to its sessions and
# jobs), the mic and speech (the ear agent stays a launch agent: it runs only
# while the owner is signed in), and opening apps (install-mac.sh installs
# without opening). Root only loads the plists; every job runs as the owner.
DAEMONS=/Library/LaunchDaemons
dpath() { echo "$DAEMONS/$1.$ME.plist"; }                 # $1 = agent label
is_daemon() { [[ $OS == Darwin && -f $(dpath com.life.hub) ]]; }
# The hub's own process (the daemon's bash execs it, so its argv is this).
# Empty, never a failure, when it is down (set -e would end the caller).
# pgrep reads a regex, so the path is escaped first: a checkout under
# "C++ (copy) [1]" must still match its own hub (life-distributable#313).
hub_pid() {
  local r; r=$(printf '%s' "$ROOT" | sed 's/[][\.*^$+?(){}|]/\\&/g')
  pgrep -U "$UID_" -f "^$r/ops/bin/hub -config $r/ops/hub.json" | head -1 || true
}
# cfg <key>: one hub.json value (plutil on a Mac, jq on Linux); fails when unset.
cfg() {
  if [[ $OS == Darwin ]]; then plutil -extract "$1" raw -o - hub.json
  else jq -er --arg k "$1" '.[$k] // empty' hub.json; fi
}
HOST=$(cfg public_host) # the one place the address lives

build() { make -s -C "$ROOT" -f Makefile build; } # signs the hub when TEAM_ID is set (Makefile: sign); -f: never a GNUmakefile (#225)
# rotate: on install/restart, a hub.log over 20 MB becomes hub.log.1 (the one
# kept copy, replacing the last) and the new hub starts a fresh file — it had
# grown to 138 MB (2026-09-14 cleanup). launchd reopens the path on start.
rotate() {
  local f=logs/hub.log
  [[ -f $f ]] || return 0
  if (( $(wc -c < "$f") > 20*1024*1024 )); then mv -f "$f" "$f.1"; fi
}
# The five launchd agents, written here into ~/Library/LaunchAgents (never
# load one by hand). ear: this Mac's voice (ops/ear.swift), kept alive; a
# rebuilt binary exits between lines and launchd starts the new one. hub: the server, kept alive, with the directory of
# hub.json claude_bin on its PATH (launchd has no nvm PATH, and an
# npm-installed claude needs its node next to it). keepawake: caffeinate -s,
# no idle sleep while on AC power, so the hub and its sessions stay reachable
# (on battery the Mac sleeps normally; no sudo, unlike pmset). renewcert:
# Tailscale certs last ~90 days, so renew-cert.sh runs every Monday at 04:00
# and asks for one good for 30 more days.
# backup: backup.sh nightly at 03:30, loaded separately once restic.env exists.
agent_body() { # $1 = label; the <dict> entries after Label
  case "$1" in
    com.life.hub) cat <<EOF
  <key>ProgramArguments</key>
  <array>$(hub_args)</array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>$BINDIR:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
    <key>HOME</key><string>$HOME</string>
    <key>LANG</key><string>en_US.UTF-8</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>StandardOutPath</key><string>$ROOT/ops/logs/hub.log</string>
  <key>StandardErrorPath</key><string>$ROOT/ops/logs/hub.log</string>
EOF
    ;;
    com.life.keepawake) cat <<EOF
  <key>ProgramArguments</key>
  <array><string>/usr/bin/caffeinate</string><string>-s</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
EOF
    ;;
    com.life.renewcert) cat <<EOF
  <key>ProgramArguments</key>
  <array><string>$ROOT/ops/renew-cert.sh</string></array>
  <key>StartCalendarInterval</key>
  <dict><key>Weekday</key><integer>1</integer><key>Hour</key><integer>4</integer><key>Minute</key><integer>0</integer></dict>
  <key>StandardOutPath</key><string>$ROOT/ops/logs/renew-cert.log</string>
  <key>StandardErrorPath</key><string>$ROOT/ops/logs/renew-cert.log</string>
EOF
    ;;
    com.life.ear) cat <<EOF
  <key>ProgramArguments</key>
  <array><string>$ROOT/ops/bin/ear</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>$ROOT/ops/logs/ear.log</string>
  <key>StandardErrorPath</key><string>$ROOT/ops/logs/ear.log</string>
EOF
    ;;
    com.life.backup) cat <<EOF
  <key>ProgramArguments</key>
  <array><string>$ROOT/ops/backup.sh</string></array>
  <key>StartCalendarInterval</key>
  <dict><key>Hour</key><integer>3</integer><key>Minute</key><integer>30</integer></dict>
  <key>StandardOutPath</key><string>$ROOT/ops/logs/backup.log</string>
  <key>StandardErrorPath</key><string>$ROOT/ops/logs/backup.log</string>
EOF
    ;;
    *) echo "hub.sh: no agent named $1" >&2; return 1 ;;
  esac
}
# The hub's ProgramArguments. As a daemon, bash first reads the Claude token
# (single-quoted: expanded when the daemon starts, never written here).
hub_args() {
  if [[ -n ${DAEMON:-} ]]; then
    printf '<string>/bin/bash</string><string>-c</string><string>%s</string>' \
      'export CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-token")"; exec "$0" "$@"'
  fi
  printf '<string>%s</string><string>-config</string><string>%s</string>' "$ROOT/ops/bin/hub" "$ROOT/ops/hub.json"
}
plist() { # $1 = label: the plist on stdout; DAEMON=1 prints the daemon's
  BINDIR=$(dirname "$(cfg claude_bin)")
  BINDIR=${BINDIR/#\~/$HOME}
  {
    echo '<?xml version="1.0" encoding="UTF-8"?>'
    echo '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">'
    echo '<plist version="1.0">'
    echo '<dict>'
    if [[ -n ${DAEMON:-} ]]; then
      echo "  <key>Label</key><string>$1.$ME</string>"
      echo "  <key>UserName</key><string>$ME</string>"
      echo "  <key>GroupName</key><string>$(id -gn)</string>"
      [[ $1 == com.life.hub ]] || # the hub's body sets its own
        echo "  <key>EnvironmentVariables</key><dict><key>HOME</key><string>$HOME</string><key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string></dict>"
    else
      echo "  <key>Label</key><string>$1</string>"
    fi
    agent_body "$1"
    echo '</dict>'
    echo '</plist>'
  }
}
render() { plist "$1" > "$2"; plutil -lint -s "$2"; } # $1 = label, $2 = file
load() { # $1 = label
  mkdir -p "$AGENTS"
  render "$1" "$AGENTS/$1.plist"
  launchctl bootout "gui/$UID_/$1" 2>/dev/null || true
  launchctl bootstrap "gui/$UID_" "$AGENTS/$1.plist"
}
# dload <label>: the same job as a daemon run as this user (sudo asks once).
# The plist goes straight from here into root's file (never a file this user
# could edit before root loads it), and the agent goes only once it is there.
dload() {
  local d
  d=$(dpath "$1")
  DAEMON=1 plist "$1" | sudo tee "$d.new" >/dev/null
  sudo chown root:wheel "$d.new"; sudo chmod 0644 "$d.new"
  sudo plutil -lint -s "$d.new"
  sudo launchctl bootout "system/$1.$ME" 2>/dev/null || true
  sudo mv -f "$d.new" "$d"
  launchctl bootout "gui/$UID_/$1" 2>/dev/null || true
  rm -f "$AGENTS/$1.plist"
  sudo launchctl bootstrap system "$d"
}
# dunload <label>: the daemon goes; `hub.sh install` loads the agent again.
dunload() {
  sudo launchctl bootout "system/$1.$ME" 2>/dev/null || true
  sudo rm -f "$(dpath "$1")"
}
DJOBS=(com.life.hub com.life.keepawake com.life.renewcert)
# daemon_check: the token a daemon signs in with is there and works (one
# Haiku turn, a fraction of a cent: a file that exists may be stale).
daemon_check() {
  [[ $OS == Darwin ]] || { echo "hub.sh daemon: Mac only; on Linux, sudo loginctl enable-linger $ME does this" >&2; exit 2; }
  [[ -t 0 ]] || { echo "hub.sh $1: run it yourself in a Terminal (it asks for sudo)" >&2; exit 2; }
  [[ -s ~/.claude-token ]] || { echo "hub.sh daemon: no ~/.claude-token. Run: $(cfg claude_bin) setup-token, then: umask 077; cat > ~/.claude-token (paste, Return, Ctrl-D)" >&2; exit 1; }
  [[ $(stat -f %Lp ~/.claude-token) == 600 ]] || chmod 600 ~/.claude-token
  local cb
  cb=$(cfg claude_bin); cb=${cb/#\~/$HOME}
  echo "▶ checking ~/.claude-token with one short Claude turn"
  CLAUDE_CODE_OAUTH_TOKEN="$(cat ~/.claude-token)" "$cb" -p --model haiku --max-turns 1 'Reply OK and nothing else.' </dev/null | grep -q OK ||
    { echo "hub.sh daemon: Claude refused ~/.claude-token; run setup-token again for a new one" >&2; exit 1; }
}

# Linux: the same jobs as systemd user units. life-hub.service is the hub
# (restarted on crash; KillMode=process so a restart leaves the sessions'
# tmux server and running actions alone, as launchd does); the timers run
# renew-cert.sh every Monday at 04:00 and backup.sh nightly at 03:30. No
# keep-awake unit: SETUP.md turns off suspend instead. The units start at
# boot and outlive a logout only with `loginctl enable-linger`.
UNITS=~/.config/systemd/user
[[ $OS == Darwin ]] || export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$UID_}
sd() { systemctl --user "$@"; }
unit_body() { # $1 = unit file name
  case "$1" in
    life-hub.service) cat <<EOF
[Unit]
Description=life hub
After=network-online.target

[Service]
ExecStart=$ROOT/ops/bin/hub -config $ROOT/ops/hub.json
Environment=PATH=$BINDIR:/usr/local/bin:/usr/bin:/bin
Environment=HOME=$HOME
Environment=LANG=C.UTF-8
Restart=always
RestartSec=5
KillMode=process
StandardOutput=append:$ROOT/ops/logs/hub.log
StandardError=append:$ROOT/ops/logs/hub.log

[Install]
WantedBy=default.target
EOF
    ;;
    life-renewcert.service|life-backup.service) local job=${1#life-}; job=${job%.service}
      [[ $job == renewcert ]] && job=renew-cert
      cat <<EOF
[Unit]
Description=life $job

[Service]
Type=oneshot
ExecStart=$ROOT/ops/$job.sh
StandardOutput=append:$ROOT/ops/logs/$job.log
StandardError=append:$ROOT/ops/logs/$job.log
EOF
    ;;
    life-renewcert.timer|life-backup.timer)
      local when='Mon *-*-* 04:00:00'; [[ $1 == life-backup.timer ]] && when='*-*-* 03:30:00'
      cat <<EOF
[Unit]
Description=life ${1%.timer} schedule

[Timer]
OnCalendar=$when
Persistent=true

[Install]
WantedBy=timers.target
EOF
    ;;
    *) echo "hub.sh: no unit named $1" >&2; return 1 ;;
  esac
}
unit() { # $1 = unit file name: write it
  BINDIR=$(dirname "$(cfg claude_bin)")
  BINDIR=${BINDIR/#\~/$HOME}
  mkdir -p "$UNITS"
  unit_body "$1" > "$UNITS/$1"
}
linger_note() {
  [[ $(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null) == yes ]] ||
    echo "note: run \`sudo loginctl enable-linger $(id -un)\` once, so the hub starts at boot and keeps running after you log out"
}

# restart_daemon: a daemon is the owner's own process, so a kill needs no
# sudo; launchd (KeepAlive) starts the new binary within its 5 s throttle.
restart_daemon() {
  local old new
  old=$(hub_pid)
  if [[ -n $old ]]; then kill "$old" 2>/dev/null || true; fi
  for _ in $(seq 1 30); do
    new=$(hub_pid)
    if [[ -n $new && $new != "$old" ]]; then return 0; fi
    sleep 1
  done
  echo "✘ the hub daemon did not come back in 30 s (logs/hub.log; after hub.sh stop, in a Terminal: sudo launchctl bootstrap system $(dpath com.life.hub))" >&2; return 1
}

case "${1:-}" in
  # As a daemon, install rewrites the daemons (sudo), so only in a Terminal;
  # a session's rebuild is `restart`.
  install) if is_daemon; then
             [[ -t 0 ]] || { echo "hub.sh install: the hub is a daemon, loaded with sudo: run it in a Terminal (hub.sh restart rebuilds from here)" >&2; exit 2; }
             exec "$SELF" daemon
           fi
           build; mkdir -p logs; rotate
           if [[ $OS == Darwin ]]; then for a in com.life.hub com.life.keepawake com.life.renewcert; do load $a; done
                [[ -x bin/ear ]] && load com.life.ear
           else for u in life-hub.service life-renewcert.service life-renewcert.timer; do unit $u; done
                sd daemon-reload; sd enable life-hub.service life-renewcert.timer
                sd restart life-hub.service; sd start life-renewcert.timer; linger_note; fi
           sleep 1; "$SELF" status ;;
  install-backup) mkdir -p logs
           if is_daemon; then [[ -t 0 ]] || { echo "hub.sh install-backup: a daemon is loaded with sudo: run it in a Terminal" >&2; exit 2; }
                dload com.life.backup
           elif [[ $OS == Darwin ]]; then load com.life.backup
           else unit life-backup.service; unit life-backup.timer; sd daemon-reload; sd enable --now life-backup.timer; fi ;;
  daemon)  daemon_check daemon
           build; mkdir -p logs; rotate
           echo "▶ moving the hub to a daemon run as $ME (sudo asks for your Mac password)"
           sudo -v # once, before anything is unloaded
           js=("${DJOBS[@]}")
           if [[ -f $AGENTS/com.life.backup.plist || -f $(dpath com.life.backup) ]]; then js+=(com.life.backup); fi
           for a in "${js[@]}"; do dload "$a"; done
           echo "✔ the hub now starts at boot, with no one signed in. The mic and speech run only while you are signed in."
           sleep 2; "$SELF" status ;;
  agent)   is_daemon || { echo "hub.sh agent: the hub is not a daemon"; exit 0; }
           [[ -t 0 ]] || { echo "hub.sh agent: run it yourself in a Terminal (it asks for sudo)" >&2; exit 2; }
           build # a broken build leaves the daemon up, not nothing
           sudo -v
           backup=; if [[ -f $(dpath com.life.backup) ]]; then backup=1; fi
           for a in "${DJOBS[@]}" com.life.backup; do dunload "$a"; done
           # The sessions' tmux server, started under the daemon, still holds
           # the token; launch-agent sessions sign in from the Keychain again.
           tmux set-environment -gu CLAUDE_CODE_OAUTH_TOKEN 2>/dev/null || true
           "$SELF" install
           [[ -z $backup ]] || "$SELF" install-backup ;;
  # An approved action still running is stopped by the next hub (its group
  # outlives this one; closeOrphans kills it) and comes back "uncertain". Wait for those first, up to 31 min (the action timeout is
  # 30), never on the action this restart runs inside (LIFE_ACTION: a land's
  # own `make build && nohup … restart` inherits it). --now skips the wait.
  restart) build; rotate
           if [[ "${2:-}" != "--now" ]]; then
             q="select count(*) from items where src='action' and state='running' and id<>'${LIFE_ACTION:-}'"
             bad=0
             for i in $(seq 1 1860); do
               # A read that fails is not zero: retry it, and after 10 in a
               # row refuse rather than kill an action we could not see.
               n=$("$ROOT/ops/db.sh" "$q" 2>/dev/null) || n=""
               if ! [[ "$n" =~ ^[0-9]+$ ]]; then
                 (( ++bad < 10 )) || { echo "✘ cannot read running actions; not restarting (--now forces it)" >&2; exit 1; }
                 sleep 1; continue
               fi
               bad=0
               (( n > 0 )) || break
               (( i % 60 == 1 )) && echo "▶ waiting on $n running action(s) before the restart"
               sleep 1
             done
           fi
           if is_daemon; then restart_daemon
           elif [[ $OS == Darwin ]]; then launchctl kickstart -k "gui/$UID_/com.life.hub"
           else sd restart life-hub.service; fi
           # A start can take seconds (a once-only scrub of stored chat), and
           # status's healthz probe is restart's exit code (renew-cert.sh
           # fails on it), so give the new hub up to 30 s to answer first.
           for _ in $(seq 1 30); do sleep 1; curl -fsS --max-time 3 "https://$HOST/healthz" >/dev/null 2>&1 && break; done
           "$SELF" status ;;
  # A daemon is unloaded only by root: `hub.sh agent` brings back the agent.
  stop)    if is_daemon; then sudo launchctl bootout "system/com.life.hub.$ME"
           elif [[ $OS == Darwin ]]; then launchctl bootout "gui/$UID_/com.life.hub"
           else sd stop life-hub.service; fi ;;
  status)  if is_daemon; then echo "runs as: a daemon (starts at boot, no sign-in needed)"
                p=$(hub_pid); if [[ -n $p ]]; then echo "state = running"; echo "pid = $p"; else echo "state = not running"; fi
           elif [[ $OS == Darwin ]]; then launchctl print "gui/$UID_/com.life.hub" | grep -E "state|pid" | head -3
           else echo "state = $(sd show -p SubState --value life-hub.service)"
                echo "pid = $(sd show -p MainPID --value life-hub.service)"; fi
           su_=$(cfg session_user 2>/dev/null || true)
           if [[ -n $su_ ]]; then echo "sessions run as: $su_"; else echo "sessions run as: $(id -un) (the owner: the gate is a rule, not a wall)"; fi
           # Linux has no separate session user yet, so the gate is never a wall there (#311).
           [[ $OS == Darwin ]] || echo "gate: advisory (no separate user on Linux)"
           curl -fsS --max-time 3 "https://$HOST/healthz" && echo ;;
  logs)    tail -f logs/hub.log ;;
  # A session user has only its own token (LIFE_SESSION_TOKEN): the console
  # opens as that session, so browse.js and web-smoke.sh work from its clone.
  # The owner's token only to a person at a Terminal (stdin a tty, as
  # decider-set.sh): run from a session it put the token in the session's
  # transcript (#129). web-smoke.sh builds its own URL.
  # The URL carries a one-minute single-use login code, never the token: a
  # ?token= link stayed in the browser's history (#161). The token goes to
  # curl on stdin, so no process listing shows it either.
  url)     if [[ -n "${LIFE_SESSION_TOKEN:-}" ]]; then tok=$LIFE_SESSION_TOKEN
           elif [[ -t 0 ]]; then tok=$(cat secrets/hub.token)
           else echo "https://$HOST/"; echo "hub.sh url: the owner's code is minted only in a Terminal" >&2; exit 2; fi
           code=$(printf 'Authorization: Bearer %s\n' "$tok" | curl -fsS --max-time 5 -X POST -H @- "https://$HOST/api/v1/login-codes" | sed -n 's/.*"code": *"\([0-9a-f]*\)".*/\1/p') || code=
           [[ -n "$code" ]] || { echo "hub.sh url: the hub gave no login code (is it up?)" >&2; exit 1; }
           echo "https://$HOST/?code=$code" ;;
  web)     if [[ $OS == Darwin ]]; then open "$("$SELF" url)"; else xdg-open "$("$SELF" url)"; fi ;;
  # The owner's token, for the Passwords entry `life hub` that the desktop app
  # on another Mac and the phone's Settings paste from (SETUP step 5.7). Only
  # to a person at a Terminal, as url: never into a session's transcript.
  token)   [[ -t 0 && -t 1 ]] || { echo "hub.sh token: printed only in a Terminal window" >&2; exit 2; }
           cat secrets/hub.token; echo ;;
  *) sed -n '2,15p' "$0"; exit 1 ;;
esac
