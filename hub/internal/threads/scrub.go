package threads

import (
	"fmt"
	"log"
	"time"

	"life/hub/internal/secrets"
)

// scrubKey: bump the suffix when secrets.Redact learns a shape, and the next
// start scrubs the stored rows for it once.
const scrubKey = "secrets_scrubbed:5" // 2: the decider code, in any case (GLOB is case-sensitive, so the SQL takes both); 3: the door, drop and browser keys, Stripe, Slack app, Hugging Face and the guard's other vendors; 4: the hub's own token (secrets.Known); 5: a login whose password is already starred out

// scrubStoredSecrets runs secrets.Redact once over the chat already stored:
// the keys pasted or printed before the hub redacted on the way in. The SQL
// only narrows to rows that could hold one; Redact decides. Backups made
// before still hold the old text, so a key found here should be rotated, not
// just hidden.
func (m *Manager) scrubStoredSecrets() {
	if m.db.Setting(scrubKey) != "" {
		return
	}
	const maybe = ` GLOB '*github_pat_*' OR %[1]s GLOB '*gh[pousr]_[A-Za-z0-9][A-Za-z0-9]*' OR %[1]s GLOB '*sk-[A-Za-z0-9_-][A-Za-z0-9_-][A-Za-z0-9_-]*' OR %[1]s GLOB '*AIza*' OR %[1]s GLOB '*ya29.*' OR %[1]s GLOB '*1//0*' OR %[1]s GLOB '*GOCSPX-*' OR %[1]s GLOB '*AKIA*' OR %[1]s GLOB '*ASIA*' OR %[1]s GLOB '*xox[baprs]-*' OR %[1]s GLOB '*tskey-*' OR %[1]s GLOB '*K00*' OR %[1]s GLOB '*s1.*' OR %[1]s GLOB '*d1.*' OR %[1]s GLOB '*p1.*' OR %[1]s GLOB '*b1.*' OR %[1]s GLOB '*k_live_*' OR %[1]s GLOB '*k_test_*' OR %[1]s GLOB '*xapp-*' OR %[1]s GLOB '*hf_*' OR %[1]s GLOB '*glpat-*' OR %[1]s GLOB '*xai-*' OR %[1]s GLOB '*gsk_*' OR %[1]s GLOB '*npm_*' OR %[1]s GLOB '*pypi-*' OR %[1]s GLOB '*_v1_*' OR %[1]s GLOB '*hooks.slack.com/*' OR %[1]s GLOB '*/api/webhooks/*' OR %[1]s GLOB '*:AA*' OR %[1]s GLOB '*PRIVATE KEY-----*' OR %[1]s GLOB '*://*:*@*' OR %[1]s GLOB '*[0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z]?[0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z]?[0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z]?[0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z][0-9A-Za-z]*'`
	n := 0
	for _, t := range []struct{ table, col string }{
		{"thread_messages", "text"}, {"thread_events", "body"}, {"thread_events", "title"}, {"thread_events", "summary"}, {"prompts", "text"},
	} {
		where := t.col + fmt.Sprintf(maybe, t.col)
		var args []any
		for _, v := range secrets.KnownValues() {
			where += ` OR instr(` + t.col + `, ?)>0`
			args = append(args, v)
		}
		rows, err := m.db.Query(`SELECT rowid, `+t.col+` FROM `+t.table+` WHERE `+where, args...)
		if err != nil {
			log.Printf("threads: scrub %s.%s: %v", t.table, t.col, err)
			return
		}
		fix := map[int64]string{}
		for rows.Next() {
			var id int64
			var s string
			if rows.Scan(&id, &s) == nil && secrets.HasShape(s) {
				fix[id] = secrets.Redact(s)
			}
		}
		rows.Close()
		for id, s := range fix {
			if _, err := m.db.Exec(`UPDATE `+t.table+` SET `+t.col+`=? WHERE rowid=?`, s, id); err != nil {
				log.Printf("threads: scrub %s.%s: %v", t.table, t.col, err)
				return
			}
		}
		n += len(fix)
	}
	log.Printf("threads: %d stored rows held a credential shape; redacted", n)
	m.db.SetSetting(scrubKey, ts(time.Now()))
}
