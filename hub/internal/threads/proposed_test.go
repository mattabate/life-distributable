package threads

import (
	"strings"
	"testing"
	"time"
)

// hubOpened makes a session's opening message a teammate's relay, so the turn
// in flight is not on the owner's words.
func hubOpened(m *Manager, threadID string) {
	m.db.Exec(`UPDATE thread_messages SET role='system', kind='relay', author='claude:thread:other' WHERE thread_id=? AND role='owner'`, threadID)
}

func proposeFor(t *testing.T, m *Manager, threadID, title string) {
	t.Helper()
	now := ts(time.Now())
	if _, err := m.db.Exec(`INSERT INTO items (id, src, kind, state, title, thread_id, created_at, updated_at, source) VALUES ('20261029-230000-aaaaaaaa','action','share','proposed',?,?,?,?,'claude')`, title, threadID, now, now); err != nil {
		t.Fatal(err)
	}
}

// A reply beside an approval raised this turn is folded, not a second card;
// an approval from an earlier turn that is still waiting does not fold the
// next turn's reply. The first turn is a teammate's: on the owner's own
// message the reply is theirs (TestAnswerToOwnerSurvivesAnApproval).
func TestReplyBesideAnApprovalIsNotASecondCard(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("Batch", "life", "", "Post the issues.", "", "", nil)
	hubOpened(m, th.ID)
	proposeFor(t, m, th.ID, "Post 22 issues")
	complete(t, m, th.ID, "Say: Hey, batch seven is ready to post. Approve and I'll post them.")
	if a := m.activeAsks(th.ID); len(a) != 0 {
		t.Fatalf("a read card beside the approval: %+v", a)
	}
	var said int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE thread_id=? AND role='claude' AND text LIKE '%ready to post%'`, th.ID).Scan(&said)
	if said != 0 {
		t.Fatal("the folded reply still shows as a message")
	}

	time.Sleep(2 * time.Millisecond)
	if err := m.Send(th.ID, "How many builders were there?"); err != nil {
		t.Fatal(err)
	}
	complete(t, m, th.ID, "Say: Hey, twelve builders.")
	if a := m.activeAsks(th.ID); len(a) != 1 || a[0].Kind != "read" {
		t.Fatalf("the next turn's answer should be a read card: %+v", a)
	}
}

// Where the owner wrote lately (ownerWrote), words addressed to them are their
// card even beside an approval, which may be about something else. Elsewhere,
// or not addressed to them, the fold stays.
func TestAnswerToOwnerSurvivesAnApproval(t *testing.T) {
	const answer = "Hey Alex, I can't read your contacts today. Export them from your phone."
	for _, c := range []struct {
		name, reply string
		own         bool
		cards       int
	}{
		{"a Say on their turn", "Say: " + answer + "\n\n1. Tap Lists.", true, 1},
		{"a greeting on their turn", answer, true, 1},
		{"a Say under a working note", "The approval is up.\n\nSay: " + answer + "\n\n1. Tap Lists.", true, 1},
		{"a question on their turn", "Should both contacts lists go?", true, 1},
		{"a question on the hub's turn", "Should both contacts lists go?", false, 0},
		{"a Say on the hub's turn", "Say: " + answer, false, 0},
		{"a working note on their turn", "The approval is up.", true, 0},
		{"the token on their turn", "[end]", true, 0},
	} {
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "Read my contacts.", "", "", nil)
		if !c.own {
			hubOpened(m, th.ID)
		}
		proposeFor(t, m, th.ID, "Change the approval gate")
		complete(t, m, th.ID, c.reply)
		a := m.activeAsks(th.ID)
		if len(a) != c.cards {
			t.Errorf("%s: %d cards, want %d: %+v", c.name, len(a), c.cards, a)
		} else if c.cards == 1 && (a[0].Kind != replyKind(c.reply, "") || !strings.Contains(a[0].Title, "contacts")) {
			t.Errorf("%s: the card is not the answer: %+v", c.name, a[0])
		}
	}
}

// A working note over [end], in a turn the hub or a teammate opened, is not
// the owner's read card. Words meant for them, a question, or any answer to
// their own message still reach them.
func TestNoteOverEndIsNoCard(t *testing.T) {
	const note = "Not rebased yet: still 9 ahead and 2 behind. The next wake covers it.\n\n[end]"
	for _, c := range []struct {
		name, reply string
		own         bool
		cards       int
	}{
		{"note, hub's turn", note, false, 0},
		{"note, backticks", "Nothing changed.\n`[end]`", false, 0},
		{"note, the owner's turn", note, true, 1},
		{"no token", "The build is up.", false, 1},
		{"token on the first line only", "[end]\n\nThe build is up.", false, 1},
		{"a Say", "Say: Hey Alex, the build is up.\n\n[end]", false, 1},
		{"a greeting", "Hey Alex, the build is up.\n\n[end]", false, 1},
		{"a question", "Two folders are left. Should both go?\n\n[end]", false, 1},
	} {
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "Look at the branch.", "", "", nil)
		if !c.own {
			hubOpened(m, th.ID)
		}
		complete(t, m, th.ID, c.reply)
		if a := m.activeAsks(th.ID); len(a) != c.cards {
			t.Errorf("%s: %d cards, want %d: %+v", c.name, len(a), c.cards, a)
		}
		msgs, _ := m.Messages(th.ID, 50)
		if last := msgs[len(msgs)-1]; last.Role != "claude" || last.Text != "" {
			t.Errorf("%s: last row %+v, want an empty reply", c.name, last)
		}
	}
}

// A session another session opened has its brief under the owner's role; the
// author says whose turn it is.
func TestTeammatesBriefIsNotTheOwnersTurn(t *testing.T) {
	m, _, _ := setup(t)
	lead, _ := m.Create("Lead", "life", "", "Run the batch.", "", "", nil)
	th, err := m.CreateBy("claude:thread:"+lead.ID, "Helper", "life", "", "Look at the branch.", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	complete(t, m, th.ID, "Nothing to rebase.\n\n[end]")
	if a := m.activeAsks(th.ID); len(a) != 0 {
		t.Fatalf("a working note on a teammate's brief is a card: %+v", a)
	}
}

// A background task's own turn has no message: an answer that comes in it is
// still the owner's, also with a teammate's message in between or steered in,
// and a session only teammates wrote to still keeps its working note.
func TestTaskTurnKeepsItsOwner(t *testing.T) {
	relay := func(m *Manager, id, run string, steered int) {
		if _, err := m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id, author, steered) VALUES (?,?,'system','relay','The branch is free.',?,'claude:thread:other',?)`, id, ts(time.Now()), run, steered); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name                 string
		own                  bool
		between, steer, held bool
		retried              bool
		cards                int
	}{
		{"the owner's", true, false, false, false, false, 2},
		{"the owner's, a relay in between", true, true, false, false, false, 2},
		{"the owner's, a relay steered in", true, false, true, false, false, 2},
		{"the owner's, a relay's turn held for the task", true, false, false, true, false, 2},
		{"the owner's, a relay's turn retried on a new process", true, false, false, false, true, 2},
		{"a teammate's", false, false, false, false, false, 1},
		{"a teammate's, a relay's turn held for the task", false, false, false, true, false, 1},
		{"a teammate's, a relay's turn retried on a new process", false, false, false, false, true, 1},
	} {
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "How many contacts are there?", "", "", nil)
		out := pendingOut(t, m, th.ID)
		if !c.own {
			hubOpened(m, th.ID)
		}
		appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Count"}]}
{"type":"result","subtype":"success","is_error":false,"result":"Say: Hey Alex, I'm counting them now.","total_cost_usd":0.30,"session_id":"sess-1"}
`)
		m.Poll()
		var run string
		m.db.QueryRow(`SELECT id FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&run)
		if c.between { // a relay's turn, answered, before the task is back
			relay(m, th.ID, run+"-t2", 0)
			m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id) VALUES (?,?,'claude','message','',?)`, th.ID, ts(time.Now()), run+"-t2")
			m.db.Exec(`UPDATE thread_runs SET turns=2 WHERE id=?`, run)
		}
		if c.steer { // a relay handed over while the task's turn runs
			relay(m, th.ID, run+"-t2", 1)
		}
		if c.held { // a relay's turn that ends quiet while the task still runs: its result is held
			relay(m, th.ID, run+"-t2", 0)
			m.db.Exec(`UPDATE thread_runs SET turns=2, busy=1 WHERE id=?`, run)
			appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"id":"m3","content":[{"type":"text","text":"[end]"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.35,"session_id":"sess-1"}
`)
			m.Poll()
			var held string
			if m.db.QueryRow(`SELECT held FROM thread_runs WHERE id=?`, run).Scan(&held); held == "" {
				t.Fatalf("%s: the relay's result was not held", c.name)
			}
		}
		if c.retried { // a relay's turn dies on a 529: the hub replays the relay alone on a new process
			relay(m, th.ID, run+"-t2", 0)
			m.db.Exec(`UPDATE thread_runs SET turns=2, busy=1 WHERE id=?`, run)
			appendOut(t, out, `{"type":"result","subtype":"error","is_error":true,"result":"API Error: 529 Overloaded.","total_cost_usd":0.31,"session_id":"sess-1"}
`)
			m.Poll()
			if next := pendingOut(t, m, th.ID); next == out {
				t.Fatalf("%s: no new process", c.name)
			} else {
				out = next
			}
		}
		appendOut(t, out, `{"type":"system","subtype":"task_notification","task_id":"b1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"Twelve contacts.\n\n[end]"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Twelve contacts.\n\n[end]","total_cost_usd":0.40,"session_id":"sess-1"}
`)
		m.Poll()
		if a := m.activeAsks(th.ID); len(a) != c.cards {
			t.Errorf("%s: %d cards, want %d: %+v", c.name, len(a), c.cards, a)
		}
	}
}

