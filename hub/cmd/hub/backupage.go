package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// backupStale: how old the newest clean-finish stamp may get before the hub
// raises its ask. The backup runs nightly (03:30), so 36 hours means at least
// one whole night finished nothing.
const backupStale = 36 * time.Hour

// backupStamps: the ops/logs/<name>.ok files (epoch seconds) a backup job
// writes when it finishes clean. ops/backup.sh writes backup.ok; a nightly
// job added later appends its own name here. The weekly restore drill's
// restore.ok is not one: it has its own age (restoreAgeAsk), or a fresh
// backup.ok would hide a stale drill (#312).
var backupStamps = []string{"backup"}

// restoreStale: how old restore.ok may get. backup.sh runs the drill once
// the stamp is 5.5 days old, so 8 days means at least two nights ran no
// passing drill.
const restoreStale = 8 * 24 * time.Hour

// readStamp: one ops/logs/<name>.ok, zero when missing or unreadable.
func readStamp(logs, name string) time.Time {
	b, err := os.ReadFile(filepath.Join(logs, name+".ok"))
	if err != nil {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// restoreAgeAsk says what to ask the owner when the restore drill has not
// passed in restoreStale (#312). Quiet while the nightly backup itself is
// stale (backupAgeAsk's ask already says nothing runs) and when the drill
// never passed: an install without backups, or one whose drill has failed
// every time, which backup.sh asks about on each failure.
func restoreAgeAsk(logs string, now time.Time) (title, detail string, due bool) {
	last := readStamp(logs, "restore")
	if last.IsZero() || now.Sub(last) <= restoreStale {
		return "", "", false
	}
	if _, _, stale := backupAgeAsk(logs, now); stale {
		return "", "", false
	}
	title = "No restore drill has passed since " + last.Local().Format("Jan 2, 2006")
	detail = "The nightly backups finish, but the weekly check that the newest snapshot's life.db restores and passes integrity_check last passed " +
		last.Local().Format("Mon Jan 2 15:04") + " (ops/logs/restore.ok). See ops/logs/backup.log, or run `bash ops/restore-drill.sh` in a Terminal."
	return title, detail, true
}

// backupAgeAsk says what to ask the owner when no nightly backup has finished
// clean in backupStale. backup.sh's own trap raises an ask only when it runs
// and fails while the hub is up; a night where launchd starts nothing (the
// Mac asleep, a broken plist) or a failure while the hub is down raised
// nothing (#151). The title carries the newest stamp's day, so one stall is
// one ask (AskSeen) and a later stall gets its own. No stamps at all (a fresh
// install, or backups never set up) raises nothing.
func backupAgeAsk(logs string, now time.Time) (title, detail string, due bool) {
	var newest time.Time
	var seen []string
	for _, name := range backupStamps {
		t := readStamp(logs, name)
		if t.IsZero() {
			continue
		}
		seen = append(seen, name+" "+t.Local().Format("Mon Jan 2 15:04"))
		if t.After(newest) {
			newest = t
		}
	}
	if newest.IsZero() || now.Sub(newest) <= backupStale {
		return "", "", false
	}
	title = "No nightly backup has finished since " + newest.Local().Format("Jan 2, 2006")
	detail = "Last clean finish (ops/logs/<job>.ok): " + strings.Join(seen, "; ") +
		". Nothing ran or every run failed: check " + backupAgentCheck() + " (`ops/hub.sh install-backup` reloads it), and ops/logs/backup.log."
	return title, detail, true
}

// backupAgentCheck: how to see the nightly job is loaded. ops/hub.sh writes a
// launchd agent on a Mac and a systemd user timer on Linux.
func backupAgentCheck() string {
	if runtime.GOOS == "linux" {
		return "the computer was awake, `systemctl --user list-timers life-backup.timer`"
	}
	return "the Mac was awake, `launchctl list | grep com.life.backup`"
}
