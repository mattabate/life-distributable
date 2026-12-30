package threads

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func inFile(t *testing.T, m *Manager, threadID string) string {
	var in string
	m.db.QueryRow(`SELECT in_file FROM thread_runs WHERE thread_id=? AND finished_at IS NULL`, threadID).Scan(&in)
	if in == "" {
		t.Fatal("no live run")
	}
	return in
}

func appendOut(t *testing.T, out, s string) {
	f, err := os.OpenFile(out, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(s)
	f.Close()
}

// A process whose tmux session vanished with no .done (the tmux server died:
// a reboot, kill-server) stayed "running" on the board forever. Once observed
// gone (one has-session a minute, only for a quiet run) a turn in flight is
// replayed like a 5xx, twice, then carded; an idle process just closes.
func TestGoneProcessRestartsTheTurnThenCards(t *testing.T) {
	m, n, cmds := setup(t)
	alive := true
	m.Run = func(name string, args ...string) ([]byte, error) {
		*cmds = append(*cmds, strings.Join(append([]string{name}, args...), " "))
		if len(args) > 0 && args[0] == "has-session" && !alive {
			return nil, os.ErrNotExist
		}
		return nil, nil
	}
	th, _ := m.Create("", "life", "", "Do a long thing.", "", "", nil)
	quiet := func() {
		m.db.Exec(`UPDATE thread_runs SET last_output=? WHERE thread_id=? AND finished_at IS NULL`, ts(time.Now().Add(-2*deadProbe)), th.ID)
	}
	probes := func() int {
		k := 0
		for _, c := range *cmds {
			if strings.Contains(c, "has-session") {
				k++
			}
		}
		return k
	}
	// A fresh run is not probed; a quiet one is, once a minute, and left alone
	// while it answers.
	m.Poll()
	if probes() != 0 {
		t.Fatalf("probed a fresh run: %v", *cmds)
	}
	quiet()
	m.Poll()
	m.Poll()
	if probes() != 1 {
		t.Fatalf("want one probe: %v", *cmds)
	}
	if th, _ := m.Get(th.ID); th.Status != "running" {
		t.Fatalf("a live run was settled: %+v", th)
	}
	alive = false
	for i := 1; i <= maxAutoRetries; i++ {
		quiet()
		m.probed = nil
		m.Poll()
		if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 0 || len(n.msgs) != 0 {
			t.Fatalf("attempt %d: asks=%v notes=%v", i, asks, n.msgs)
		}
		if th, _ := m.Get(th.ID); th.Status != "running" {
			t.Fatalf("attempt %d: %+v", i, th)
		}
		if b, _ := os.ReadFile(inFile(t, m, th.ID)); !strings.Contains(string(b), "Do a long thing.") {
			t.Fatalf("attempt %d: turn not replayed: %q", i, string(b))
		}
	}
	quiet()
	m.probed = nil
	m.Poll()
	asks, _ := m.ListAsks("active", th.ID, 10)
	if len(asks) != 1 || asks[0].Kind != "error" || !strings.Contains(asks[0].Detail, "process is gone") {
		t.Fatalf("%+v", asks)
	}
	if th, _ := m.Get(th.ID); th.Status != "needs_you" {
		t.Fatalf("%+v", th)
	}
}

// The real run command, through a shell: a claude that dies while feed still
// waits for its eof line leaves .done at once, with its own stderr, and the
// settle hands the orphaned feed its eof so it ends too (the marker had
// waited on feed, so the run sat until the hang kill).
func TestCrashedClaudeLeavesDoneWhileFeedWaits(t *testing.T) {
	m, _, cmds := setup(t)
	bin := t.TempDir()
	feed, claude := filepath.Join(bin, "feed"), filepath.Join(bin, "claude")
	os.WriteFile(feed, []byte("#!/bin/sh\nsleep 30\n"), 0o755)
	os.WriteFile(claude, []byte("#!/bin/sh\necho 'killed: out of memory' >&2\nexit 137\n"), 0o755)
	m.FeedBin, m.ClaudeBin = feed, claude
	th, _ := m.Create("", "life", "", "Hello.", "", "", nil)
	var launch string
	for _, c := range *cmds {
		if strings.HasPrefix(c, "tmux new-session") {
			launch = c[strings.Index(c, "i=0; "):]
		}
	}
	if launch == "" {
		t.Fatalf("no launch: %v", *cmds)
	}
	sh := exec.Command("/bin/sh", "-c", launch)
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	defer sh.Process.Kill()
	out := pendingOut(t, m, th.ID)
	deadline := time.Now().Add(5 * time.Second)
	for !fileExists(out + ".done") {
		if time.Now().After(deadline) {
			t.Fatal("no .done while feed is still running")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b, _ := os.ReadFile(out + ".err"); !strings.Contains(string(b), "out of memory") {
		t.Fatalf("stderr lost: %q", b)
	}
	m.Poll()
	if b, _ := os.ReadFile(strings.TrimSuffix(out, ".out") + ".in"); !strings.HasSuffix(string(b), eofSentinel+"\n") {
		t.Fatalf("the orphaned feed is not told to end: %q", b)
	}
}

// The idle half: a process waiting for its next message, gone: no error
// card, no retry, no relaunch; the run closes and the thread keeps the state
// its last reply left it in.
func TestGoneIdleProcessCloses(t *testing.T) {
	m, n, cmds := setup(t)
	m.Run = func(name string, args ...string) ([]byte, error) {
		*cmds = append(*cmds, strings.Join(append([]string{name}, args...), " "))
		if len(args) > 0 && args[0] == "has-session" {
			return nil, os.ErrNotExist
		}
		return nil, nil
	}
	th, _ := m.Create("", "life", "", "Hello.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":"Hi.","total_cost_usd":0.01,"session_id":"sess-1"}
`)
	m.Poll()
	m.db.Exec(`UPDATE thread_runs SET last_output=? WHERE thread_id=? AND finished_at IS NULL`, ts(time.Now().Add(-2*deadProbe)), th.ID)
	m.Poll()
	var live int
	m.db.QueryRow(`SELECT count(*) FROM thread_runs WHERE thread_id=? AND finished_at IS NULL`, th.ID).Scan(&live)
	asks, _ := m.ListAsks("active", th.ID, 10)
	th2, _ := m.Get(th.ID)
	launches := 0
	for _, c := range *cmds {
		if strings.Contains(c, "new-session") {
			launches++
		}
	}
	if live != 0 || len(asks) != 1 || asks[0].Kind != "read" || len(n.msgs) != 0 || th2.Status == "running" || launches != 1 {
		t.Fatalf("live=%d asks=%v notes=%v launches=%d %+v", live, asks, n.msgs, launches, th2)
	}
}

// What the clock sends (a fired step, a check-in) and a relay the hub sends
// never steer a turn in flight: they wait on the queue and open the next turn
// on the live process when this one ends, rather than sitting until the
// process is closed for idleness (life-distributable#56). A teammate's own
// relay reaches the session at once, like the owner's words, and the session
// sorts it.
func TestTheClockWaitsForTheTurnToEndATeammateDoesNot(t *testing.T) {
	m, _, cmds := setup(t)
	th, _ := m.Create("", "life", "", "Plan the trip.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	in := inFile(t, m, th.ID)
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"WebFetch","input":{"url":"https://example.com"}}]}}
`)
	m.Poll()
	if err := m.run(th.ID, "system", "checkin", "The booking step fired.", nil); err != nil {
		t.Fatal(err)
	}
	if err := m.run(th.ID, "system", "relay", "A post from the planning room.", nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := m.Messages(th.ID, 50)
	if b, _ := os.ReadFile(in); strings.Count(string(b), "\n") != 1 || len(msgs) != 3 || !msgs[1].Queued || !msgs[2].Queued {
		t.Fatalf("a fired step or a hub relay steered into the running turn: %s %+v", b, msgs)
	}
	// A teammate's relay goes in now, framed as theirs with the filing step;
	// the held ones stay held.
	if err := m.runRef(th.ID, "claude:thread:planner-1", "system", "relay", "The caterer answered, 80 seats.", nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	msgs, _ = m.Messages(th.ID, 50)
	if b, _ := os.ReadFile(in); strings.Count(string(b), "\n") != 2 || !strings.Contains(string(b), "The caterer answered") || !strings.Contains(string(b), "A teammate sent this while you are working") ||
		!strings.Contains(string(b), "lifectl todo add") || strings.Contains(string(b), "booking step") || strings.Contains(string(b), "planning room") || !msgs[1].Queued || !msgs[2].Queued || !msgs[3].Steered {
		t.Fatalf("relay not handed over at once, or a held message swept in with it: %s %+v", b, msgs)
	}
	// So do the owner's words, alone.
	if err := m.Send(th.ID, "also look at the coast"); err != nil {
		t.Fatal(err)
	}
	msgs, _ = m.Messages(th.ID, 50)
	if b, _ := os.ReadFile(in); strings.Count(string(b), "\n") != 3 || !strings.Contains(string(b), "The owner sent this while you are working") || strings.Contains(string(b), "booking step") || !msgs[1].Queued || !msgs[4].Steered {
		t.Fatalf("a held message swept in with the owner's: %s %+v", b, msgs)
	}
	appendOut(t, out, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"..."}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Two hotels fit.","total_cost_usd":0.05,"session_id":"sess-1"}
`)
	m.Poll()
	msgs, _ = m.Messages(th.ID, 50)
	b, _ := os.ReadFile(in)
	if strings.Count(string(b), "\n") != 4 || !strings.Contains(string(b), "The booking step fired.") || !strings.Contains(string(b), "A post from the planning room.") || len(*cmds) != 1 {
		t.Fatalf("held messages not delivered as the next turn: %s %v", b, *cmds)
	}
	for _, x := range msgs {
		if x.Kind == "checkin" && (x.Queued || x.Steered || x.RunID != msgs[0].RunID+"-t2") {
			t.Fatalf("%+v", x)
		}
	}
	if th, _ = m.Get(th.ID); th.Status != "running" {
		t.Fatalf("%+v", th)
	}
}

// A turn that ends with an open to-do is followed at once by one the hub
// opens on it. A waiting item wakes nothing, and an item left untouched is
// not woken for ever.
func TestAnOpenTodoOpensTheNextTurn(t *testing.T) {
	m, _, cmds := setup(t)
	th, _ := m.Create("", "life", "", "Fix the export.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	in := inFile(t, m, th.ID)
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
`)
	m.Poll()
	a, err := m.TodoAdd(th.ID, "Log every export.", "the owner")
	if err != nil {
		t.Fatal(err)
	}
	w, _ := m.TodoAdd(th.ID, "Check the import.", "the planner")
	if err := m.TodoSet(th.ID, w.ID, "waiting", ""); err == nil {
		t.Fatal("a wait with no reason was taken")
	}
	// A wait on the person's own next step is refused; one on the owner passes.
	for _, note := range []string{"the land", "build finishing", "my commit landing", "make check", "waiting on the land", "until tests pass"} {
		if err := m.TodoSet(th.ID, w.ID, "waiting", note); err == nil {
			t.Fatalf("a wait on %q was taken", note)
		}
	}
	if !selfWait("landing") || selfWait("land, held on the gate card") || selfWait("the owner's A/B/C pick") || selfWait("the import's backfill") ||
		selfWait("build on CI") || selfWait("push notification from the provider") || selfWait("commit review by a teammate") {
		t.Fatal("selfWait misreads a note")
	}
	if err := m.TodoSet(th.ID, w.ID, "waiting", "the planner's import"); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get(th.ID); len(got.Todos) != 2 || got.Todos[0].ID != a.ID || got.Todos[1].State != "waiting" {
		t.Fatalf("todos on the thread: %+v", got.Todos)
	}
	if all, _ := m.List(false); len(all) != 1 || len(all[0].Todos) != 2 || all[0].Todos[0].ID != a.ID {
		t.Fatalf("todos on the list: %+v", all)
	}
	result := func() {
		t.Helper()
		appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":"Done.","total_cost_usd":0.01,"session_id":"sess-1"}
`)
		m.Poll()
	}
	lines := func() (int, string) { b, _ := os.ReadFile(in); return strings.Count(string(b), "\n"), string(b) }
	result()
	n, b := lines()
	if n != 2 || !strings.Contains(b, "The hub, not the owner") || strings.Count(b, "Log every export. (from the owner)") != 1 || len(*cmds) != 1 {
		t.Fatalf("the open to-do did not open the next turn: %d %s", n, b)
	}
	if th, _ = m.Get(th.ID); th.Status != "running" {
		t.Fatalf("%+v", th)
	}
	// Left untouched: one more wake, then it rests on the list.
	result()
	result()
	if n, _ = lines(); n != 1+todoWakeMax {
		t.Fatalf("an untouched to-do was woken %d times, want %d", n-1, todoWakeMax)
	}
	// Setting a spent item to the state it is in gives it no wakes back.
	if err := m.TodoSet(th.ID, a.ID, "open", ""); err != nil || m.todoWake(th.ID) {
		t.Fatalf("an open item set open again woke a turn: %v", err)
	}
	// A new item beside the spent one wakes the session again.
	if _, err := m.TodoAdd(th.ID, "Rename the column.", ""); err != nil {
		t.Fatal(err)
	}
	if !m.todoWake(th.ID) {
		t.Fatal("a new item beside a spent one woke nothing")
	}
	if err := m.TodoSet(th.ID, a.ID, "done", "logged"); err != nil {
		t.Fatal(err)
	}
	open, _ := m.Todos(th.ID, false)
	for _, x := range open {
		if x.State == "open" {
			m.TodoSet(th.ID, x.ID, "dropped", "not needed")
		}
	}
	if blk := m.todoBlock(th.ID); !strings.Contains(blk, "WAITING on the planner's import") || strings.Contains(blk, "Log every") {
		t.Fatalf("block: %q", blk)
	}
	if m.todoWake(th.ID) {
		t.Fatal("a waiting item alone woke a turn")
	}
	// A close with no note keeps what the item waited on.
	if err := m.TodoSet(th.ID, w.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if all, _ := m.Todos(th.ID, true); len(all) < 2 || all[1].ID != w.ID || all[1].Note != "the planner's import" || all[1].AskedBy != "the planner" {
		t.Fatalf("closed: %+v", all)
	}
	// A session that files an item each turn is not opened for ever.
	for i := 0; i < todoWakeRun+2; i++ {
		m.TodoAdd(th.ID, "One more.", "")
		m.todoWake(th.ID)
	}
	var woke int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE thread_id=? AND kind='todo'`, th.ID).Scan(&woke)
	if woke != todoWakeRun {
		t.Fatalf("%d turns in a row opened on the list, want %d", woke, todoWakeRun)
	}
	if err := m.TodoSet(th.ID, 99999, "done", ""); err != ErrNoTodo {
		t.Fatalf("unknown item: %v", err)
	}
	other, _ := m.Create("", "life", "", "Another chat.", "", "", nil)
	if err := m.TodoSet(other.ID, w.ID, "done", ""); err != ErrNoTodo {
		t.Fatalf("another thread's item: %v", err)
	}
}

// A turn that failed is not opened again on the list: the same failure would
// only fail twice more.
func TestAFailedTurnIsNotReopenedOnTheList(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Fix the export.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	in := inFile(t, m, th.ID)
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
`)
	m.Poll()
	if a, err := m.TodoAdd(th.ID, "Log every export.", "Owner"); err != nil || a.AskedBy != "owner" {
		t.Fatalf("%+v %v", a, err)
	}
	appendOut(t, out, `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Invalid API key","total_cost_usd":0,"session_id":"sess-1"}
`)
	m.Poll()
	if b, _ := os.ReadFile(in); strings.Contains(string(b), "The hub, not the owner") {
		t.Fatalf("a failed turn was opened again on the list: %s", b)
	}
}

// A failed save of the batch's offset (or a crash before it) made the next
// Poll re-read lines whose effects had landed: the reply row, the read card,
// its tool events and the thread's tokens twice (life-distributable#62). The
// offset is saved with each settled turn, so a re-read starts past it.
func TestFailedOffsetSaveReplaysNoTurn(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Look it up.", "", "", nil)
	appendOut(t, pendingOut(t, m, th.ID), `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls","description":"List files"}}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Found it.","total_cost_usd":0.02,"session_id":"sess-1","usage":{"output_tokens":50}}
`)
	// Only the batch's closing save writes bg_tasks: make it fail, once.
	if _, err := m.db.Exec(`CREATE TRIGGER fail_save BEFORE UPDATE OF bg_tasks ON thread_runs BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
	m.Poll()
	m.db.Exec(`DROP TRIGGER fail_save`)
	m.Poll()
	var replies, reads, uses, tokOut int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE thread_id=? AND role='claude'`, th.ID).Scan(&replies)
	m.db.QueryRow(`SELECT COUNT(*) FROM items WHERE src='ask' AND thread_id=? AND kind='read'`, th.ID).Scan(&reads)
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_events WHERE thread_id=? AND kind='tool_use'`, th.ID).Scan(&uses)
	m.db.QueryRow(`SELECT tok_out FROM threads WHERE id=?`, th.ID).Scan(&tokOut)
	if replies != 1 || reads != 1 || uses != 1 || tokOut != 50 {
		t.Fatalf("replayed: replies=%d read cards=%d tool_use events=%d tok_out=%d", replies, reads, uses, tokOut)
	}
}

// The owner can message a working session: the message is written to claude's
// stdin at once (steered into the running turn); between turns the same
// process serves the next turn; tool calls streamed by claude land in events
// with plain-English summaries while the run is still going.
func TestSteerAndTurns(t *testing.T) {
	t.Setenv("HOME", "/Users/owner") // shortPath makes ~/life paths repo-relative
	m, _, cmds := setup(t)
	m.FeedBin = "/opt/bin/lifectl"
	th, _ := m.Create("", "life", "", "Do a long thing.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	in := inFile(t, m, th.ID)
	if c := (*cmds)[0]; !strings.Contains(c, "'/opt/bin/lifectl' feed '"+in+"' | { LIFE_THREAD_ID=") || !strings.Contains(c, "'--input-format' 'stream-json'") {
		t.Fatal(c)
	}
	// the opening prompt is the first stdin line
	if b, _ := os.ReadFile(in); !strings.HasPrefix(string(b), `{"message":{"content":"`) || !strings.Contains(string(b), "Do a long thing.") || strings.Count(string(b), "\n") != 1 {
		t.Fatal(string(b))
	}
	// claude streams: init, a thinking block, a tool call (with description), its result
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"Let me look at the goals first."},{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"lifectl goals","description":"List Alex's goals"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"make-more-money  active\n"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"Read","input":{"file_path":"/Users/owner/life/DESIGN.md"}}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Work`)
	m.Poll()
	evs, _ := m.Events(th.ID, 0, 0, 100)
	if len(evs) != 4 || evs[0].Kind != "thinking" || evs[1].Title != "Bash · lifectl goals" || evs[1].Summary != "List Alex's goals" || evs[2].Kind != "tool_result" || evs[3].Summary != "Read DESIGN.md" {
		t.Fatalf("%+v", evs)
	}
	if th, _ = m.Get(th.ID); th.Status != "running" || th.ClaudeSessionID != "sess-1" {
		t.Fatalf("%+v", th)
	}
	// The owner sends two messages while it works: handed to stdin immediately,
	// marked steered, same turn, no new process.
	if err := m.Send(th.ID, "also check Robinhood"); err != nil {
		t.Fatal(err)
	}
	if err := m.Send(th.ID, "and the bank"); err != nil {
		t.Fatal(err)
	}
	msgs, _ := m.Messages(th.ID, 50)
	if len(msgs) != 3 || !msgs[1].Steered || !msgs[2].Steered || msgs[1].Queued || msgs[1].RunID != msgs[0].RunID || len(*cmds) != 1 {
		t.Fatalf("%+v %v", msgs, *cmds)
	}
	b, _ := os.ReadFile(in)
	if strings.Count(string(b), "\n") != 3 || !strings.Contains(string(b), "while you are working on the current turn") || !strings.Contains(string(b), "and the bank") {
		t.Fatal(string(b))
	}
	// claude saw them at a tool boundary, then finished the turn.
	appendOut(t, out, `ing on it."}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu2","content":"..."}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Checked all three.","total_cost_usd":0.05,"session_id":"sess-1"}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	msgs, _ = m.Messages(th.ID, 50)
	// There is no white cell: the reply's words are a read card
	// linked to an empty `read` row, and a read card on the board is a thread
	// the owner owes a look — needs_you, like any other card.
	if th.Status != "needs_you" || th.CostUSD != 0.05 || len(msgs) != 4 || msgs[3].Text != "" || msgs[3].Kind != "read" || msgs[3].RunID != msgs[0].RunID {
		t.Fatalf("%+v %+v", th, msgs)
	}
	if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 1 || asks[0].Title != "Checked all three" || asks[0].Kind != "read" || asks[0].MessageID != msgs[3].ID {
		t.Fatalf("reply text is not the read card: %+v", asks)
	}
	if evs, _ = m.Events(th.ID, 0, 0, 100); len(evs) != 6 || evs[4].Kind != "text" { // interim text kept; final reply not duplicated
		t.Fatalf("%+v", evs)
	}
	// Process is alive and idle: the next message is the next turn on it
	// (no --resume launch), with its own turn id.
	if err := m.Send(th.ID, "now the summary"); err != nil {
		t.Fatal(err)
	}
	th, _ = m.Get(th.ID)
	msgs, _ = m.Messages(th.ID, 50)
	if th.Status != "running" || len(*cmds) != 1 || msgs[4].Steered || msgs[4].RunID != msgs[0].RunID+"-t2" {
		t.Fatalf("%+v %+v %v", th, msgs[4], *cmds)
	}
	appendOut(t, out, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu3","name":"Grep","input":{"pattern":"steer","path":"/Users/owner/life/hub"}}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Summary: fine.","total_cost_usd":0.08,"session_id":"sess-1"}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	msgs, _ = m.Messages(th.ID, 50)
	evs, _ = m.Events(th.ID, 0, 0, 100)
	if th.Status != "needs_you" || th.CostUSD < 0.079 || th.CostUSD > 0.081 || msgs[5].RunID != msgs[0].RunID+"-t2" || evs[6].RunID != msgs[0].RunID+"-t2" || evs[6].Summary != `Search for "steer" in hub` {
		t.Fatalf("%+v %+v %+v", th, msgs[5], evs[6])
	}
	// Idle long enough → EOF sentinel, then the process exits quietly.
	m.db.Exec(`UPDATE thread_runs SET last_output=? WHERE thread_id=?`, ts(time.Now().Add(-idleTTL-time.Minute)), th.ID)
	m.Poll()
	if b, _ = os.ReadFile(in); !strings.HasSuffix(string(b), eofSentinel+"\n") {
		t.Fatal(string(b))
	}
	// A message arriving while it winds down starts a fresh process (--resume).
	if err := m.Send(th.ID, "one more"); err != nil {
		t.Fatal(err)
	}
	if len(*cmds) != 2 || !strings.Contains((*cmds)[1], "'--resume' 'sess-1'") {
		t.Fatal(*cmds)
	}
	os.WriteFile(out+".done", nil, 0o644)
	m.Poll()
	var finished, live int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_runs WHERE thread_id=? AND finished_at IS NOT NULL`, th.ID).Scan(&finished)
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_runs WHERE thread_id=? AND finished_at IS NULL`, th.ID).Scan(&live)
	msgs, _ = m.Messages(th.ID, 50)
	if finished != 1 || live != 1 || len(msgs) != 7 || msgs[6].Kind != "message" { // no error for a clean exit
		t.Fatalf("%d %d %+v", finished, live, msgs)
	}
	if th, _ = m.Get(th.ID); th.Status != "running" {
		t.Fatal(th.Status)
	}
	// prompt file of the new process carries the owner's message but no preamble
	pb, _ := os.ReadFile(promptFile(t, m, th.ID))
	if !strings.Contains(string(pb), "one more") || strings.Contains(string(pb), "How to work") {
		t.Fatal(string(pb))
	}
}

