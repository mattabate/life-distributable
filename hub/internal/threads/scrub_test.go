package threads

import (
	"strings"
	"testing"

	"life/hub/internal/secrets"
)

// The hub's own token is bare hex, no shape Redact can know, so the hub hands
// it over (secrets.Known) and stored rows holding it are scrubbed too (#336).
// The value is broken every two characters so no GLOB of the pre-filter
// selects the row: only the exact-value match does.
func TestScrubStoredHubToken(t *testing.T) {
	m, _, _ := setup(t)
	tok := strings.Repeat("3c-", 16)
	secrets.Known(tok)
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text) VALUES ('t','2026-12-09T00:00:00Z','owner','message',?)`, "token "+tok)
	m.db.Exec(`DELETE FROM settings WHERE key=?`, scrubKey)
	m.scrubStoredSecrets()
	var left int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE text LIKE '%'||?||'%'`, tok).Scan(&left)
	if left != 0 {
		t.Fatal("a stored row still holds the hub token")
	}
}

// A key stored before the hub redacted on the way in is scrubbed once at
// start; a row without one is not touched.
func TestScrubStoredSecrets(t *testing.T) {
	m, _, _ := setup(t)
	key := "github" + "_pat_" + strings.Repeat("a1B2", 12)
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text) VALUES ('t','2026-01-01T00:00:00Z','owner','message',?)`, "here it is "+key)
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text) VALUES ('t','2026-01-01T00:00:01Z','owner','message','see https://example.com/a:b and x@y.z')`)
	m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, body) VALUES ('t','r','2026-01-01T00:00:00Z','tool_result',?)`, "out: "+key)
	m.db.Exec(`DELETE FROM settings WHERE key=?`, scrubKey)
	m.scrubStoredSecrets()
	var left, plain int
	m.db.QueryRow(`SELECT (SELECT COUNT(*) FROM thread_messages WHERE text LIKE '%'||?||'%') + (SELECT COUNT(*) FROM thread_events WHERE body LIKE '%'||?||'%')`, key, key).Scan(&left)
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE text='see https://example.com/a:b and x@y.z'`).Scan(&plain)
	if left != 0 || plain != 1 {
		t.Fatalf("%d rows still hold the key, %d plain rows kept", left, plain)
	}
	if m.db.Setting(scrubKey) == "" {
		t.Fatal("the scrub did not record that it ran")
	}
}

// The hub's door, drop and browser keys and the vendor keys stored before
// Redact knew them are scrubbed too: the SQL's narrowing must let them by.
func TestScrubStoredHubKeys(t *testing.T) {
	m, _, _ := setup(t)
	mac := strings.Repeat("0f", 32)
	keys := []string{"d" + "1.other-hub." + mac, "p" + "1." + mac, "b" + "1.1767225600.." + mac,
		"sk" + "_live_" + mac, "x" + "app-1-A0123-" + mac, "h" + "f_" + mac[:34]}
	for i, k := range keys {
		m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text) VALUES ('t',?,'owner','message',?)`, "2026-01-01T00:00:0"+string(rune('0'+i))+"Z", "key "+k)
	}
	m.db.Exec(`DELETE FROM settings WHERE key=?`, scrubKey)
	m.scrubStoredSecrets()
	var left int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE text LIKE '%'||?||'%'`, mac[:34]).Scan(&left)
	if left != 0 {
		t.Fatalf("%d stored rows still hold a key", left)
	}
}

// A hub that ran the scrub before Redact knew a starred-out login runs it
// again: the setting's name moved on with the shape.
func TestScrubRunsAgainForAStarredLogin(t *testing.T) {
	m, _, _ := setup(t)
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text) VALUES ('t','2026-01-01T00:00:00Z','owner','message','Get "https://US/ER@USERHALF:***@feed.example.com/x": timeout')`)
	m.db.Exec(`DELETE FROM settings WHERE key LIKE 'secrets_scrubbed:%'`)
	m.db.SetSetting("secrets_scrubbed:4", "2026-01-01T00:00:00Z")
	m.scrubStoredSecrets()
	var left int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE text LIKE '%USERHALF%'`).Scan(&left)
	if left != 0 {
		t.Fatal("a starred-out login kept its user half in a stored row")
	}
}

// A decider code pasted in lowercase is the code (the phone uppercases), so
// the SQL's narrowing must not drop it: GLOB is case-sensitive.
func TestScrubStoredLowercaseDeciderCode(t *testing.T) {
	m, _, _ := setup(t)
	code := strings.Join([]string{"7k2mq", "x9ptb", "4hn0c", "rw8ez"}, "-")
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text) VALUES ('t','2026-01-01T00:00:00Z','owner','message',?)`, "code "+code)
	m.db.Exec(`DELETE FROM settings WHERE key=?`, scrubKey)
	m.scrubStoredSecrets()
	var left int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE text LIKE '%'||?||'%'`, code).Scan(&left)
	if left != 0 {
		t.Fatal("a lowercase decider code was left in a stored row")
	}
}