// With no task in it: a process the owner wrote to, or that runs a turn of
// theirs again, is theirs on every turn. A message that lands as a turn ends is
// answered in the next one, which a check-in may have opened.
func TestOwnerWroteToTheProcess(t *testing.T) {
	for _, c := range []struct {
		name, role, kind, text, author string
		cards                          int
	}{
		{"the owner's message", "owner", "message", "How many contacts?", "owner", 1},
		{"their message, author unknown", "owner", "message", "How many contacts?", "", 1},
		{"a silent turn run again", "system", "message", noAnswerTag + " Answer it now.", "", 1},
		{"a failed turn run again", "system", "message", restartTag + " Pick up.", "", 1},
		{"another session's brief", "owner", "message", "Look at the branch.", "claude:thread:other", 0},
		{"another note of the hub's", "system", "message", "The model changed.", "", 0},
	} {
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "Look at the branch.", "", "", nil)
		hubOpened(m, th.ID)
		var run string
		m.db.QueryRow(`SELECT id FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&run)
		// The line sits on the first turn; a check-in opened the one that ends.
		for _, q := range []struct{ role, kind, text, author, turn string }{
			{c.role, c.kind, c.text, c.author, run},
			{"system", "checkin", "[scheduled check-in]", "", run + "-t2"},
		} {
			if _, err := m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, author, run_id) VALUES (?,?,?,?,?,?,?)`, th.ID, ts(time.Now()), q.role, q.kind, q.text, q.author, q.turn); err != nil {
				t.Fatal(err)
			}
		}
		m.db.Exec(`UPDATE thread_runs SET turns=2 WHERE id=?`, run)
		complete(t, m, th.ID, "Twelve contacts.\n\n[end]")
		if a := m.activeAsks(th.ID); len(a) != c.cards {
			t.Errorf("%s: %d cards, want %d: %+v", c.name, len(a), c.cards, a)
		}
	}
	// Their message to an earlier process counts for a day, one to the process
	// still running for as long as it runs.
	for _, c := range []struct {
		age     time.Duration
		running bool
		cards   int
	}{{time.Hour, false, 1}, {25 * time.Hour, false, 0}, {25 * time.Hour, true, 1}} {
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "Look at the branch.", "", "", nil)
		hubOpened(m, th.ID)
		run := "earlier"
		if c.running {
			m.db.QueryRow(`SELECT id FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&run)
		}
		if _, err := m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, author, run_id) VALUES (?,?,'owner','message','How many contacts?','owner',?)`, th.ID, ts(time.Now().Add(-c.age)), run); err != nil {
			t.Fatal(err)
		}
		complete(t, m, th.ID, "Twelve contacts.\n\n[end]")
		if a := m.activeAsks(th.ID); len(a) != c.cards {
			t.Errorf("written %v ago, process still running %v: %d cards, want %d: %+v", c.age, c.running, len(a), c.cards, a)
		}
	}
	// The hub's restart note opens on the tag the rule looks for.
	{
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "Look at the branch.", "", "", nil)
		m.resumeNote(th.ID, "API Error: 529")
		if msgs, _ := m.Messages(th.ID, 50); !strings.HasPrefix(msgs[len(msgs)-1].Text, restartTag+" ") {
			t.Errorf("restart note: %q", msgs[len(msgs)-1].Text)
		}
	}
	// Nothing on record that opened the process: the note is a card.
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Look at the branch.", "", "", nil)
	m.db.Exec(`DELETE FROM thread_messages WHERE thread_id=?`, th.ID)
	complete(t, m, th.ID, "Twelve contacts.\n\n[end]")
	if a := m.activeAsks(th.ID); len(a) != 1 {
		t.Errorf("no opener: %d cards, want 1: %+v", len(a), a)
	}
}