// A message handed over after the turn's last tool boundary was not seen by
// that turn: claude starts another turn on it, and the hub waits for that
// result (status stays running) instead of settling.
// A resumed thread grows forever unless the CLI is told to compact it: the
// window rides on the run's own env so the owner's interactive sessions
// are untouched. 0 leaves the CLI's default alone.
func TestAutoCompactWindowOnRunEnv(t *testing.T) {
	m, _, cmds := setup(t)
	if _, err := m.Create("", "life", "", "No window set.", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if c := (*cmds)[0]; strings.Contains(c, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") {
		t.Fatalf("unset window should add nothing: %s", c)
	}
	m.AutoCompactWindow = 200000
	if _, err := m.Create("", "life", "", "Window set.", "", "", nil); err != nil {
		t.Fatal(err)
	}
	c := (*cmds)[len(*cmds)-1]
	if !strings.Contains(c, "LIFE_RUN_ID='") || !strings.Contains(c, " CLAUDE_CODE_AUTO_COMPACT_WINDOW=200000 ") {
		t.Fatalf("window missing from run env: %s", c)
	}
	// it must sit in the env prefix, ahead of the binary — not among its flags
	if strings.Index(c, "CLAUDE_CODE_AUTO_COMPACT_WINDOW") > strings.Index(c, "'-p'") {
		t.Fatalf("window is not in the env prefix: %s", c)
	}
}

// The CLI prunes a transcript 30 days after its last write; `--resume` on it
// fails every retry. A missing transcript starts lean instead; a present one
// still resumes.
func TestPrunedTranscriptStartsLean(t *testing.T) {
	m, _, cmds := setup(t)
	th, _ := m.Create("", "life", "", "Do a thing.", "", "", nil)
	complete(t, m, th.ID, "[end]")
	m.Transcripts = t.TempDir()
	if err := m.Send(th.ID, "keep going"); err != nil {
		t.Fatal(err)
	}
	if c := (*cmds)[len(*cmds)-1]; strings.Contains(c, "'--resume'") {
		t.Fatalf("pruned transcript resumed: %s", c)
	}
	complete(t, m, th.ID, "[end]")
	os.MkdirAll(filepath.Join(m.Transcripts, "-proj"), 0o755)
	os.WriteFile(filepath.Join(m.Transcripts, "-proj", "sess-123.jsonl"), nil, 0o644)
	if err := m.Send(th.ID, "and now?"); err != nil {
		t.Fatal(err)
	}
	if c := (*cmds)[len(*cmds)-1]; !strings.Contains(c, "'--resume' 'sess-123'") {
		t.Fatalf("present transcript not resumed: %s", c)
	}
}

// A turn on the owner's message that ends with no words and no card answered
// nothing: it runs once more on the live process, told so; a second silent
// end is a red "No answer" card. A turn that touched a card answered.
func TestSilentTurnRerunsOnceThenCards(t *testing.T) {
	m, _, cmds := setup(t)
	th, _ := m.Create("", "life", "", "Why did the build fail?", "", "", nil)
	out, in := pendingOut(t, m, th.ID), inFile(t, m, th.ID)
	silent := `{"type":"result","subtype":"success","is_error":false,"result":"","total_cost_usd":0.02,"session_id":"s"}` + "\n"
	appendOut(t, out, silent)
	m.Poll()
	msgs, _ := m.Messages(th.ID, 50)
	note := msgs[len(msgs)-1]
	if th, _ = m.Get(th.ID); th.Status != "running" || note.Role != "system" || !strings.HasPrefix(note.Text, noAnswerTag) || note.Queued || note.RunID != msgs[0].RunID+"-t2" || len(*cmds) != 1 {
		t.Fatalf("not re-run on the live process: %s %+v", th.Status, msgs)
	}
	if b, _ := os.ReadFile(in); !strings.Contains(string(b), "Why did the build fail?") || strings.Count(string(b), "\n") != 2 {
		t.Fatalf("re-run not on stdin: %s", b)
	}
	if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 0 {
		t.Fatalf("first silent end raised a card: %+v", asks)
	}
	appendOut(t, out, silent)
	m.Poll()
	asks, _ := m.ListAsks("active", th.ID, 10)
	if th, _ = m.Get(th.ID); th.Status != "needs_you" || len(asks) != 1 || asks[0].Kind != "error" || asks[0].Title != "No answer" {
		t.Fatalf("second silent end: %s %+v", th.Status, asks)
	}
	if msgs, _ = m.Messages(th.ID, 50); msgs[len(msgs)-1].Kind != "error" {
		t.Fatalf("%+v", msgs[len(msgs)-1])
	}
	// They answer; the session closes the card and ends quietly: that is an answer.
	m.ResolveAsk(asks[0].ID, "done", "owner", "")
	if err := m.Send(th.ID, "ok thanks"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	m.db.Exec(`INSERT INTO item_events (item_id, ts, actor, from_state, to_state, note) VALUES (?,?,?,?,?,?)`, asks[0].ID, ts(time.Now()), "claude:thread:"+th.ID, "done", "done", "noted")
	appendOut(t, out, silent)
	m.Poll()
	if msgs, _ = m.Messages(th.ID, 50); msgs[len(msgs)-1].Role != "claude" {
		t.Fatalf("a turn that touched a card was re-run: %+v", msgs[len(msgs)-1])
	}
}

// A quiet [end] is an answer to a command, not to a question: the owner's
// question that ended on [end] with nothing touched or handed on re-runs
// once; a second [end] judged no answer owed, so no card.
func TestEndAfterQuestionRerunsOnce(t *testing.T) {
	end := `{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.02,"session_id":"s"}` + "\n"
	m, _, _ := setup(t)
	cmd, _ := m.Create("", "life", "", "Archive the old drafts.", "", "", nil)
	appendOut(t, pendingOut(t, m, cmd.ID), end)
	m.Poll()
	if msgs, _ := m.Messages(cmd.ID, 50); msgs[len(msgs)-1].Role != "claude" {
		t.Fatalf("a command done quietly was re-run: %+v", msgs[len(msgs)-1])
	}

	th, _ := m.Create("", "life", "", "Where does the migration stand?", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, end)
	m.Poll()
	msgs, _ := m.Messages(th.ID, 50)
	if note := msgs[len(msgs)-1]; note.Role != "system" || !strings.HasPrefix(note.Text, noAnswerTag) {
		t.Fatalf("question ended on [end] not re-run: %+v", msgs)
	}
	appendOut(t, out, end)
	m.Poll()
	if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 0 {
		t.Fatalf("a second [end] raised a card: %+v", asks)
	}
	if msgs, _ = m.Messages(th.ID, 50); msgs[len(msgs)-1].Role != "claude" {
		t.Fatalf("re-ran twice: %+v", msgs[len(msgs)-1])
	}

	// Handed on (a relay or a wake): that answered.
	h, _ := m.Create("", "life", "", "Can the other session fix the row?", "", "", nil)
	hout := pendingOut(t, m, h.ID)
	time.Sleep(5 * time.Millisecond)
	if _, err := m.db.Exec(`INSERT INTO prompts (id, created_at, author, target, text) VALUES ('p-x',?,?,'other','fix the row')`, ts(time.Now()), "claude:thread:"+h.ID); err != nil {
		t.Fatal(err)
	}
	appendOut(t, hout, end)
	m.Poll()
	if msgs, _ := m.Messages(h.ID, 50); msgs[len(msgs)-1].Role != "claude" {
		t.Fatalf("a hand-off was re-run: %+v", msgs[len(msgs)-1])
	}
}

func TestLateMessageStartsNextTurn(t *testing.T) {
	m, _, cmds := setup(t)
	th, _ := m.Create("", "life", "", "Do a thing.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"a b"}]}}
`)
	m.Poll()
	time.Sleep(5 * time.Millisecond)
	if err := m.Send(th.ID, "late"); err != nil {
		t.Fatal(err)
	}
	appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.02,"session_id":"s"}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	msgs, _ := m.Messages(th.ID, 50)
	if th.Status != "running" || len(msgs) != 3 || msgs[1].RunID != msgs[0].RunID+"-t2" || !msgs[1].Steered || msgs[2].RunID != msgs[0].RunID {
		t.Fatalf("%+v %+v", th, msgs)
	}
	// Nothing more comes for a while after the result: the message was in
	// fact folded into that turn → settle.
	m.db.Exec(`UPDATE thread_runs SET last_output=? WHERE thread_id=?`, ts(time.Now().Add(-stuckTTL-time.Minute)), th.ID)
	m.Poll()
	if th, _ = m.Get(th.ID); th.Status != "done" || len(*cmds) != 1 {
		t.Fatalf("%+v", th)
	}
	// Bash without a description gets a Haiku summary, filled in async.
	evs, _ := m.Events(th.ID, 0, 0, 10)
	if evs[0].Summary != "" {
		t.Fatal(evs[0].Summary)
	}
	m.Describe = func(dir, prompt string) (string, error) { return "List the files here.\n", nil }
	m.describeAsync(evs[0].ID, th.ID, "ls")
	if evs, _ = m.EventsByID(th.ID, []int64{evs[0].ID}); evs[0].Summary != "List the files here" {
		t.Fatalf("%+v", evs)
	}
}

// A late message claude does NOT fold in but opens the next turn on loses its
// steered stamp at that turn's init: it is the turn's starter, and the phone
// would draw "steered in mid-turn" under a message with its own step block.
// A message steered into the turn already underway
// keeps the stamp.
func TestLateMessageOpeningNextTurnIsNotSteered(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Do a thing.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"a b"}]}}
`)
	m.Poll()
	time.Sleep(5 * time.Millisecond)
	if err := m.Send(th.ID, "late"); err != nil {
		t.Fatal(err)
	}
	appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.02,"session_id":"s"}
`)
	m.Poll()
	if msgs, _ := m.Messages(th.ID, 50); len(msgs) != 3 || !msgs[1].Steered || msgs[1].RunID != msgs[0].RunID+"-t2" {
		t.Fatalf("before init: %+v", msgs)
	}
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"pwd"}}]}}
`)
	m.Poll()
	time.Sleep(5 * time.Millisecond)
	if err := m.Send(th.ID, "and this too"); err != nil { // steered into turn 2, mid-way
		t.Fatal(err)
	}
	msgs, _ := m.Messages(th.ID, 50)
	if len(msgs) != 4 || msgs[1].Steered || msgs[1].RunID != msgs[0].RunID+"-t2" || !msgs[3].Steered || msgs[3].RunID != msgs[0].RunID+"-t2" {
		t.Fatalf("after init: %+v", msgs)
	}
}

