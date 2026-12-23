package main

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// certWarn: how long before the hub's TLS cert expires its ask is raised.
// ops/renew-cert.sh runs weekly and asks Tailscale for a cert good for 30
// more days (--min-validity), so a renewal that worked never leaves under 23;
// 21 left means a run failed, minted nothing, or the job is not running.
// (The job used to be monthly with no --min-validity: Tailscale re-mints by
// itself only late in a cert's life, so a cert ending mid-month raised the
// ask with nothing failed.)
const certWarn = 21 * 24 * time.Hour

// certAsk reads the hub's TLS cert and, inside certWarn of its NotAfter,
// says what to ask the owner. The hub loads the cert once at start, so
// nothing else ever looked: a failed renewal was silent until TLS broke and
// the phone could not reach the hub (life-distributable#64). The title
// carries the date, so the ask is raised once per cert (AskSeen) and a
// renewed cert that fails again gets its own. logFile is the renewal job's
// log: the detail says what its last run did, never a failure the log does
// not show.
func certAsk(certFile, logFile string, now time.Time) (title, detail string, due bool, err error) {
	b, err := os.ReadFile(certFile)
	if err != nil {
		return "", "", false, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return "", "", false, fmt.Errorf("%s: no PEM block", certFile)
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return "", "", false, fmt.Errorf("%s: %w", certFile, err)
	}
	if c.NotAfter.Sub(now) > certWarn {
		return "", "", false, nil
	}
	day := c.NotAfter.Local().Format("Jan 2, 2006")
	title = "Renew the hub's TLS cert: it expires on " + day
	detail = fmt.Sprintf("Run `ops/renew-cert.sh` on the Mac the hub runs on; it mints a new cert and restarts the hub. Past %s the phone and the web cannot reach the hub.\n\n%s See ops/logs/renew-cert.log.", c.NotAfter.Local().Format("Mon Jan 2 15:04"), lastRenewal(logFile, now))
	return title, detail, true, nil
}

var (
	renewRunRe  = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:Z|[-+]\d\d:\d\d)) renewing cert for `)
	renewFailRe = regexp.MustCompile(`^renew-cert FAILED \(exit (\d{1,3})\) (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)`)
)

// lastRenewal: one sentence on the renewal job's last run, from its log
// (renew-cert.sh's own two lines; Tailscale's words are never quoted). The
// log is small: one run is a few lines.
func lastRenewal(logFile string, now time.Time) string {
	b, _ := os.ReadFile(logFile)
	var at time.Time
	exit := ""
	for _, l := range strings.Split(string(b), "\n") {
		if m := renewRunRe.FindStringSubmatch(l); m != nil {
			if t, err := time.Parse(time.RFC3339, m[1]); err == nil {
				at, exit = t, ""
			}
		} else if m := renewFailRe.FindStringSubmatch(l); m != nil {
			// The line carries its own time: the script can fail before it
			// prints its run line, and that failure is not the run before's.
			if t, err := time.ParseInLocation("2006-01-02 15:04:05", m[2], time.Local); err == nil {
				at, exit = t, m[1]
			}
		}
	}
	if at.IsZero() {
		return "The weekly renewal has no run in its log: the job may not be loaded (`ops/hub.sh install` loads it)."
	}
	on := at.Local().Format("Mon Jan 2")
	switch {
	case exit != "":
		return fmt.Sprintf("The weekly renewal failed on %s (exit %s).", on, exit)
	case now.Sub(at) > 8*24*time.Hour:
		return fmt.Sprintf("The weekly renewal last ran on %s, over a week ago: the job may not be weekly yet (`ops/hub.sh install` reloads it).", on)
	}
	return fmt.Sprintf("The weekly renewal ran on %s and logged no error, yet the cert is still the old one.", on)
}