// A key in a reply is on no card made from it.
func TestReplyCardRedactsKeys(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "What did the clinic send?", "", "", nil)
	key := "ghp_" + strings.Repeat("a1B2", 9)
	complete(t, m, th.ID, "The clinic sent "+key+" on Friday.\n\nThe key again: "+key)
	a := m.activeAsks(th.ID)
	if len(a) != 1 {
		t.Fatalf("%d cards, want 1", len(a))
	}
	if strings.Contains(a[0].Title+a[0].Said+a[0].Detail, key) {
		t.Fatalf("a key is on the card: %+v", a[0])
	}
}

// The summary the CLI prints after a compaction is a "user" line: never a step
// of the session's, never its reply.
func TestCompactionSummaryIsNoReply(t *testing.T) {
	const sum = compactionSummary + " that ran out of context. The summary below covers it."
	line := `{"type":"user","isSynthetic":true,"message":{"role":"user","content":[{"type":"text","text":"` + sum + `"}]}}`
	if evs := parseEvents(line); len(evs) != 0 {
		t.Fatalf("stored as a step: %+v", evs)
	}
	if evs := parseEvents(strings.Replace(line, `"type":"user"`, `"type":"assistant"`, 1)); len(evs) != 1 {
		t.Fatalf("a session's own text is a step: %+v", evs)
	}

	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "How many contacts?", "", "", nil)
	// One stored before the fix is out of every read.
	res, err := m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body) VALUES (?,'old',?,'text','',?)`, th.ID, ts(time.Now()), sum)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := res.LastInsertId()
	if evs, _ := m.Events(th.ID, 0, 0, 100); len(evs) != 0 {
		t.Fatalf("shown: %+v", evs)
	}
	if evs, _ := m.EventsByID(th.ID, []int64{old}); len(evs) != 0 {
		t.Fatalf("shown by id: %+v", evs)
	}
	m.db.Exec(`UPDATE thread_events SET run_id=(SELECT run_id FROM thread_messages WHERE thread_id=? LIMIT 1) WHERE id=?`, th.ID, old)
	steps, _ := m.Steps(th.ID)
	for _, s := range steps {
		if s.Steps != 0 {
			t.Fatalf("counted as a step: %+v", s)
		}
	}
	complete(t, m, th.ID, sum)
	for _, a := range m.activeAsks(th.ID) {
		if strings.Contains(a.Title+a.Detail+a.Said, "being continued") {
			t.Fatalf("the summary is a card: %+v", a)
		}
	}
	msgs, _ := m.Messages(th.ID, 50)
	for _, x := range msgs {
		if strings.HasPrefix(x.Text, compactionSummary) {
			t.Fatal("the summary is stored as a message")
		}
	}
	if note := msgs[len(msgs)-1]; !strings.HasPrefix(note.Text, noAnswerTag) {
		t.Fatalf("the unanswered message did not run again: %+v", note)
	}
}