// The turn's clock is its newest tool call: it moves when the count moves and
// stands still through thinking and text. Before the first call it is the
// turn's start, so the line is never bare.
func TestTurnAtIsTheNewestToolCall(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Do a thing.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"s"}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	if th.Status != "running" || th.TurnTools != 0 || th.TurnAt == nil {
		t.Fatalf("before the first call: %+v", th)
	}
	// A helper's output moves the run's last output, never the turn's start.
	start := *th.TurnAt
	m.db.Exec(`UPDATE thread_runs SET last_output=? WHERE thread_id=?`, ts(time.Now().Add(time.Minute)), th.ID)
	if th, _ = m.Get(th.ID); th.TurnAt == nil || !th.TurnAt.Equal(start) {
		t.Fatalf("output moved the turn's start: %v, want %v", th.TurnAt, start)
	}
	time.Sleep(5 * time.Millisecond)
	appendOut(t, out, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls"}}]}}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	evs, _ := m.Events(th.ID, 0, 0, 50)
	call := evs[len(evs)-1]
	if th.TurnTools != 1 || th.TurnAt == nil || !th.TurnAt.Equal(call.TS) || call.Kind != "tool_use" {
		t.Fatalf("after the call: turn_at %v, call %v (%s): %+v", th.TurnAt, call.TS, call.Kind, th)
	}
	time.Sleep(5 * time.Millisecond)
	appendOut(t, out, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"a b"}]}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"still at it"}]}}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	if th.TurnTools != 1 || th.TurnAt == nil || !th.TurnAt.Equal(call.TS) {
		t.Fatalf("thinking moved the clock: turn_at %v, want %v", th.TurnAt, call.TS)
	}
}

