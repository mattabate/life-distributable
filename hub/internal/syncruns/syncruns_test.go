package syncruns

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"life/hub/internal/store"
)

func TestHealthNamesTheFailingStreak(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	l.Record("mail", at(0), at(0).Add(time.Minute), errors.New("old"))
	l.Record("mail", at(6), at(6).Add(time.Minute), nil)
	l.Record("mail", at(12), at(12).Add(time.Minute), errors.New("401"))
	l.Record("mail", at(18), at(18).Add(time.Minute), errors.New("403"))
	l.Record("gcal", at(1), at(1).Add(time.Second), nil)

	h, err := l.Health()
	if err != nil {
		t.Fatal(err)
	}
	m := h["mail"]
	if m.Fails != 2 || m.Error != "403" || !m.Since.Equal(at(12)) ||
		!m.LastOK.Equal(at(6).Add(time.Minute)) || !m.LastRun.Equal(at(18).Add(time.Minute)) {
		t.Fatalf("mail = %+v", m)
	}
	g := h["gcal"]
	if g.Fails != 0 || g.Error != "" || !g.LastOK.Equal(at(1).Add(time.Second)) {
		t.Fatalf("gcal = %+v", g)
	}
	if _, ok := h["device"]; ok {
		t.Fatal("a task that never ran has no health")
	}
}

// A database from before the cleanup: the user half of a stored login goes at
// the next start, and an error with no login in it stays as it was.
func TestStoredLoginIsBlankedOnce(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate("syncruns", Schema[:2]); err != nil {
		t.Fatal(err)
	}
	old := &Log{db: db}
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	old.Record("feed", now, now, errors.New(`Get "https://USERHALF:***@feed.example.com/accounts?pending=1": context deadline exceeded`))
	old.Record("mail", now, now, errors.New(`Get "https://mail.example.com/v1": context deadline exceeded`))
	const date = `parsing time "abc" as "2006-01-02": cannot parse "abc" as "2006"`
	old.Record("date", now, now, errors.New(date))
	gone := map[string]string{
		"broken":   `parse "https://USERHALF:PASSHALF@bad host/x": invalid character " " in host name`,
		"noHost":   `parse "https://USERHALF:PASSHALF": invalid port ":PASSHALF" after host`,
		"two":      `Get "https://USERHALF:***@a.example.com/x": EOF` + "\n" + `Get "https://USERHALF:***@b.example.com/x": EOF`,
		"userOnly": `Get "https://USERHALF@feed.example.com/x": EOF`,
		"noScheme": `Get "USERHALF:PASSHALF@feed.example.com/x": unsupported protocol scheme "userhalf"`,
		"noSlash":  `Get "http:USERHALF:PASSHALF@feed.example.com/x": http: no Host in request URL`,
	}
	for name, e := range gone {
		old.Record(name, now, now, errors.New(e))
	}
	l, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	h, err := l.Health()
	if err != nil {
		t.Fatal(err)
	}
	for name := range gone {
		if got := h[name].Error; got != "an older error, removed: it may have quoted a login" {
			t.Errorf("%s = %s", name, got)
		}
	}
	if got := h["date"].Error; got != date {
		t.Errorf("date = %s", got)
	}
	if got := h["feed"].Error; got != `Get "https://REDACTED@feed.example.com/accounts?pending=1": context deadline exceeded` {
		t.Errorf("feed = %s", got)
	}
	if got := h["mail"].Error; got != `Get "https://mail.example.com/v1": context deadline exceeded` {
		t.Errorf("mail = %s", got)
	}
}
