package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeCert writes a self-signed PEM cert valid until notAfter.
func writeCert(t *testing.T, notAfter time.Time) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "hub.test"},
		NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "hub.crt")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The hub loads its cert once and nothing read NotAfter: a failed monthly
// ops/renew-cert.sh was silent until TLS broke and the phone could not reach
// the hub (life-distributable#64). Inside 21 days the daily check raises an
// ask whose title is the action and carries the date (so it is raised once
// per cert, deduped by title); a fresh cert raises nothing.
func TestCertCloseToExpiryIsAnAsk(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.Local)
	expires := now.Add(10 * 24 * time.Hour)
	noLog := filepath.Join(t.TempDir(), "renew-cert.log")
	title, detail, due, err := certAsk(writeCert(t, expires), noLog, now)
	if err != nil || !due {
		t.Fatalf("due=%v err=%v", due, err)
	}
	if !strings.HasPrefix(title, "Renew the hub's TLS cert") || !strings.Contains(title, expires.Format("Jan 2, 2006")) {
		t.Fatalf("title %q", title)
	}
	if !strings.Contains(detail, "ops/renew-cert.sh") {
		t.Fatalf("detail %q", detail)
	}
	if _, _, due, err := certAsk(writeCert(t, now.Add(60*24*time.Hour)), noLog, now); err != nil || due {
		t.Fatalf("a 60-day cert: due=%v err=%v", due, err)
	}
	if _, _, _, err := certAsk(filepath.Join(t.TempDir(), "missing.crt"), noLog, now); err == nil {
		t.Fatal("a missing cert file is no error")
	}
}

// The ask said "the monthly renewal has not landed" whatever the log held,
// also when the last run had worked and Tailscale had only answered
// "unchanged". Its words now come from the job's last run in the log, and
// name a failure only when that run logged one.
func TestCertAskSaysWhatTheLastRenewalDid(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)
	crt := writeCert(t, now.Add(20*24*time.Hour))
	// The script's own two lines: `date -Iseconds` (an offset, never "Z")
	// and the trap's `date "+%F %T"`.
	ran := func(d time.Time) string {
		return d.Format("2006-01-02T15:04:05-07:00") + " renewing cert for hub.test\n"
	}
	failed := func(d time.Time) string {
		return "renew-cert FAILED (exit 3) " + d.Add(7*time.Second).Format("2006-01-02 15:04:05") + "\n"
	}
	old, mid, last := now.Add(-28*24*time.Hour), now.Add(-9*24*time.Hour), now.Add(-2*24*time.Hour)
	unchanged := "Public cert unchanged at secrets/hub.test.crt\nPrivate key unchanged at secrets/hub.test.key\n"
	notOurs := "500 Internal Server Error: renew-cert FAILED (exit 9) 2026-11-16 12:00:09 is not ours\n"
	for _, c := range []struct{ name, log, want string }{
		{"no log", "", "has no run in its log"},
		{"ran clean", ran(old) + failed(old) + ran(last) + notOurs + unchanged, "ran on " + last.Format("Mon Jan 2") + " and logged no error"},
		{"failed", ran(old) + unchanged + ran(last) + failed(last) + notOurs, "failed on " + last.Format("Mon Jan 2") + " (exit 3)"},
		// The trap is set before the run line is printed: a run that fails
		// first leaves only its FAILED line, dated itself, not the run before.
		{"failed", ran(mid) + unchanged + failed(last), "failed on " + last.Format("Mon Jan 2") + " (exit 3)"},
		{"failed", failed(last), "failed on " + last.Format("Mon Jan 2") + " (exit 3)"},
		{"not running", ran(old) + unchanged, "last ran on " + old.Format("Mon Jan 2") + ", over a week ago"},
		{"utc", last.UTC().Format(time.RFC3339) + " renewing cert for hub.test\n", "ran on " + last.Format("Mon Jan 2") + " and logged no error"},
	} {
		logf := filepath.Join(t.TempDir(), "renew-cert.log")
		if c.log != "" {
			if err := os.WriteFile(logf, []byte(c.log), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, detail, due, err := certAsk(crt, logf, now)
		if err != nil || !due {
			t.Fatalf("%s: due=%v err=%v", c.name, due, err)
		}
		if !strings.Contains(detail, c.want) {
			t.Errorf("%s: detail %q lacks %q", c.name, detail, c.want)
		}
		if strings.Contains(detail, "failed") != (c.name == "failed") {
			t.Errorf("%s: detail %q names a failure wrongly", c.name, detail)
		}
		if strings.Contains(detail, "Internal Server Error") || strings.Contains(detail, "unchanged") {
			t.Errorf("%s: detail %q quotes the log", c.name, detail)
		}
	}
}

// The renewal must land before certAsk's 21 days: the job runs weekly and
// asks for 30 more days of validity, so a working week leaves 23 or more.
// Monthly with no --min-validity, a cert ending mid-month was never renewed
// in time ("unchanged" with 20 days left).
func TestRenewCertLandsBeforeTheAsk(t *testing.T) {
	sh, err := os.ReadFile("../../../ops/renew-cert.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), " cert --min-validity 720h ") {
		t.Error("renew-cert.sh does not ask for --min-validity 720h")
	}
	if 720*time.Hour-7*24*time.Hour <= certWarn {
		t.Error("a weekly run at 30 days of validity can land inside certWarn")
	}
	hs, err := os.ReadFile("../../../ops/hub.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hs), "<key>Weekday</key><integer>1</integer><key>Hour</key><integer>4</integer>") || strings.Contains(string(hs), "<key>Day</key>") {
		t.Error("hub.sh's launchd renewal job is not weekly")
	}
	if !strings.Contains(string(hs), "when='Mon *-*-* 04:00:00'") {
		t.Error("hub.sh's systemd renewal timer is not weekly")
	}
}

// A failed `tailscale cert` in ops/renew-cert.sh raises an ask through
// lifectl, as backup.sh's trap does, instead of one log line. Run on a copy
// with a failing tailscale and a lifectl that records its arguments.
func TestRenewCertFailureIsAnAsk(t *testing.T) {
	needHubJSONReader(t)
	src, err := os.ReadFile("../../../ops/renew-cert.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ops, fake := filepath.Join(dir, "ops"), filepath.Join(dir, "fake")
	asked := filepath.Join(dir, "asked")
	for _, d := range []string{filepath.Join(ops, "bin"), fake} {
		os.MkdirAll(d, 0o755)
	}
	os.WriteFile(filepath.Join(ops, "renew-cert.sh"), src, 0o755)
	os.WriteFile(filepath.Join(ops, "hub.json"), []byte(`{"public_host":"hub.test:8443"}`), 0o644)
	os.WriteFile(filepath.Join(ops, "bin", "lifectl"), []byte("#!/bin/sh\necho \"$@\" > "+asked+"\n"), 0o755)
	os.WriteFile(filepath.Join(fake, "tailscale"), []byte("#!/bin/sh\necho no >&2\nexit 3\n"), 0o755)
	cmd := exec.Command("bash", filepath.Join(ops, "renew-cert.sh"))
	cmd.Env = append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("a failed renewal exited 0: %s", out)
	}
	b, err := os.ReadFile(asked)
	if err != nil || !strings.Contains(string(b), "ask add Renew the hub's TLS cert") || !strings.Contains(string(b), "exit 3") {
		t.Fatalf("no ask raised: %q %v", b, err)
	}
}