// A turn claude opens on its own after its reply landed (a background task
// returning) is a turn of its own: its steps and any message steered into it
// carry a new turn id, and the thread reports that turn's calls, clock and
// dollars. Under the answered id the chat drew a finished block and a bare
// "working…" for as long as the new turn ran.
func TestUnpromptedTurnGetsItsOwnID(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Do a thing.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"a b"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.02,"session_id":"s"}
`)
	m.Poll()
	if th, _ = m.Get(th.ID); th.Status == "running" || th.TurnTools != 0 || th.TurnAt != nil {
		t.Fatalf("settled: %+v", th)
	}
	msgs, _ := m.Messages(th.ID, 50)
	first := msgs[0].RunID
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"s"}
{"type":"assistant","message":{"id":"m9","model":"claude-opus-5","usage":{"input_tokens":1000,"output_tokens":500},"content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"pwd"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu2","content":"/x"}]}}
{"type":"assistant","message":{"id":"m10","model":"claude-opus-5","content":[{"type":"tool_use","id":"tu3","name":"Bash","input":{"command":"date"}}]}}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	if th.Status != "running" || th.TurnTools != 2 || th.TurnAt == nil || th.TurnCostUSD <= 0 {
		t.Fatalf("the new turn's facts: %+v", th)
	}
	evs, _ := m.Events(th.ID, 0, 0, 50)
	if last := evs[len(evs)-1]; last.RunID != first+"-t2" {
		t.Fatalf("new steps under %q, want %q", last.RunID, first+"-t2")
	}
	if err := m.Send(th.ID, "and this"); err != nil {
		t.Fatal(err)
	}
	if msgs, _ = m.Messages(th.ID, 50); msgs[len(msgs)-1].RunID != first+"-t2" || !msgs[len(msgs)-1].Steered {
		t.Fatalf("steered into the new turn: %+v", msgs[len(msgs)-1])
	}
	if l, _ := m.List(false); len(l) != 1 || l[0].TurnTools != 2 {
		t.Fatalf("list: %+v", l)
	}
}

// A turn that ends while a background task is pending is a progress line,
// not the reply. The CLI re-enters a turn when the task notifies; every result until
// the last one folds into the run block, and the reply carries the whole
// span's cost and tokens.
func TestBackgroundTaskTurnsFoldIntoOneReply(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Build it and walk it.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	// A background Bash, then the completion ends on prose → result #1 with
	// the task still pending.
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"id":"m1","model":"claude-opus-5","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"make app-ui","description":"Walk the phone chat","run_in_background":true}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Walk the phone chat"}]}
{"type":"system","subtype":"task_started","task_id":"b1"}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"started in background"}]}}
{"type":"assistant","message":{"id":"m2","model":"claude-opus-5","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"text","text":"Phone walk is building in the Simulator now."}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Phone walk is building in the Simulator now.","total_cost_usd":0.50,"session_id":"sess-1","usage":{"input_tokens":20,"output_tokens":10}}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	msgs, _ := m.Messages(th.ID, 50)
	if th.Status != "running" || len(msgs) != 1 {
		t.Fatalf("folded result became a reply: %+v %+v", th, msgs)
	}
	var held string
	m.db.QueryRow(`SELECT held FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&held)
	if !strings.Contains(held, "Simulator now") {
		t.Fatal(held)
	}
	// The pending task is on the thread while the turn runs (turn_tasks).
	if k := th.TurnTasks; len(k) != 1 || k[0].StartedAt == nil || (TurnTask{ID: k[0].ID, Type: k[0].Type, Description: k[0].Description}) != (TurnTask{ID: "b1", Type: "local_bash", Description: "Walk the phone chat"}) {
		t.Fatalf("turn tasks %+v", th.TurnTasks)
	}
	// The task notifies, the CLI re-enters, another wait, another prose
	// ending → result #2, still pending.
	appendOut(t, out, `{"type":"system","subtype":"task_updated","task_id":"b1"}
{"type":"system","subtype":"task_notification","task_id":"b1"}
{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"id":"m3","model":"claude-opus-5","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"make app-ui","description":"Re-walk","run_in_background":true}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b2","task_type":"local_bash","description":"Re-walk"}]}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu2","content":"started in background"}]}}
{"type":"assistant","message":{"id":"m4","model":"claude-opus-5","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"text","text":"Re-walking after the edit."}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Re-walking after the edit.","total_cost_usd":0.80,"session_id":"sess-1","usage":{"input_tokens":20,"output_tokens":10}}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	if msgs, _ = m.Messages(th.ID, 50); th.Status != "running" || len(msgs) != 1 {
		t.Fatalf("second folded result became a reply: %+v %+v", th, msgs)
	}
	if len(th.TurnTasks) != 0 {
		t.Fatalf("an emptied task list still shows %+v", th.TurnTasks)
	}
	// The last task notifies, the CLI re-enters with nothing pending, and
	// the turn ends for real: ONE reply, the whole span's cost and tokens.
	appendOut(t, out, `{"type":"system","subtype":"task_notification","task_id":"b2"}
{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"id":"m5","model":"claude-opus-5","usage":{"input_tokens":10,"output_tokens":5},"content":[{"type":"text","text":"Did: walked both surfaces."}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Did: walked both surfaces.","total_cost_usd":1.00,"session_id":"sess-1","usage":{"input_tokens":20,"output_tokens":10}}
`)
	m.Poll()
	th, _ = m.Get(th.ID)
	msgs, _ = m.Messages(th.ID, 50)
	if th.Status != "needs_you" || len(msgs) != 2 || msgs[1].Text != "" || msgs[1].Kind != "read" || msgs[1].CostUSD < 0.999 || msgs[1].CostUSD > 1.001 || msgs[1].In != 60 || msgs[1].Out != 30 {
		t.Fatalf("%+v %+v", th, msgs)
	}
	if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 1 || asks[0].Title != "Walked both surfaces" || asks[0].MessageID != msgs[1].ID {
		t.Fatalf("the span's reply is one read card, label stripped: %+v", asks)
	}
	if th.CostUSD < 0.999 || th.CostUSD > 1.001 {
		t.Fatalf("thread cost %v", th.CostUSD)
	}
	m.db.QueryRow(`SELECT held FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&held)
	if held != "" {
		t.Fatal(held)
	}
	// The progress lines are fold text, the reply is not duplicated there.
	evs, _ := m.Events(th.ID, 0, 0, 100)
	var texts []string
	for _, e := range evs {
		if e.Kind == "text" {
			texts = append(texts, e.Body)
		}
	}
	if len(texts) != 2 || texts[0] != "Phone walk is building in the Simulator now." || texts[1] != "Re-walking after the edit." {
		t.Fatalf("%q", texts)
	}
}

// A held result released by the owner's next message is the reply of the turn
// it ENDED, not of the turn their message opens. The turn had ended on a
// background build; the message came in with the run idle, opened turn 2, and
// the held reply was stamped turn 2 too — so it and its read card drew under
// that message, below every tool call turn 2 went on to make. Both surfaces key
// blocks by run_id, so the stamp is the whole fix. The same for a held row
// written before the stamp existed (the fallback in heldTurn), and for rows
// already in the DB (backfillHeldReplyTurn).
func TestHeldResultReleasedByAMessageEndsItsOwnTurn(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		m, _, _ := setup(t)
		th, _ := m.Create("", "life", "", "Ship it.", "", "", nil)
		out := pendingOut(t, m, th.ID)
		appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"make ship","run_in_background":true}}]}}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Ship"}]}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"started"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"The build you approved is running.","total_cost_usd":0.50,"session_id":"sess-1"}
`)
		m.Poll()
		msgs, _ := m.Messages(th.ID, 50)
		if len(msgs) != 1 {
			t.Fatalf("held result became a reply: %+v", msgs)
		}
		base := msgs[0].RunID
		if legacy {
			var held string
			m.db.QueryRow(`SELECT held FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&held)
			held = strings.Replace(held, `,"turn":"`+base+`"`, "", 1)
			if strings.Contains(held, `"turn"`) {
				t.Fatalf("legacy held row still names its turn: %s", held)
			}
			m.db.Exec(`UPDATE thread_runs SET held=? WHERE thread_id=?`, held, th.ID)
		}
		// The build runs quietly; the stuck rule has marked the run idle by
		// the time the message arrives, so it opens turn 2.
		m.db.Exec(`UPDATE thread_runs SET busy=0 WHERE thread_id=?`, th.ID)
		time.Sleep(5 * time.Millisecond)
		if err := m.Send(th.ID, "I approve, but I don't think that's the case."); err != nil {
			t.Fatal(err)
		}
		appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu2","name":"Read","input":{"file_path":"/tmp/x.png"}}]}}
`)
		m.Poll()
		msgs, _ = m.Messages(th.ID, 50)
		if len(msgs) != 3 || msgs[1].Role != "owner" || msgs[2].Role != "claude" || msgs[2].Kind != "read" {
			t.Fatalf("legacy=%v: %+v", legacy, msgs)
		}
		if msgs[2].RunID != base || msgs[1].RunID != base+"-t2" {
			t.Fatalf("legacy=%v: the held reply is turn 1's, the message opens turn 2: reply %q, message %q", legacy, msgs[2].RunID, msgs[1].RunID)
		}
		// Turn 2's steps count under the OWNER's message, not the reply's block; the
		// read card sits on the reply (message_id), so both surfaces draw
		// turn 1's tool calls, the card, then turn 2's.
		steps, _ := m.Steps(th.ID)
		if len(steps) != 2 || steps[0].MessageID != msgs[0].ID || steps[0].Tools != 1 || steps[1].MessageID != msgs[1].ID || steps[1].Tools != 1 {
			t.Fatalf("legacy=%v: %+v", legacy, steps)
		}
		if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 1 || asks[0].MessageID != msgs[2].ID {
			t.Fatalf("legacy=%v: %+v", legacy, asks)
		}
	}
	// Rows already written the wrong way round: the constructor's repair
	// moves each reply back one turn, chained turns included.
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Ship it.", "", "", nil)
	var run string
	m.db.QueryRow(`SELECT id FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&run)
	at := func(s int) string { return ts(time.Now().Add(time.Duration(s) * time.Second)) }
	m.db.Exec(`UPDATE thread_messages SET run_id=?, ts=? WHERE thread_id=?`, run, at(0), th.ID)
	m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title) VALUES (?,?,?,?,?)`, th.ID, run, at(1), "tool_use", "Bash")
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id) VALUES (?,?,?,?,?,?)`, th.ID, at(10), "owner", "message", "next", run+"-t2")
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id) VALUES (?,?,?,?,?,?)`, th.ID, at(11), "claude", "read", "", run+"-t2")
	m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title) VALUES (?,?,?,?,?)`, th.ID, run+"-t2", at(12), "tool_use", "Bash")
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id) VALUES (?,?,?,?,?,?)`, th.ID, at(20), "owner", "message", "and again", run+"-t3")
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id) VALUES (?,?,?,?,?,?)`, th.ID, at(21), "claude", "read", "", run+"-t3")
	m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title) VALUES (?,?,?,?,?)`, th.ID, run+"-t3", at(22), "tool_use", "Bash")
	m.backfillHeldReplyTurn()
	msgs, _ := m.Messages(th.ID, 50)
	var got []string
	for _, x := range msgs {
		got = append(got, x.Role+":"+strings.TrimPrefix(x.RunID, run))
	}
	if want := "owner: owner:-t2 claude: owner:-t3 claude:-t2"; strings.Join(got, " ") != want {
		t.Fatalf("backfill: %v", got)
	}
	m.backfillHeldReplyTurn() // nothing left to move
	msgs, _ = m.Messages(th.ID, 50)
	if msgs[4].RunID != run+"-t2" {
		t.Fatalf("backfill moved a repaired row again: %+v", msgs)
	}
}

// A folded result is still the reply when the process exits on it, and
// when its background task never comes back.
func TestHeldResultLandsOnExitOrTimeout(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Build it.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Build"}]}
{"type":"result","subtype":"success","is_error":false,"result":"Build is running.","total_cost_usd":0.30,"session_id":"sess-1"}
`)
	m.Poll()
	if msgs, _ := m.Messages(th.ID, 50); len(msgs) != 1 {
		t.Fatalf("%+v", msgs)
	}
	// Quiet for longer than holdTTL: the held text lands, the turn settles.
	m.db.Exec(`UPDATE thread_runs SET last_output=? WHERE thread_id=?`, ts(time.Now().Add(-holdTTL-time.Minute)), th.ID)
	m.Poll()
	th, _ = m.Get(th.ID)
	msgs, _ := m.Messages(th.ID, 50)
	if th.Status != "needs_you" || len(msgs) != 2 || msgs[1].Text != "" || msgs[1].Kind != "read" || msgs[1].CostUSD < 0.299 {
		t.Fatalf("%+v %+v", th, msgs)
	}
	if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 1 || asks[0].Title != "Build is running" {
		t.Fatalf("held text is the read card: %+v", asks)
	}
	// Same again, but the process exits on the folded result.
	th2, _ := m.Create("", "life", "", "Build it again.", "", "", nil)
	out2 := pendingOut(t, m, th2.ID)
	appendOut(t, out2, `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Build"}]}
{"type":"result","subtype":"success","is_error":false,"result":"Build is running.","total_cost_usd":0.30,"session_id":"sess-2"}
`)
	m.Poll()
	os.WriteFile(out2+".done", nil, 0o644)
	m.Poll()
	th2, _ = m.Get(th2.ID)
	msgs, _ = m.Messages(th2.ID, 50)
	if th2.Status != "needs_you" || len(msgs) != 2 || msgs[1].Text != "" || msgs[1].Kind != "read" {
		t.Fatalf("%+v %+v", th2, msgs)
	}
}

// A "Say:" reply is for the owner even with a background task pending: it
// lands now, and the task's own turn after it is a turn of its own whose
// [end] cannot wipe it (a status answer had sat held behind a background
// task, and one came back an empty row).
func TestSayReplyIsNotHeldBehindABackgroundTask(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "What's the status?", "", "", nil)
	out := pendingOut(t, m, th.ID)
	appendOut(t, out, `{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Scout"}]}
{"type":"result","subtype":"success","is_error":false,"result":"Say: Hey Alex, the scout is still digging.","total_cost_usd":0.30,"session_id":"sess-1"}
`)
	m.Poll()
	var held string
	m.db.QueryRow(`SELECT held FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&held)
	if held != "" {
		t.Fatalf("a Say reply was held: %s", held)
	}
	msgs, _ := m.Messages(th.ID, 50)
	if len(msgs) != 2 || msgs[1].Kind != "read" {
		t.Fatalf("%+v", msgs)
	}
	// The scout notifies; its turn ends on [end] and leaves the card alone.
	appendOut(t, out, `{"type":"system","subtype":"task_notification","task_id":"b1"}
{"type":"system","subtype":"background_tasks_changed","tasks":[]}
{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"[end]"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.40,"session_id":"sess-1"}
`)
	m.Poll()
	asks, _ := m.ListAsks("active", th.ID, 10)
	if len(asks) != 1 || asks[0].Title != "The scout is still digging" || asks[0].MessageID != msgs[1].ID {
		t.Fatalf("the status card: %+v", asks)
	}
}

// THERE IS NO WHITE CELL: anything to read or do arrives as a card. A reply that ends on text with no card raised
// becomes a read card — first line the title (markdown and wrap-up labels
// stripped, at most 80 characters), the rest the detail — linked to an empty
// `read` row, and nothing pushes (a read card never does). The message row
// itself carries no words.
func TestTextReplyBecomesAReadCard(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Migrate the movie site.", "", "", nil)
	complete(t, m, th.ID, "**Done:** movie site is on BigQuery.\n\nPR #87 merged, 18 routes diffed.\n- Supabase is frozen")
	th, _ = m.Get(th.ID)
	msgs, _ := m.Messages(th.ID, 10)
	last := msgs[len(msgs)-1]
	if last.Role != "claude" || last.Text != "" || last.Kind != "read" || th.Status != "needs_you" || th.Unread < 1 {
		t.Fatalf("text reply: role=%s text=%q kind=%s status=%s unread=%d", last.Role, last.Text, last.Kind, th.Status, th.Unread)
	}
	asks, _ := m.ListAsks("active", th.ID, 10)
	if len(asks) != 1 || asks[0].Kind != "read" || asks[0].Class != "read" || asks[0].MessageID != last.ID {
		t.Fatalf("no read card: %+v", asks)
	}
	// One shape: the first paragraph is the message, spoken and
	// leading the card; the paragraphs after it are the detail.
	if asks[0].Title != "Movie site is on BigQuery" || asks[0].Detail != "PR #87 merged, 18 routes diffed.\n- Supabase is frozen" {
		t.Fatalf("card words: %q / %q", asks[0].Title, asks[0].Detail)
	}
	// The card is the REPLY, not a cut in the tool chain: a turn with no tool
	// calls has no block to draw it in, so /steps must leave it to message_id
	// (otherwise the board counts one to read with no cell to show it).
	if steps, _ := m.Steps(th.ID); len(steps) != 1 || steps[0].Segments != nil {
		t.Fatalf("reply card cut into the chain: %+v", steps)
	}
	// The next lean wake still knows what it said: the recap quotes the card.
	if r := m.recap(th); !strings.Contains(r, "you, last time: Movie site is on BigQuery — PR #87 merged") {
		t.Fatalf("recap lost the card: %s", r)
	}
	// The streamed copy of the reply is gone from the tool chain, as before.
	var n int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_events WHERE thread_id=? AND kind='text'`, th.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("%d text events kept beside the card", n)
	}
}

// Text beside a card the turn already raised is a restatement of it: it never becomes a second card or a bubble. It stays only as
// the run's last fold line, and the row is empty like any other.
func TestTextBesideACardIsFolded(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "When is the vest?", "", "", nil)
	var run string
	m.db.QueryRow(`SELECT id FROM thread_runs WHERE thread_id=?`, th.ID).Scan(&run)
	if _, err := m.AddAsk(th.ID, run, "Vest is 2026-09-01", "", "read", ""); err != nil {
		t.Fatal(err)
	}
	m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body) VALUES (?,?,?,?,?,?)`, th.ID, run, ts(time.Now()), "text", "", "Did: checked Pulley; the card has the date.")
	complete(t, m, th.ID, "Did: checked Pulley; the card has the date.")
	msgs, _ := m.Messages(th.ID, 10)
	last := msgs[len(msgs)-1]
	if last.Text != "" || last.Kind != "read" {
		t.Fatalf("folded reply: text=%q kind=%s", last.Text, last.Kind)
	}
	if asks, _ := m.ListAsks("active", th.ID, 10); len(asks) != 1 {
		t.Fatalf("restatement became a card: %+v", asks)
	}
	var n int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_events WHERE thread_id=? AND kind='text' AND body LIKE 'Did: checked%'`, th.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("fold line kept %d times, want 1", n)
	}
}

// A closing reply brings its own spoken sentence on a "Say:" line, first or
// last; the card is what is left. A "say:" in the middle is body, unless it
// opens a paragraph with a greeting.
func TestSplitSay(t *testing.T) {
	for _, c := range []struct{ in, rest, say string }{
		{"Say: Hey Alex, the puzzle thread is finished.\n\nThread finished\n\nNothing open.", "Thread finished\n\nNothing open.", "Hey Alex, the puzzle thread is finished."},
		{"Thread finished\nNothing open.\n\n**Say:** Hey Alex, it is done.", "Thread finished\nNothing open.", "Hey Alex, it is done."},
		{"Thread finished\nThey say: nothing\nopen.", "Thread finished\nThey say: nothing\nopen.", ""},
		{"Filed a rec.", "Filed a rec.", ""},
		// An opening message may wrap: it runs to the first blank line.
		{"Say: Hey Alex, the build is up.\nIt leads with what it spoke.\n\n1. Tap Install.\n2. Open Sessions.", "1. Tap Install.\n2. Open Sessions.", "Hey Alex, the build is up. It leads with what it spoke."},
		// Under a working note, a paragraph that greets the owner is the message;
		// one in a fence, or with no greeting, is body.
		{"The card is up.\n\nSay: Hey Alex, the call was silent.\nSorry.\n\n1. Approve it.", "The card is up.\n\n1. Approve it.", "Hey Alex, the call was silent. Sorry."},
		{"The form is:\n\n```\n\nSay: Hey Alex, hello.\n```\n\nDone.", "The form is:\n\n```\n\nSay: Hey Alex, hello.\n```\n\nDone.", ""},
		{"Notes.\n\nSay: nothing yet.\n\nDone.", "Notes.\n\nSay: nothing yet.\n\nDone.", ""},
		{"", "", ""},
	} {
		rest, say := splitSay(c.in)
		if rest != c.rest || say != c.say {
			t.Errorf("splitSay(%q) = %q / %q, want %q / %q", c.in, rest, say, c.rest, c.say)
		}
	}
}

// spokenGreeting is the opener notify.Spoken puts on a line nobody wrote
// (e.g. "Hey Alex, " or "Hey, "), so tests pin what follows it.
func spokenGreeting() string {
	return strings.TrimSuffix(spokenFallback("read", "", "X", ""), "X.")
}

// The message is the reply: a Say message is spoken, leads the card, and
// titles it from its first sentence; only the steps after it are the detail.
// A reply with no Say is read as if its first paragraph were one — ONE card
// shape, no plain replies.
func TestTheMessageIsTheReply(t *testing.T) {
	hey := spokenGreeting()
	for _, c := range []struct{ in, title, detail, say string }{
		{"Say: Hey Alex, the 401k raise is booked: $17.71 a paycheck through February. Two things changed in the books.",
			"The 401k raise is booked: $17.71 a paycheck through February", "",
			"Hey Alex, the 401k raise is booked: $17.71 a paycheck through February. Two things changed in the books."},
		{"Say: Hey Alex, build 1198 is ready. Two steps are on the card.\n\n1. Tap Install.\n2. Open a read card.",
			"Build 1198 is ready", "1. Tap Install.\n2. Open a read card.", "Hey Alex, build 1198 is ready. Two steps are on the card."},
		{"Say: Hey Alex! " + strings.Repeat("word ", 30) + "done.", strings.TrimSpace("Word "+strings.Repeat("word ", 15)) + "…", "", "Hey Alex! " + strings.Repeat("word ", 30) + "done."},
		// A greeting needs its punctuation: "Okay the…" keeps its first word.
		{"Say: Okay the build is up.", "Okay the build is up", "", "Okay the build is up."},
		// No Say: the first paragraph is the message, spoken whole and leading
		// the card; the rest is the detail (never a title cut mid-list and
		// the text drawn twice).
		{"Filed a rec.\nSee the ledger.", "Filed a rec", "", hey + "about Recs. Filed a rec. See the ledger."},
		{"All four overnight sessions (code review, spend audit, speech corpus, preferences) are done, their review docs exist in docs/reviews/. `make check` passes.\n\n[end]",
			"All four overnight sessions (code review, spend audit, speech corpus,…", "",
			hey + "about Recs. All four overnight sessions (code review, spend audit, speech corpus, preferences) are done, their review docs exist in docs/reviews/. make check passes."},
		{"Did: shipped it.\n\n```json\n{\"a\": 1}\n```\n\n- **bold** [link](https://x.y)\n| a | b |\n[end]", "Shipped it", "```json\n{\"a\": 1}\n```\n\n- **bold** [link](https://x.y)\n| a | b |", hey + "about Recs. Shipped it."},
		// A reply that opens with a code block speaks the prose around it.
		{"```\nls\n```\n\nThe build is up.", "The build is up", "```\nls\n```\n\nThe build is up.", hey + "about Recs. The build is up."},
		{"", "Session reply", "", hey + "about Recs. Session reply."},
		// A link in the message moves to the detail whole; the title and the
		// spoken line keep its text (a title cut inside a URL links to a 404).
		{"Say: Hey Alex, the trip PR is up: [trip#1](https://github.com/example/trip/pull/1). The checks passed.\n\n1. Open the PR.",
			"The trip PR is up: trip#1",
			"- [trip#1](https://github.com/example/trip/pull/1)\n\n1. Open the PR.",
			"Hey Alex, the trip PR is up: trip#1. The checks passed."},
		// A bare URL the title cut lands in goes whole.
		{"Say: Hey Alex, the long pull request for the spring trip planner is up at https://github.com/example/trip/pull/1 now",
			"The long pull request for the spring trip planner is up at…", "",
			"Hey Alex, the long pull request for the spring trip planner is up at https://github.com/example/trip/pull/1 now"},
	} {
		title, detail, say := cardFromReply(c.in, "Recs")
		if title != c.title || detail != c.detail || say != c.say {
			t.Errorf("cardFromReply(%q) =\n %q / %q / %q, want\n %q / %q / %q", c.in, title, detail, say, c.title, c.detail, c.say)
		}
	}
	// The greeting is a whole greeting, never the front of a word.
	for in, want := range map[string]string{
		"Hi-res photos are up. Done.": "Hi-res photos are up",
		"Hello-world runs now.":       "Hello-world runs now",
		"Okay-ish results came back.": "Okay-ish results came back",
		"Hey, Alex - the post is up.": "The post is up",
		"Hey Alex, the post is up.":   "The post is up",
		"Hey Alex's build is up.":     "Hey Alex's build is up",
		"Hi Alex.":                    "Hi Alex",
	} {
		if got := sayTitle(in); got != want {
			t.Errorf("sayTitle(%q) = %q, want %q", in, got, want)
		}
	}
	// A reply that opens with its own greeting and no "Say:" label is spoken
	// whole (every paragraph before the steps) and opened once.
	in := "Hey Alex, the post is up.\n\nIt reads well.\n\n1. Read it."
	if title, detail, say := cardFromReply(in, "Recs"); title != "The post is up" || detail != "1. Read it." || say != "Hey Alex, the post is up. It reads well." {
		t.Errorf("greeting-led cardFromReply = %q / %q / %q", title, detail, say)
	}
	in = "Hey Alex,\n\nThe post is up.\n\nIt reads well.\n\n1. Read it."
	if _, detail, say := cardFromReply(in, "Recs"); detail != "1. Read it." || say != "Hey Alex, The post is up. It reads well." {
		t.Errorf("opener on its own line: %q / %q", detail, say)
	}
	// A card titled as spoken (no --say) is said once, not opened twice.
	if got := spokenFallback("read", "", "Hey Alex, the PR is merged.", "Recs"); got != "Hey Alex, the PR is merged." {
		t.Errorf("spokenFallback doubled the opener: %q", got)
	}
	// A reply that asks the owner something is their decision, not a read.
	for _, c := range []struct{ say, detail, kind string }{
		{"Hey Alex, both suggestions can close quietly.", "1. Reply \"close them\" and I'll close both?", "decision"},
		{"Hey Alex, should the contributor get credit?", "", "decision"},
		{"Hey Alex, the PR is merged.", "- [PR](https://github.com/x/y/pull/1?tab=files)", "read"},
		{"Hey Alex, the port is up.", "```\nls ?\n```", "read"},
	} {
		if got := replyKind(c.say, c.detail); got != c.kind {
			t.Errorf("replyKind(%q, %q) = %s, want %s", c.say, c.detail, got, c.kind)
		}
	}
}

// A card nobody wrote a sentence for is still one message to the owner, never
// "To read. <title>. <session>".
func TestSpokenFallback(t *testing.T) {
	hey := spokenGreeting()
	if !strings.HasPrefix(hey, "Hey") {
		t.Fatalf("greeting %q", hey)
	}
	for _, c := range []struct{ kind, class, title, thread, want string }{
		{"read", "read", "This thread is completed", "Puzzle layout refinement", "about Puzzle layout refinement. This thread is completed."},
		{"physical", "step", "Buy a new kettle", "Calendar", "a reminder. Buy a new kettle."},
		{"decision", "unblock", "Pick a venue?", "Party", "Pick a venue? It's for Party."},
		{"install", "", "Install app build 1523 (tap the link)", "Desktop approval cell", "build 1523 is ready to install on your phone."},
		{"install", "", "Install desktop build 1524", "Desktop approval cell", "build 1524 is ready to install on the desktop app."},
		{"read", "read", "Done.", "", "Done."},
	} {
		if got := spokenFallback(c.kind, c.class, c.title, c.thread); got != hey+c.want {
			t.Errorf("spokenFallback(%q,%q) = %q, want %q", c.kind, c.title, got, c.want)
		}
	}
}

// The events window must be extendable, never re-cut: since=<newest held>
// adds what came after, before=<oldest held> adds the page before it, and the
// two meet with neither a hole nor a duplicate. A client that instead re-read
// "the newest N" watched the block above a steering message count DOWN as
// each new tool call pushed an old event out.
func TestEventsPageBothWays(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Page me.", "", "", nil)
	for i := 1; i <= 7; i++ {
		m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body, summary) VALUES (?,?,?,?,?,?,?)`, th.ID, "r1", ts(time.Now()), "tool_use", "step "+string(rune('0'+i)), "", "")
	}
	newest, _ := m.Events(th.ID, 0, 0, 3)
	if len(newest) != 3 || newest[0].Title != "step 5" || newest[2].Title != "step 7" {
		t.Fatalf("%+v", newest)
	}
	older, _ := m.Events(th.ID, 0, newest[0].ID, 3)
	if len(older) != 3 || older[0].Title != "step 2" || older[2].Title != "step 4" {
		t.Fatalf("%+v", older)
	}
	first, _ := m.Events(th.ID, 0, older[0].ID, 3)
	if len(first) != 1 || first[0].Title != "step 1" {
		t.Fatalf("%+v", first)
	}
	m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body, summary) VALUES (?,?,?,?,?,?,?)`, th.ID, "r1", ts(time.Now()), "tool_use", "step 8", "", "")
	after, _ := m.Events(th.ID, newest[2].ID, 0, 3)
	if len(after) != 1 || after[0].Title != "step 8" {
		t.Fatalf("%+v", after)
	}
}

// The headline of a run block is the HUB's count, so it is right however many
// events a surface holds: 450 tool calls before a steering message stay 450
// while the block under the message grows. first_id/last_id
// bound the block so its steps are one ranged read.
func TestStepsCountedByTheHub(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Do the long thing.", "", "", nil)
	msgs, _ := m.Messages(th.ID, 10)
	start := msgs[0]
	base := start.TS
	ev := func(at time.Time, kind string) {
		m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body, summary) VALUES (?,?,?,?,?,?,?)`,
			th.ID, start.RunID, ts(at), kind, "step", "", "")
	}
	ev(base.Add(-time.Second), "thinking") // stamped before its own starter
	for i := 1; i <= 450; i++ {
		ev(base.Add(time.Duration(i)*time.Second), "tool_use")
	}
	steerAt := base.Add(500 * time.Second)
	m.db.Exec(`INSERT INTO thread_messages (thread_id, ts, role, kind, text, run_id, steered) VALUES (?,?,?,?,?,?,1)`,
		th.ID, ts(steerAt), "owner", "message", "and the phone", start.RunID)
	for i := 1; i <= 3; i++ {
		ev(steerAt.Add(time.Duration(i)*time.Second), "tool_use")
	}
	steps, err := m.Steps(th.ID)
	if err != nil || len(steps) != 2 {
		t.Fatalf("%+v %v", steps, err)
	}
	if steps[0].Tools != 450 || steps[0].Thoughts != 1 || steps[0].Steps != 451 || steps[0].MessageID != start.ID {
		t.Fatalf("%+v", steps[0])
	}
	if steps[1].Tools != 3 || steps[1].Steps != 3 || steps[1].RunID != start.RunID {
		t.Fatalf("%+v", steps[1])
	}
	if steps[0].FirstID != 1 || steps[0].LastID != 451 || steps[1].FirstID != 452 || steps[1].LastID != 454 {
		t.Fatalf("%+v", steps)
	}
	// The bounds are a real window: reading them back gives that block only.
	evs, _ := m.Events(th.ID, steps[1].FirstID-1, steps[1].LastID+1, 500)
	if len(evs) != 3 {
		t.Fatalf("%+v", evs)
	}
}

// A card raised mid-chain CUTS the block it was raised in: the surfaces draw
// fold · card · fold, each fold with the hub's own count for it: a card
// appears where it was raised, so it can be answered mid-chain. The segments must tile the block exactly — same total, same
// bounds — or a surface prints a number that does not add up.
func TestStepsCutAtTheCardsRaisedMidRun(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Do the long thing.", "", "", nil)
	msgs, _ := m.Messages(th.ID, 10)
	start := msgs[0]
	base := start.TS
	for i := 1; i <= 10; i++ {
		m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body, summary) VALUES (?,?,?,?,?,?,?)`,
			th.ID, start.RunID, ts(base.Add(time.Duration(i)*time.Second)), "tool_use", "step", "", "")
	}
	// The agent hands the owner a card at step 3 and another at step 7, and keeps
	// working. (AddAsk stamps `now`; the chain is written in the future here,
	// so the card is dated onto the step it was raised at.)
	raise := func(title string, at time.Duration) string {
		a, err := m.AddAsk(th.ID, start.RunID, title, "", "decision", "")
		if err != nil {
			t.Fatal(err)
		}
		m.db.Exec(`UPDATE items SET created_at=? WHERE id=?`, ts(base.Add(at)), a.ID)
		return a.ID
	}
	a1 := raise("Which account?", 3500*time.Millisecond)
	a2 := raise("Sell 3 or 5?", 7500*time.Millisecond)

	steps, err := m.Steps(th.ID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("%+v %v", steps, err)
	}
	b := steps[0]
	if b.Steps != 10 || len(b.Segments) != 3 {
		t.Fatalf("%+v", b)
	}
	if b.Segments[0].Ref != "ask:"+a1 || b.Segments[1].Ref != "ask:"+a2 || b.Segments[2].Ref != "" {
		t.Fatalf("segments name the card that closes them, the tail names none: %+v", b.Segments)
	}
	if b.Segments[0].Steps != 3 || b.Segments[1].Steps != 4 || b.Segments[2].Steps != 3 {
		t.Fatalf("%+v", b.Segments)
	}
	// They tile the block: no step counted twice, none lost, bounds contiguous.
	total := 0
	for i, s := range b.Segments {
		total += s.Steps
		if i > 0 && s.FirstID != b.Segments[i-1].LastID+1 {
			t.Fatalf("hole between segments %d and %d: %+v", i-1, i, b.Segments)
		}
	}
	if total != b.Steps || b.Segments[0].FirstID != b.FirstID || b.Segments[2].LastID != b.LastID {
		t.Fatalf("segments must tile the block: %+v", b)
	}
	// A card raised after the last step so far leaves no empty fold behind it.
	a3 := raise("Ship it?", 20*time.Second)
	steps, _ = m.Steps(th.ID)
	if segs := steps[0].Segments; len(segs) != 3 || segs[2].Ref != "ask:"+a3 || segs[2].Steps != 3 {
		t.Fatalf("trailing card must close the tail, not open an empty one: %+v", segs)
	}
	// A superseded card is drawn by nobody, so it cuts nothing.
	m.db.Exec(`UPDATE items SET state='superseded' WHERE id=?`, a1)
	steps, _ = m.Steps(th.ID)
	if segs := steps[0].Segments; len(segs) != 2 || segs[0].Ref != "ask:"+a2 || segs[0].Steps != 7 {
		t.Fatalf("superseded card still cutting the chain: %+v", segs)
	}
	// No cards at all: one fold, exactly as before.
	m.db.Exec(`UPDATE items SET state='superseded' WHERE thread_id=?`, th.ID)
	steps, _ = m.Steps(th.ID)
	if steps[0].Segments != nil || steps[0].Steps != 10 {
		t.Fatalf("%+v", steps[0])
	}
}

// A card raised without its run id lands nowhere: /steps cannot cut the chain
// at it and finishTurn links message_id BY run_id, so it is drawn on no screen
// while the board still counts it. LiveRun is what the hub fills in at
// the moment the card is raised, and backfillAskRun repairs the rows written
// before it did.
func TestCardWithNoRunIsTiedToTheRunItWasRaisedIn(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Do the long thing.", "", "", nil)
	msgs, _ := m.Messages(th.ID, 10)
	start := msgs[0]
	if m.LiveRun(th.ID) != start.RunID {
		t.Fatalf("live run: %q want %q", m.LiveRun(th.ID), start.RunID)
	}
	for i := 1; i <= 6; i++ {
		m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body, summary) VALUES (?,?,?,?,?,?,?)`,
			th.ID, start.RunID, ts(start.TS.Add(time.Duration(i)*time.Second)), "tool_use", "step", "", "")
	}
	a, err := m.AddAsk(th.ID, "", "Which account?", "", "decision", "")
	if err != nil {
		t.Fatal(err)
	}
	m.db.Exec(`UPDATE items SET created_at=? WHERE id=?`, ts(start.TS.Add(3500*time.Millisecond)), a.ID)
	if steps, _ := m.Steps(th.ID); len(steps) != 1 || steps[0].Segments != nil {
		t.Fatalf("a card with no run cuts nothing until it is repaired: %+v", steps)
	}
	m.backfillAskRun()
	got, _ := m.GetAsk(a.ID)
	if got.RunID != start.RunID {
		t.Fatalf("run_id %q, want %q", got.RunID, start.RunID)
	}
	steps, _ := m.Steps(th.ID)
	if len(steps) != 1 || len(steps[0].Segments) != 2 || steps[0].Segments[0].Ref != "ask:"+a.ID {
		t.Fatalf("repaired card must cut its chain: %+v", steps)
	}
	if steps[0].Segments[0].Steps != 3 || steps[0].Segments[1].Steps != 3 {
		t.Fatalf("%+v", steps[0].Segments)
	}
	// Idempotent, and a card raised outside every run of its thread keeps none
	// (the surfaces place that one by time instead).
	m.db.Exec(`UPDATE thread_runs SET finished_at=? WHERE id=?`, ts(start.TS.Add(time.Minute)), start.RunID)
	b, _ := m.AddAsk(th.ID, "", "Later, by hand", "", "decision", "")
	m.db.Exec(`UPDATE items SET created_at=? WHERE id=?`, ts(start.TS.Add(time.Hour)), b.ID)
	m.backfillAskRun()
	if got, _ := m.GetAsk(b.ID); got.RunID != "" {
		t.Fatalf("card raised outside every run must stay unanchored: %q", got.RunID)
	}
	if got, _ := m.GetAsk(a.ID); got.RunID != start.RunID {
		t.Fatalf("backfill moved a card it had already tied: %q", got.RunID)
	}
}

func TestToolSummary(t *testing.T) {
	cases := map[string]string{
		`{"command":"git status","description":"Show working tree status"}`: "Show working tree status",
	}
	for in, want := range cases {
		if got, _ := toolSummary("Bash", []byte(in)); got != want {
			t.Fatalf("%s: %q", in, got)
		}
	}
	home, _ := os.UserHomeDir()
	if s, _ := toolSummary("Edit", []byte(`{"file_path":"`+filepath.Join(home, "x", "y.go")+`"}`)); s != "Edit ~/x/y.go" {
		t.Fatal(s)
	}
	if s, _ := toolSummary("WebSearch", []byte(`{"query":"claude stream-json"}`)); s != `Search the web for "claude stream-json"` {
		t.Fatal(s)
	}
	if s, d := toolSummary("Bash", []byte(`{"command":"ls -la"}`)); s != "" || d != "ls -la" {
		t.Fatal(s, d)
	}
}

// The body under an opened call is only what its title cannot say: a Read has none, an Edit reads as a diff, a shell command
// is kept whole, anything else is key: value lines — never the input's JSON.
func TestDescribeToolBody(t *testing.T) {
	if title, body := describeTool("Read", []byte(`{"file_path":"/x/y.go"}`)); title != "Read · /x/y.go" || body != "" {
		t.Fatalf("Read: %q %q", title, body)
	}
	_, body := describeTool("Edit", []byte(`{"file_path":"/x/y.go","old_string":"a\nb","new_string":"c"}`))
	if body != "- a\n- b\n+ c" {
		t.Fatalf("Edit: %q", body)
	}
	long := strings.Repeat("x", 200)
	if title, body := describeTool("Bash", []byte(`{"command":"`+long+`"}`)); len(title) > 135 || body != long {
		t.Fatalf("Bash: %d %d", len(title), len(body))
	}
	if _, body := describeTool("Agent", []byte(`{"prompt":"look\naround","subagent_type":"Explore"}`)); body != "prompt: look\nsubagent_type: Explore" {
		t.Fatalf("Agent: %q", body)
	}
}

// No session writes ops/secrets/ or the repo's .git/ (config and hooks name
// programs the hub's own git calls run): the CLI gets an absolute deny.
func TestSessionsCannotWriteSecrets(t *testing.T) {
	m, _, _ := setup(t)
	m.ProjectDir = func(p string) (string, bool) { return "/x/life", p == "life" }
	got := strings.Join(m.deniedTools(), ",")
	want := "Edit(//x/life/ops/secrets/**),Write(//x/life/ops/secrets/**),MultiEdit(//x/life/ops/secrets/**),NotebookEdit(//x/life/ops/secrets/**)," +
		"Edit(//x/life/.git/**),Write(//x/life/.git/**),MultiEdit(//x/life/.git/**),NotebookEdit(//x/life/.git/**)"
	if got != want {
		t.Fatalf("denied: %v", got)
	}
}

// A session process calls the hub with its own token when the hub hands one.
// The token reaches the shell through a 0600 file that the shell empties.
func TestSessionTokenEnv(t *testing.T) {
	m := &Manager{}
	base := filepath.Join(t.TempDir(), "th-1-run")
	if got, _ := m.sessionTokenEnv(base, "th-1"); got != "" {
		t.Fatalf("off: %q", got)
	}
	m.SessionToken = func(id string) string { return "s1." + id + ".fake" }
	got, err := m.sessionTokenEnv(base, "th-1")
	if err != nil || strings.Contains(got, "s1.") {
		t.Fatalf("on: %q %v", got, err)
	}
	if fi, err := os.Stat(base + ".tok"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("tok file: %v %v", fi, err)
	}
	// The shell gets the token and leaves the file empty.
	out, err := exec.Command("/bin/bash", "-c", got[1:]+` sh -c 'printf %s "$LIFE_SESSION_TOKEN"'`).Output()
	if err != nil || string(out) != "s1.th-1.fake" {
		t.Fatalf("shell read %q %v", out, err)
	}
	if b, _ := os.ReadFile(base + ".tok"); len(b) != 0 {
		t.Fatalf("tok file not emptied: %q", b)
	}
}

// #204: the tmux command line, which any user's `ps` shows, never holds a
// session's hub token.
func TestLaunchKeepsTheTokenOffTheCommandLine(t *testing.T) {
	m, _, cmds := setup(t)
	m.SessionToken = func(id string) string { return "s1." + id + ".fake" }
	th, err := m.Create("", "life", "", "Hello.", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(*cmds) == 0 || !strings.Contains((*cmds)[0], "new-session") {
		t.Fatalf("no launch: %q", *cmds)
	}
	if strings.Contains((*cmds)[0], "s1.") || !strings.Contains((*cmds)[0], "LIFE_SESSION_TOKEN=\"$(cat ") {
		t.Fatalf("token on the command line: %s", (*cmds)[0])
	}
	toks, _ := filepath.Glob(filepath.Join(m.RunsDir, th.ID+"-*.tok"))
	if len(toks) != 1 {
		t.Fatalf("tok files %q", toks)
	}
}

// A reply with no card, while the chat's read card from the last reply is
// still open and the owner has said nothing since, rewords that card instead
// of raising a second. After the owner's next message the reply is a new
// card: it answers them.
func TestReplyUpdatesTheOpenReadCard(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Archive the old repos.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	reply := func(s string) {
		b, _ := json.Marshal(s)
		appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":`+string(b)+`,"total_cost_usd":0.01,"session_id":"s"}`+"\n")
		m.Poll()
		time.Sleep(5 * time.Millisecond)
	}
	reads := func() []Ask {
		var out []Ask
		asks, _ := m.ListAsks("active", th.ID, 50)
		for _, a := range asks {
			if a.Kind == "read" {
				out = append(out, a)
			}
		}
		return out
	}
	time.Sleep(5 * time.Millisecond)
	reply("Say: The third archive batch has started.\n\nBatch 3 of 4 is running.")
	reply("Say: The archive job is done.\n\nAll four batches finished.")
	if r := reads(); len(r) != 1 || !strings.Contains(r[0].Said+r[0].Detail, "done") {
		t.Fatalf("second reply raised a second card: %+v", r)
	}
	if err := m.Send(th.ID, "thanks, now the forks"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	reply("Say: The forks are archived too.")
	if r := reads(); len(r) != 2 {
		t.Fatalf("a reply to the owner's new message folded into the old card: %+v", r)
	}
}

// A reply on another topic is a new card beside the open one, not a reword
// of it.
func TestReplyOnAnotherTopicIsANewCard(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Catch up the project log.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	reply := func(s string) {
		b, _ := json.Marshal(s)
		appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":`+string(b)+`,"total_cost_usd":0.01,"session_id":"s"}`+"\n")
		m.Poll()
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(5 * time.Millisecond)
	reply("Say: Hey, the log has your edits: the old pages are out of the apps, the thermostat is in as the first smart-home device, and the three parts are written for someone new to the project.")
	reply("Say: Hey, the dentist invite went out for Tuesday at 3, and the plumber has his for Thursday at 2:30, both with call links.")
	var reads []Ask
	asks, _ := m.ListAsks("active", th.ID, 50)
	for _, a := range asks {
		if a.Kind == "read" {
			reads = append(reads, a)
		}
	}
	if len(reads) != 2 {
		t.Fatalf("the invites reply reworded the log card: %+v", reads)
	}
}

// A card the session raised itself is never reworded by its next reply, even
// when their words overlap.
func TestReplyNeverRewordsARaisedCard(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Archive the old repos.", "", "", nil)
	out := pendingOut(t, m, th.ID)
	raised, err := m.AddAskSaid(th.ID, "", "The third archive batch has started", "Batch 3 of 4 is running.", "read", "", "", "The third archive batch has started.")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":"Say: The archive job is done.\n\nAll four batches finished.","total_cost_usd":0.01,"session_id":"s"}`+"\n")
	m.Poll()
	var reads []Ask
	asks, _ := m.ListAsks("active", th.ID, 50)
	for _, a := range asks {
		if a.Kind == "read" {
			reads = append(reads, a)
		}
	}
	if len(reads) != 2 {
		t.Fatalf("the reply reworded the raised card: %+v", reads)
	}
	if a, _ := m.GetAsk(raised.ID); a.Title != raised.Title || a.Detail != raised.Detail || a.Said != raised.Said {
		t.Fatalf("raised card changed: %+v", a)
	}
}

func TestSameTopic(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"The third archive batch has started. Batch 3 of 4 is running.", "The archive job is done. All four batches finished.", true},
		{"Both email cleanups went through: all 33 handled emails are marked read", "Both email cleanups went through. The eight handled emails are marked read", true},
		{"Read the project log, now the full history. The log has your edits: the thermostat is in", "The dentist invite went out for Tuesday at 3, and the plumber has his for Thursday", false},
		{"Your forum account is set up, and you don't need a plan to submit", "Today: 2 PM call with the accountant; a shared bill to settle", false},
	} {
		if got := sameTopic(c.a, c.b); got != c.want {
			t.Errorf("sameTopic(%q, %q) = %v, want %v (%v / %v)", c.a, c.b, got, c.want, topicWords(c.a), topicWords(c.b))
		}
	}
}

// A process with a background task pending is not closed at idleTTL (it
// would live on for the task beside the next process); past bgIdleTTL it is.
func TestIdleProcessWithBackgroundTaskStaysOpen(t *testing.T) {
	for _, c := range []struct {
		name  string
		quiet time.Duration
		tasks int
		eof   bool
	}{
		{"idle", idleTTL + time.Minute, 0, true},
		{"task pending", idleTTL + time.Minute, 1, false},
		{"task never notified", bgIdleTTL + time.Minute, 1, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _, _ := setup(t)
			th, _ := m.Create("", "life", "", "Archive the old repos.", "", "", nil)
			out := pendingOut(t, m, th.ID)
			appendOut(t, out, `{"type":"result","subtype":"success","is_error":false,"result":"[end]","total_cost_usd":0.01,"session_id":"s"}`+"\n")
			m.Poll()
			m.db.Exec(`UPDATE thread_runs SET last_output=?, bg_tasks=?, held='' WHERE thread_id=? AND finished_at IS NULL`, ts(time.Now().Add(-c.quiet)), c.tasks, th.ID)
			m.Poll()
			var eof int
			m.db.QueryRow(`SELECT eof FROM thread_runs WHERE thread_id=? ORDER BY rowid DESC LIMIT 1`, th.ID).Scan(&eof)
			if (eof == 1) != c.eof {
				t.Fatalf("eof=%d, want %v", eof, c.eof)
			}
		})
	}
}

// A run closed at idle but alive on a background task keeps finished_at NULL;
// its last turn's calls are not the new turn's.
func TestTurnToolsSkipAnIdleLeftoverRun(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Hello", "", "", nil)
	pendingOut(t, m, th.ID)
	msgs, _ := m.Messages(th.ID, 50)
	if _, err := m.db.Exec(`INSERT INTO thread_runs (id, thread_id, started_at, trigger, out_file, in_file, busy, turns, last_boundary, last_output, bg_tasks) VALUES ('old',?,?,'message','o','i',0,1,?,?,1)`, th.ID, ts(time.Now().Add(-time.Hour)), ts(time.Now()), ts(time.Now())); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"old", "old", msgs[0].RunID} {
		if _, err := m.db.Exec(`INSERT INTO thread_events (thread_id, run_id, ts, kind, title, body, summary) VALUES (?,?,?,'tool_use','t','','')`, th.ID, run, ts(time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	if th, _ = m.Get(th.ID); th.TurnTools != 1 {
		t.Fatalf("turn tools = %d, want 1", th.TurnTools)
	}
}

// A key straddling the 4000-character cut is still redacted: the body is
// masked before it is cut, not after (a cut key is too short for its shape).
func TestEventBodyRedactsBeforeCut(t *testing.T) {
	key := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
	content := strings.Repeat("x", eventBodyMax-11) + " " + key + " tail"
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "tu1", "content": content}}}})
	evs := parseEvents(string(line))
	if len(evs) != 1 || evs[0].Kind != "tool_result" {
		t.Fatalf("%+v", evs)
	}
	if strings.Contains(evs[0].Body, "ghp_A1b2") {
		t.Fatalf("key prefix survived the cut: %q", evs[0].Body[len(evs[0].Body)-40:])
	}
}

// A relay sent as a to-do is filed on the receiver's list, asked by the
// sender, and the words reach the receiver as one hub message (held while a
// turn runs), not as a steer.
func TestRelayTodoFilesOnTheReceiversList(t *testing.T) {
	m, _, _ := setup(t)
	from, _ := m.Create("Designer", "life", "", "Make the shots.", "", "", nil)
	to, _ := m.Create("Builder", "life", "", "Build the page.", "", "", nil)
	id, err := m.RelayTodo(from.ID, to.ID, "Retake the README shots", "The header moved; retake all three.")
	if err != nil {
		t.Fatal(err)
	}
	open, _ := m.Todos(to.ID, false)
	if len(open) != 1 || open[0].ID != id || open[0].Text != "Retake the README shots" || open[0].AskedBy != "Designer" || open[0].State != "open" {
		t.Fatalf("receiver's list: %+v", open)
	}
	if mine, _ := m.Todos(from.ID, true); len(mine) != 0 {
		t.Fatalf("filed on the sender's list: %+v", mine)
	}
	var n, hub, steer int
	var text string
	m.db.QueryRow(`SELECT COUNT(*) FROM prompts WHERE target=?`, to.ID).Scan(&n)
	m.db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(text),'') FROM prompts WHERE target=? AND author='hub'`, to.ID).Scan(&hub, &text)
	m.db.QueryRow(`SELECT COUNT(*) FROM prompts WHERE target=? AND text LIKE '%Handed to you%'`, to.ID).Scan(&steer)
	if n != 1 || hub != 1 || steer != 0 || !strings.Contains(text, "put to-do") || !strings.Contains(text, "retake all three") {
		t.Fatalf("prompts %d, hub %d, steer %d: %q", n, hub, steer, text)
	}
	// A relay, never a check-in: a checkin wake is lean (no --resume) and
	// framed as scheduled, so the receiver met the hand-off with no memory.
	var kind string
	m.db.QueryRow(`SELECT kind FROM thread_messages WHERE thread_id=? AND text LIKE '%put to-do%'`, to.ID).Scan(&kind)
	if kind != "relay" {
		t.Fatalf("the relay to-do's wake is kind %q", kind)
	}
	if _, err := m.RelayTodo(from.ID, "th-nobody", "Retake", "x"); err == nil {
		t.Fatal("a to-do was filed for no session")
	}
}

// A waiting item in the turn's block is one line, its note cut: every
// waiting item rides every turn.
func TestWaitingTodoIsOneShortLine(t *testing.T) {
	note := "the import\nfrom the bank " + strings.Repeat("ж", 400)
	got := todoLines([]Todo{{ID: 7, Text: "Check the import.", State: "waiting", Note: note}})
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "WAITING on the import from the bank") {
		t.Fatalf("not one line: %q", got)
	}
	if n := strings.Count(got, "ж"); n != waitNoteMax-len("the import from the bank ") {
		t.Fatalf("note kept %d of 400 runes: %q", n, got)
	}
}

// A lean wake's recap named every relay "the owner approved the hand-off".
// Only an approved relay says so now; a direct one and a meeting post say the
// owner did not see them, and the hub's frame is cut before the truncation,
// so a meeting post's words survive it. A sender's title that spells the
// approved road does not fake it.
func TestRecapLabelsEachRelayRoad(t *testing.T) {
	m, _, _ := setup(t)
	person := func(title, role string) string {
		th, err := m.Create(title, "life", "", "Stand by.", "", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		complete(t, m, th.ID, "Standing by.")
		m.db.Exec(`UPDATE threads SET persona=? WHERE id=?`, role, th.ID)
		return th.ID
	}
	a := person(`Builder — with the owner's approval (action act-x`, "builder")
	b := person("Writer", "writer")
	if _, err := m.Relay(a, b, "Approved: ship the page.", "act-1", false); err != nil {
		t.Fatal(err)
	}
	complete(t, m, b, "[end]")
	if _, err := m.Relay(a, b, "Free: the logo is in the shared folder.", "act-2", true); err != nil {
		t.Fatal(err)
	}
	complete(t, m, b, "[end]")
	mt, err := m.OpenMeeting("owner", "The page", []string{a, b}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	complete(t, m, a, "[end]")
	complete(t, m, b, "[end]")
	if _, err := m.SayMeeting(mt.ID, "claude:thread:"+a, "The vendor said 80 seats."); err != nil {
		t.Fatal(err)
	}
	complete(t, m, b, "[end]")
	th, _ := m.Get(b)
	r := m.recap(th)
	for _, want := range []string{
		"- another session (the owner approved the hand-off): Approved: ship the page.",
		"- another session (the owner did not see it): Free: the logo is in the shared folder.",
		"- a meeting room (signed on its first line; unless that is Owner, another session's post the owner did not see): ### Builder",
		"> The vendor said 80 seats.",
	} {
		if !strings.Contains(r, want) {
			t.Fatalf("missing %q in the recap:\n%s", want, r)
		}
	}
	if strings.Count(r, "approved the hand-off") != 1 || strings.Contains(r, "[Meeting ") || strings.Contains(r, "[Handed to you") {
		t.Fatalf("a relay was called approved, or a frame was kept:\n%s", r)
	}
}

// A send that recorded the words but could not start the run says so
// (ErrRecorded), so deliver.ToSession keeps them there instead of starting a
// second session with them too (#342).
func TestLaunchFailureAfterRecordIsErrRecorded(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("", "life", "", "Hello.", "", "", nil)
	complete(t, m, th.ID, "Hi.")
	m.Run = func(name string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "new-session" {
			return []byte("no server"), errors.New("exit 1")
		}
		return nil, nil
	}
	err := m.SendAttached(th.ID, "Again.", nil)
	if !errors.Is(err, ErrRecorded) {
		t.Fatalf("err = %v", err)
	}
	var queued int
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE thread_id=? AND queued=1 AND text='Again.'`, th.ID).Scan(&queued)
	if queued != 1 {
		t.Fatalf("queued = %d", queued)
	}
	if err := m.SendAttached(th.ID+"x", "Lost.", nil); err == nil || errors.Is(err, ErrRecorded) {
		t.Fatalf("a send to no session: %v", err)
	}
	// A prompt that half lands the same way is delivered, not failed: a failed
	// one is sent again, and the session would hold the words twice.
	p, err := m.Queue(Prompt{Author: "owner", Target: th.ID, Text: "Once."})
	if err != nil || p.State != "delivered" || p.DeliveredThread != th.ID {
		t.Fatalf("prompt = %+v, err = %v", p, err)
	}
	m.db.QueryRow(`SELECT COUNT(*) FROM thread_messages WHERE thread_id=? AND text='Once.'`, th.ID).Scan(&queued)
	if queued != 1 {
		t.Fatalf("the prompt's words are there %d times", queued)
	}
	// The router does not hand the same words to a second session either.
	m.Pick, m.Local = nil, nil
	before, _ := m.List(true)
	m.StartTeam()
	got, routed, err := m.CreateRouted("Route me.", nil, "app")
	after, _ := m.List(true)
	if err != nil || !routed || got.ID != m.CatchAll() || len(after) > len(before)+1 {
		t.Fatalf("routed = %v to %s, err = %v, %d sessions (was %d)", routed, got.ID, err, len(after), len(before))
	}
}
