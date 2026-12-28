// Package actions is the approval queue — the mechanical enforcement of the
// confirmation gate in CLAUDE.md "Hard rules". Anything that moves money,
// deletes, contacts people, shares data or pushes code is proposed here with
// gated=true and does not execute until the owner approves it.
package actions

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"life/hub/internal/format"
	"life/hub/internal/notify"
	"life/hub/internal/progress"
	"life/hub/internal/store"
)

// Kinds that are ALWAYS gated regardless of what the proposer says.
var gatedKinds = map[string]bool{"money": true, "delete": true, "contact": true, "share": true, "commit": true}

// A shell or claude run is the owner's to approve whatever kind it says,
// unless the command is one plain line on the free list (FreeShell). A
// kind=other shell proposal used to run at once: the hub's own bash, outside
// every session's --allowedTools, so `lifectl propose --exec shell` was one
// line past the python3/curl/sqlite3 ban. The kind is the proposer's word;
// the command is what runs.
var shellMeta = "`$;&|<>(){}\n\r\\"

// freeShell: cmd is exactly a free entry or one followed by plain arguments,
// with nothing the shell would read as a second command, a redirect or an
// expansion. An unquoted * ? [ is one too: the hub's shell matches it against
// folders no session may list before the command ever sees it. In quotes it is
// only text.
func freeShell(free []string, cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" || strings.ContainsAny(cmd, shellMeta) || globs(cmd) {
		return false
	}
	for _, f := range free {
		if f != "" && (cmd == f || strings.HasPrefix(cmd, f+" ")) {
			return true
		}
	}
	return false
}

// globs: cmd holds a * ? or [ outside quotes, or a quote that never closes.
func globs(cmd string) bool {
	var quote rune
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '*' || r == '?' || r == '[':
			return true
		}
	}
	return quote != 0
}

// lsInRoots: a free ls names only paths inside roots. It runs as the hub's
// user, so `ls -la ~/.ssh` (or a bare ls in "/", where a run with no dir
// starts) would list what no session may see. Each path is resolved against
// dir lexically; a ~, a quote or a glob is refused outright, since the shell
// reads them and this does not. Any other command passes.
func lsInRoots(roots []string, cmd, dir string) bool {
	args := strings.Fields(cmd)
	if len(args) == 0 || args[0] != "ls" {
		return true
	}
	paths := []string{}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			paths = append(paths, a)
		} else if strings.HasPrefix(a, "--") || strings.ContainsAny(a, "LH") {
			// Only the named paths are resolved here: -L (with -R) follows a
			// link a session left in data/tmp to anywhere at run time, and a
			// GNU ls on PATH takes the same as --dereference.
			return false
		}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	if dir == "" {
		dir = "/"
	}
	for _, a := range paths {
		if strings.ContainsAny(a, "~'\"*?[") {
			return false
		}
		if !filepath.IsAbs(a) {
			a = filepath.Join(dir, a)
		}
		if !under(roots, filepath.Clean(a)) {
			return false
		}
		// A link inside a root may point anywhere: where it lands must be
		// inside one too.
		if real, err := filepath.EvalSymlinks(a); err == nil && !under(roots, real) {
			return false
		}
	}
	return true
}

func under(roots []string, p string) bool {
	for _, r := range roots {
		if r == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(r); err == nil {
			if p == real || strings.HasPrefix(p, real+"/") {
				return true
			}
		}
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

type Action struct {
	ID          string          `json:"id"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	Project     string          `json:"project"`
	Kind        string          `json:"kind"`
	Title       string          `json:"title"`
	Detail      string          `json:"detail"`
	Gated       bool            `json:"gated"`
	ExecType    string          `json:"exec_type"`
	ExecPayload json.RawMessage `json:"exec_payload"`
	State       string          `json:"state"`
	DecidedAt   *time.Time      `json:"decided_at,omitempty"`
	DecidedVia  string          `json:"decided_via,omitempty"`
	Result      string          `json:"result,omitempty"`
	Error       string          `json:"error,omitempty"`
	// ThreadID is the session that proposed it (lifectl fills it from
	// LIFE_THREAD_ID). The owner's decision goes back into that thread as a
	// message, with their optional note, so the two can go back and forth.
	ThreadID string `json:"thread_id,omitempty"`
	Note     string `json:"note,omitempty"`
	// RunID / MessageID: the run and the reply that proposed it (a backlink
	// like an ask's); Source: who proposed — claude:thread:<id>,
	// claude:job:<name>, lifectl, or app.
	RunID     string `json:"run_id,omitempty"`
	MessageID int64  `json:"message_id,omitempty"`
	Source    string `json:"source,omitempty"`
	// Said: the sentence the push actually spoke when this proposal
	// landed — the proposer's `--say`, or the one the hub wrote when it sent
	// none. Kept ON the card for the same reason an ask keeps it: the
	// approval card is answered from what was heard, so the words heard
	// belong on it. Written on the push path alone, so it always means "this
	// was spoken", never "this would have been" — ungated rows (which never
	// push) are empty.
	Said string `json:"said,omitempty"`
	// Outcomes: the buttons on the card, worded here like an ask's
	// (store/close.go ActionOutcomes) so both surfaces draw one row. A
	// session's proposal is answered through its chat bar —
	// Approve · Deny · Reply each arm it; a job's
	// proposal has no session to talk to, so it is Approve · Deny, decided
	// from the card. Dismiss is not an outcome: it says nothing to anyone.
	Outcomes []store.Outcome `json:"outcomes"`
	// Open / Closed / Folded / Lane: where the proposal stands with the owner
	// (store.ActionStanding) — both clients draw these instead of reading
	// `state` against lists of their own.
	Open   bool   `json:"open"`
	Closed bool   `json:"closed"`
	Folded string `json:"folded,omitempty"`
	Lane   string `json:"lane"`
	Reopen bool   `json:"reopen,omitempty"`
	// Window: when it is owed — now: a proposal waits on the owner the moment it
	// lands (the item's own `win`).
	Window string `json:"window"`
}

// stamp fills what the row's own fields decide: its buttons and its standing.
func (a *Action) stamp() {
	a.Outcomes = store.ActionOutcomes(a.ThreadID != "")
	s := store.ActionStanding(a.State, a.DecidedVia)
	a.Open, a.Closed, a.Folded, a.Lane, a.Reopen = s.Open, s.Closed, s.Folded, s.Lane, s.Reopen
}

// Event: one line of an action's audit trail (proposed → approved/denied →
// ran/failed). Actor is who did it: the proposer's source, decided_via, or
// `hub` for the executor.
type Event struct {
	ID       int64  `json:"id"`
	ActionID string `json:"action_id"`
	TS       string `json:"ts"`
	Event    string `json:"event"`
	Actor    string `json:"actor,omitempty"`
	Note     string `json:"note,omitempty"`
}

type Proposal struct {
	ThreadID    string          `json:"thread_id"`
	RunID       string          `json:"run_id"`
	MessageID   int64           `json:"message_id"`
	Source      string          `json:"source"`
	Project     string          `json:"project"`
	Kind        string          `json:"kind"`
	Title       string          `json:"title"`
	Detail      string          `json:"detail"`
	Gated       *bool           `json:"gated"`
	ExecType    string          `json:"exec_type"`
	ExecPayload json.RawMessage `json:"exec_payload"`
	// Say: what the push should speak when the card lands — one
	// conversational sentence written by the proposing session (`lifectl
	// propose --say`, `lifectl relay --say`), exactly as an ask carries one
	// (notify/voice.go). Empty = the hub speaks spokenApproval instead.
	Say string `json:"say"`
	// Standing: the hub's own routes (land, app ship) set it to the standing
	// approval's words, and the row is filed already approved by it: no
	// proposed moment, no "Please approve" push, no card. Never from JSON
	// (`-`), so a session's POST /actions cannot approve its own proposal.
	Standing string `json:"-"`
}

// Executor runs an approved action's exec. Implementations: shell, claude.
type Executor interface {
	Exec(ctx context.Context, typ string, payload json.RawMessage) (result string, err error)
}

// Notifier is told when a gated proposal needs the owner (nil = no notifications).
// One method on purpose: the hub has one notification, the NEEDS YOU push;
// completions and FYIs are records (the action row, the run row), not pings.
// A notifier that also has `Card(kind, line, say, thread, card string) error` (the
// scheduler does) takes that lane instead — the push then SPEAKS the card's
// own sentence and the hub keeps it on the row (Action.Said).
type Notifier interface {
	NeedsYou(string) error
}

// spokenApproval: what the push says when a proposal lands and the session
// that made it wrote no `--say`. "Please approve: <title>" is a label read by
// a robot; notify.Spoken makes one sentence, the ask first, no id in it.
func spokenApproval(title string) string {
	return notify.Spoken("approval", "", plainSay(title), "")
}

// plainSay: a title as it should be HEARD — markdown marks and the curly
// quotes a relay card wraps a session title in are noise out loud.
func plainSay(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '*', '_', '`', '“', '”', '"', '#':
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

type Queue struct {
	db   *store.DB
	exec Executor
	nfy  Notifier
	mu   sync.Mutex
	// FreeShell: the commands a shell proposal may run without the owner's
	// card (freeShell). main sets read-only ones; nil = every shell run is
	// gated.
	FreeShell []string
	// Repeatable: free commands that may run again within the week with no
	// hold (sameCommand), as a listing does no work twice; nil = every
	// repeat is the owner's to approve.
	Repeatable []string
	// LsRoots: the folders a free ls may name (lsInRoots); nil = none, so
	// every ls is the owner's to approve.
	LsRoots []string
	// SessionTools: the sessions' own tool grant (schedule.json prompt_tools);
	// Checkout: the repo the sessions run in; CloneRoot: the folder holding
	// each session's own clone when sessions run as another user ("" = none).
	// A gated card that names an ops/ script outside the grant and carries no
	// command is refused (unrunnableNamed); nil SessionTools = no check.
	SessionTools []string
	Checkout     string
	CloneRoot    string
	// OnDecided fires after the owner approves/denies a gated action (main relays
	// it into the proposing thread, or starts one). nil = no callback.
	OnDecided func(a Action, approved bool, note string)
	// RelayTarget / Relay: the `relay` exec type — one session's words handed
	// to another session, which only ever happens on an approved card.
	// RelayTarget names the session a proposal addresses (an error = it
	// cannot take one); Relay delivers. A relay inside the free allowance
	// (relayFree) goes straight through (direct); past it, it waits on the
	// owner's card (#268). Hooks, so this package never reads the threads
	// tables. nil = relay is refused.
	RelayTarget func(threadID string) (title string, err error)
	Relay       func(from, to, text, actionID string, direct bool) (result string, err error)
	// RelayTodo: a `todo` relay files the task on the receiver's to-do list
	// instead of steering it, asked by the sender, and wakes the receiver on
	// it with the relay's words (threads.Manager.RelayTodo); returns its
	// number. nil = `todo` is refused.
	RelayTodo func(from, to, title, text string) (id int64, err error)
	// onUncertain / untold: who hears that an action ended `uncertain`, and
	// the ones that did before anyone was listening: closeOrphans runs inside
	// New, before main has the sessions to tell (TellUncertain).
	onUncertain func(a Action)
	untold      []string
}

// Uncertain: a run cut off from outside (the hub restarted under it, or the
// timeout or a signal killed it) may have done all, part or none of its work,
// so it is not `failed` (a clean non-zero exit, nothing to doubt). Running the
// same command again after one may copy or insert twice.
const Uncertain = "uncertain"

// UncertainNote: what the proposing session is told, once, when its action
// ends uncertain.
func UncertainNote(a Action) string {
	why := a.Error
	if why == "" {
		why = "cut off mid-run"
	}
	return fmt.Sprintf("Your proposal %s “%s” did not finish (%s), so its outcome is unknown: it may have run fully, partly or not at all. "+
		"Check what it actually did (files, rows, git log) before you propose it again; an identical command is held for the owner either way.", a.ID, a.Title, why)
}

// TellUncertain sets who hears that an action ended uncertain and tells them
// about every one that did before this (the restart's orphans).
func (q *Queue) TellUncertain(f func(a Action)) {
	q.mu.Lock()
	q.onUncertain = f
	ids := q.untold
	q.untold = nil
	q.mu.Unlock()
	for _, id := range ids {
		q.tellUncertain(id)
	}
}

func (q *Queue) tellUncertain(id string) {
	q.mu.Lock()
	f := q.onUncertain
	if f == nil {
		q.untold = append(q.untold, id)
	}
	q.mu.Unlock()
	if f == nil {
		return
	}
	if a, err := q.Get(id); err == nil {
		f(a)
	}
}

// relayMax: a hand-off is a task, not a transcript.
const relayMax = 4000

// relayPayload: what a `relay` proposal carries. Exactly one mode, so every
// message between sessions says whether it is for now or for later:
//
//	now    a steer: the words reach the receiver at once
//	todo   an open to-do on the receiver's list, the words delivered with
//	       it: taken when their turn in hand ends, at once if idle
type relayPayload struct {
	To   string `json:"to"`
	Text string `json:"text"`
	Now  bool   `json:"now,omitempty"`
	// Todo: the title of the to-do the hub files on the receiver's list
	// (RelayTodo), so the hand-off is a row both sides can see.
	Todo string `json:"todo,omitempty"`
}

// relayTodoMax: a relayed to-do's title, one short line.
const relayTodoMax = 80

// relayModeHelp: the refusal for a relay with no mode, or two.
const relayModeHelp = "relay: say which it is, exactly one: `--now` (a steer, read at once) or `--todo \"title\"` (an open to-do on their list, taken when their turn in hand ends)"

// relayCard checks a relay proposal and writes its card. The title and detail
// are the hub's, never the proposer's: what the owner approves is exactly what is
// delivered, to exactly the session named. The proposer's own detail rides
// underneath as the reason.
func (q *Queue) relayCard(p *Proposal) error {
	if q.RelayTarget == nil || q.Relay == nil {
		return errors.New("relay is not wired on this hub")
	}
	from := strings.TrimSpace(p.ThreadID)
	if from == "" {
		return errors.New("relay: only a session can hand a task to another session (thread_id required)")
	}
	var rp relayPayload
	if err := json.Unmarshal(p.ExecPayload, &rp); err != nil {
		return errors.New("relay: need {to, text}")
	}
	rp.To, rp.Text, rp.Todo = strings.TrimSpace(rp.To), strings.TrimSpace(rp.Text), strings.TrimSpace(rp.Todo)
	switch {
	case rp.To == "" || rp.Text == "":
		return errors.New("relay: need {to, text}")
	case rp.Now == (rp.Todo != ""):
		return errors.New(relayModeHelp)
	case rp.Todo != "" && q.RelayTodo == nil:
		return errors.New("relay: a to-do with a relay is not wired on this hub")
	case strings.Contains(rp.Todo, "\n") || len([]rune(rp.Todo)) > relayTodoMax:
		return fmt.Errorf("relay: --todo is the to-do's title, one line of at most %d characters; the relay text is the task", relayTodoMax)
	case rp.To == from:
		return errors.New("relay: that is this session — use `lifectl prompt`")
	case len(rp.Text) > relayMax:
		return fmt.Errorf("relay: text is %d characters, the limit is %d — hand over the task, not the transcript", len(rp.Text), relayMax)
	}
	title, err := q.RelayTarget(rp.To)
	if err != nil {
		return fmt.Errorf("relay: %v", err)
	}
	why := strings.TrimSpace(p.Detail)
	p.Title = truncate("Send to the session “"+title+"”", 120)
	if rp.Todo != "" {
		p.Title = truncate("Put on the to-do list of “"+title+"”: "+rp.Todo, 120)
	}
	p.Detail = rp.Text
	if why != "" {
		p.Detail += "\n\nWhy: " + why
	}
	p.ExecPayload, _ = json.Marshal(rp)
	return nil
}

func (q *Queue) relay(a Action) (string, error) {
	var rp relayPayload
	if err := json.Unmarshal(a.ExecPayload, &rp); err != nil || rp.To == "" || rp.Text == "" {
		return "", errors.New("relay: need {to, text}")
	}
	if rp.Todo == "" {
		if q.Relay == nil {
			return "", errors.New("relay is not wired on this hub")
		}
		return q.Relay(a.ThreadID, rp.To, rp.Text, a.ID, a.DecidedVia == "auto")
	}
	// A to-do is not a steer: the receiver's turn in hand runs on, and the
	// item opens the next one.
	if q.RelayTodo == nil {
		return "", errors.New("relay: a to-do with a relay is not wired on this hub")
	}
	n, err := q.RelayTodo(a.ThreadID, rp.To, rp.Todo, rp.Text)
	if err != nil {
		return "", fmt.Errorf("relay: no to-do was filed: %v", err)
	}
	return fmt.Sprintf("Filed as to-do %d on their list, not steered in: they take it when their turn in hand ends, at once if idle. That topic is theirs now: they tell the owner the outcome.", n), nil
}

// The free-relay allowance (#268): sessions handing each other work is the
// point of the team, so a relay inside both limits is delivered at once with
// no card, and its action row stays as the record of who handed what to
// whom. The first one past either limit is the owner's approval card, saying
// which limit, so a runaway exchange stops at their tap.
const (
	relayFreePerPair = 50  // between two sessions, either direction, in 24 h
	relayFreePerDay  = 800 // across the hub, in 24 h
)

// relayMu: held from relayFree's count to the write that makes the relay
// counted (Propose's insert, ReleaseHeld's decide), so two relays at the
// last free place cannot both pass. It is taken before q.mu, never while
// q.mu is held.
var relayMu sync.Mutex

// relayFree: whether a relay from → to goes straight through, and if not,
// the limit it hit (written on the card so the owner sees why they are asked).
// The caller holds relayMu.
func (q *Queue) relayFree(from, to string) (bool, string) {
	since := ts(time.Now().Add(-24 * time.Hour))
	var pair, all int
	// Free = filed free (actions.decided_via) or released by ReleaseHeld
	// (items.resolved_by): both went out without the owner's tap. Each counts
	// from when it went out: a free one when it was filed, a released one when
	// it was released. A held relay keeps its old created_at, so counting by
	// that would never count a released one in the new window, and the whole
	// backlog would go in one tick.
	err := q.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM((a.thread_id=? AND json_extract(a.exec_payload,'$.to')=?) OR (a.thread_id=? AND json_extract(a.exec_payload,'$.to')=?)),0)
		FROM actions a LEFT JOIN items i ON i.id=a.id AND i.src='action'
		WHERE a.exec_type='relay' AND (a.decided_via='auto' OR i.resolved_by='auto')
		AND (CASE WHEN a.decided_via='auto' THEN a.created_at ELSE COALESCE(i.resolved_at, a.created_at) END)>=?`, from, to, to, from, since).Scan(&all, &pair)
	switch {
	case err != nil:
		// A count that failed is not a count of 0: the relay is the owner's
		// card.
		log.Printf("actions: relay allowance: %v", err)
		return false, "the hub could not count today's messages"
	case pair >= relayFreePerPair:
		return false, fmt.Sprintf("these two sessions have sent each other %d messages in 24 hours, the free limit", pair)
	case all >= relayFreePerDay:
		return false, fmt.Sprintf("sessions have sent each other %d messages in 24 hours, the free limit", all)
	}
	return true, ""
}

// ReleaseHeld sends every relay still waiting on the owner's card that the
// allowance would let through now (the 24 h window moved on), oldest first,
// and its card leaves the board. Returns how many went.
func (q *Queue) ReleaseHeld() int {
	rows, err := q.db.Query(`SELECT a.id, a.thread_id, a.exec_payload, a.detail FROM actions a JOIN items i ON i.id=a.id AND i.src='action'
		WHERE a.exec_type='relay' AND i.state='proposed' ORDER BY a.created_at`)
	if err != nil {
		return 0
	}
	type held struct{ id, from, to, payload, detail string }
	var hs []held
	for rows.Next() {
		var h held
		var from sql.NullString
		if rows.Scan(&h.id, &from, &h.payload, &h.detail) != nil {
			continue
		}
		var rp relayPayload
		json.Unmarshal([]byte(h.payload), &rp)
		h.from, h.to = from.String, rp.To
		hs = append(hs, h)
	}
	rows.Close()
	n := 0
	for _, h := range hs {
		// A repeat of a relay cut off mid-run waits on the owner's card, room
		// or not: its own card's "Same command as" line marks it, so the hold
		// does not lapse when sameCommand's 7-day look-back moves past the run.
		if strings.Contains(h.detail, "\n\nSame command as ") || q.sameCommand("", "relay", h.from, json.RawMessage(h.payload)) != "" {
			continue
		}
		if q.releaseOne(h.id, h.from, h.to) {
			n++
		}
	}
	return n
}

// releaseOne sends one held relay if the allowance has room, the count and
// the decision under relayMu so a relay filed meanwhile cannot take the same
// place.
func (q *Queue) releaseOne(id, from, to string) bool {
	relayMu.Lock()
	defer relayMu.Unlock()
	if free, _ := q.relayFree(from, to); !free {
		return false
	}
	_, err := q.decide(id, true, "auto", "inside the free allowance now", false)
	return err == nil
}

// Schema: the proposal queue. Append an ALTER to add a column (store/migrate.go).
var Schema = []string{
	`CREATE TABLE IF NOT EXISTS actions (
		id TEXT PRIMARY KEY,
		created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		project TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL,            -- money | delete | contact | share | commit | other
		title TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '',
		gated INTEGER NOT NULL,        -- 1 = needs the owner's approval
		exec_type TEXT NOT NULL,       -- none | shell | claude | imessage
		exec_payload TEXT NOT NULL DEFAULT '{}',
		state TEXT NOT NULL,           -- proposed | approved | denied | running | done | failed
		decided_at TEXT, decided_via TEXT,
		result TEXT, error TEXT,
		notified_at TEXT)`,
	`CREATE INDEX IF NOT EXISTS actions_state ON actions(state, created_at)`,
	// thread_id: the session that proposed it; note: the owner's words with their decision.
	`ALTER TABLE actions ADD COLUMN thread_id TEXT`,
	`ALTER TABLE actions ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
	// The backlink asks already have (run + reply that
	// raised it), who proposed it, and an audit trail like ask_events.
	`ALTER TABLE actions ADD COLUMN run_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE actions ADD COLUMN message_id INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE actions ADD COLUMN source TEXT NOT NULL DEFAULT ''`,
	`CREATE TABLE IF NOT EXISTS action_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		action_id TEXT NOT NULL, ts TEXT NOT NULL,
		event TEXT NOT NULL, actor TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '')`,
	`CREATE INDEX IF NOT EXISTS action_events_action ON action_events(action_id, id)`,
	// said: the words the push SPOKE for this proposal. The same column asks
	// have, for the same reason — otherwise the only copy of what was heard
	// is the APNs payload, which keeps nothing.
	`ALTER TABLE actions ADD COLUMN said TEXT NOT NULL DEFAULT ''`,
	// items: a proposal's card — title, detail, state, the decision, the
	// words it spoke — moves to the one table of what reaches the owner
	// (store.ItemsSchema). `actions` stays as the run
	// record under the same id (project, gate, exec, result, error); its
	// state/decided_*/note/said columns are frozen from here on. The trail's
	// event words become state moves (ran = done, reopened = proposed), each
	// from the state the one before it left.
	`INSERT OR IGNORE INTO items (id,src,created_at,updated_at,title,detail,kind,state,thread_id,run_id,message_id,source,said,resolved_at,resolved_by,resolution)
	SELECT id,'action',created_at,updated_at,title,detail,kind,state,thread_id,run_id,message_id,source,said,decided_at,decided_via,note FROM actions ORDER BY created_at;
INSERT INTO item_events (item_id,ts,actor,from_state,to_state,note)
	SELECT action_id,ts,actor,COALESCE(LAG(st) OVER (PARTITION BY action_id ORDER BY id),''),st,note FROM
	(SELECT id,action_id,ts,actor,note,CASE event WHEN 'ran' THEN 'done' WHEN 'reopened' THEN 'proposed' ELSE event END AS st FROM action_events) ORDER BY id;
UPDATE items SET ` + store.ItemStampSet + ` WHERE src='action';`,
	// pgid: the process group of a running shell or claude action (runShell),
	// so the next hub can stop one the last hub left going (#205; sched's
	// runs.pgid is the same idea).
	`ALTER TABLE actions ADD COLUMN pgid INTEGER NOT NULL DEFAULT 0`,
}

// setState is the ONE writer of a proposal's state: move is the item's own
// write (with its guard), run the run record's (same transaction), and the
// move is appended to item_events. action_events stays the run's audit trail
// (q.event), in its own words. moved = the guard held.
func (q *Queue) setState(id, by, note string, move store.Stmt, run ...store.Stmt) (bool, error) {
	return store.ItemLog.MoveWith(q.db, id, by, note, false, time.Now(), move, run...)
}

func stmt(query string, args ...any) store.Stmt { return store.Stmt{Q: query, Args: args} }

func New(db *store.DB, exec Executor, nfy Notifier) *Queue {
	if _, err := db.Migrate("items", store.ItemsSchema); err != nil {
		log.Printf("actions: migrate items: %v", err)
	}
	if _, err := db.Migrate("actions", Schema); err != nil {
		log.Printf("actions: migrate: %v", err)
	}
	q := &Queue{db: db, exec: exec, nfy: nfy}
	q.closeOrphans()
	return q
}

// closeOrphans closes every action still 'running' at startup: the hub that
// was reading its command is gone, so nothing will ever record its result.
// It ends `uncertain`, not `failed` (nobody knows how far it got), and the
// session that proposed it is told so (TellUncertain). The command runs in
// its own process group, which outlives a hub restart, so the group is
// killed first: uncertain then means stopped, never "maybe still going"
// beside an approved retry (#205). A pgid number outlives its group, so only
// a run younger than runTimeout is touched (sched.killOrphans).
func (q *Queue) closeOrphans() {
	rows, err := q.db.Query(`SELECT i.id, i.updated_at, COALESCE(a.pgid,0) FROM items i LEFT JOIN actions a ON a.id=i.id WHERE i.src='action' AND i.state='running'`)
	if err != nil {
		log.Printf("actions: orphans: %v", err)
		return
	}
	var ids []string
	groups := map[string]int{}
	for rows.Next() {
		var id, at string
		var pgid int
		if rows.Scan(&id, &at, &pgid) == nil {
			ids = append(ids, id)
			if started, err := time.Parse(time.RFC3339Nano, at); err == nil && pgid > 0 && time.Since(started) < runTimeout+shellGrace {
				groups[id] = pgid
			}
		}
	}
	rows.Close()
	const why = "hub restarted mid-run"
	for _, id := range ids {
		if pgid := groups[id]; pgid > 0 && syscall.Kill(-pgid, 0) == nil {
			if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil {
				log.Printf("actions: orphan %s: killing group %d: %v", id, pgid, err)
			} else {
				log.Printf("actions: %s outlived the last hub; group %d killed", id, pgid)
			}
		}
		now := ts(time.Now())
		moved, err := q.setState(id, "hub", why,
			stmt(`UPDATE items SET state=?, updated_at=? WHERE id=? AND src='action' AND state='running'`, Uncertain, now, id),
			stmt(`UPDATE actions SET error=?, updated_at=? WHERE id=?`, why, now, id),
			eventStmt(id, Uncertain, "hub", why))
		if err != nil {
			log.Printf("actions: orphan %s: %v", id, err)
			continue
		}
		if moved {
			q.tellUncertain(id)
		}
	}
	sweepOutputs(time.Now().Add(-runTimeout - shellGrace))
}

// sweepOutputs removes the output files of runs a dead hub left behind
// (runShell removes its own only on return): one could hold a secret the
// command printed. Only files last written before `before`, so a run another
// hub on this machine still has going keeps its file.
func sweepOutputs(before time.Time) {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "life-action-*.out"))
	for _, p := range old {
		if st, err := os.Stat(p); err == nil && st.ModTime().Before(before) {
			os.Remove(p)
		}
	}
}

// ResumeApproved starts every action left 'approved' at startup. Decide
// commits the approval and only then does run claim it (approved → running),
// so a hub that stopped between the two (a restart right after the owner's
// tap, or a failed read in run) left a row the owner said yes to that
// nothing would ever run, shown open on the board as approved, and
// closeOrphans looks only at 'running'. Nothing of it ran, so this is not
// uncertain: it runs now, and run's claim keeps a second start from running
// it twice. main calls it once the relay hooks are set, since a relay needs
// them (life-distributable#59).
func (q *Queue) ResumeApproved() int {
	rows, err := q.db.Query(`SELECT id FROM items WHERE src='action' AND state='approved'`)
	if err != nil {
		log.Printf("actions: resume approved: %v", err)
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		log.Printf("actions: %s was approved but never started; running it now", id)
		go q.run(id)
	}
	return len(ids)
}

// cutOff: the run was stopped from outside (its context ran out, the
// 30-minute timeout, or a signal ended it: "signal: killed", "signal:
// terminated") rather than exiting on its own.
func cutOff(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx.Err() != nil {
		return true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return !ee.Exited()
	}
	return false
}

// sameCommand: the line a proposal's card gets when the very same command
// (kind, exec type, payload) ended done or uncertain in the last 7 days,
// "Same command as <id> (<state> <day>)", or "". Such a proposal is held for
// the owner whatever its kind: running it again may do the work twice.
// A relay (from = its sender) is matched only on an uncertain one from the
// same sender with the same words: the same words sent again after one that
// finished done are an ordinary message and stay free, but after a run that
// was cut off they may be a second copy, as UncertainNote warns.
func (q *Queue) sameCommand(kind, typ, from string, payload json.RawMessage) string {
	if typ == "none" {
		return ""
	}
	// Compared minified on both sides, so spacing is not a different command.
	norm := string(payload)
	var c bytes.Buffer
	if json.Compact(&c, payload) == nil {
		norm = c.String()
	}
	var id, state, at string
	since := ts(time.Now().Add(-7 * 24 * time.Hour))
	var err error
	if typ == "relay" {
		err = q.db.QueryRow(`SELECT i.id, i.state, i.updated_at`+joined+`WHERE r.exec_type='relay' AND r.thread_id=?
			AND (CASE WHEN json_valid(r.exec_payload) THEN json(r.exec_payload) ELSE r.exec_payload END)=?
			AND i.state=? AND i.updated_at>=? ORDER BY i.updated_at DESC LIMIT 1`,
			from, norm, Uncertain, since).Scan(&id, &state, &at)
	} else {
		err = q.db.QueryRow(`SELECT i.id, i.state, i.updated_at`+joined+`WHERE r.kind=? AND r.exec_type=?
			AND (CASE WHEN json_valid(r.exec_payload) THEN json(r.exec_payload) ELSE r.exec_payload END)=?
			AND i.state IN ('done',?) AND i.updated_at>=? ORDER BY i.updated_at DESC LIMIT 1`,
			kind, typ, norm, Uncertain, since).Scan(&id, &state, &at)
	}
	if err != nil {
		return ""
	}
	t, _ := time.Parse(time.RFC3339Nano, at)
	return fmt.Sprintf("Same command as %s (%s %s)", id, state, store.Day(t))
}

// SetThread records the session that took an action on — the one started to
// carry out a proposal a scheduled job made outside any session — so the
// owner's later notes on it have somewhere to go.
func (q *Queue) SetThread(id, threadID string) error {
	_, err := q.db.Exec(`UPDATE items SET thread_id=?, updated_at=? WHERE id=? AND src='action'`, threadID, ts(time.Now()), id)
	return err
}

// newID: the stamped form, `YYYYMMDD-HHMMSS-<hex>` — the stamp is the prefix.
func newID() string { return store.NewID(time.Now().UTC().Format("20060102-150405")) }

var validExec = map[string]bool{"none": true, "shell": true, "claude": true, "relay": true}

// bidiControl finds a Unicode direction control (the "Trojan Source" set:
// U+061C, U+200E/F, U+202A..E, U+2066..9) or a Unicode tag character
// (U+E0000..E007F) in an exec payload, JSON-escaped or raw. The approval
// cards draw the payload as text and keep these as is, so a command can read
// on the card in another order than the shell runs it, and a tag character
// draws as nothing, so a claude payload could carry a sentence the card
// never shows while the model reads it.
func bidiControl(raw json.RawMessage) (rune, bool) {
	s := string(raw)
	var v any
	if json.Unmarshal(raw, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			s += string(b) // decoded: \u escapes become the rune
		}
	}
	for _, r := range s {
		switch {
		case r == 0x061C, r == 0x200E, r == 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069,
			r >= 0xE0000 && r <= 0xE007F:
			return r, true
		}
	}
	return 0, false
}

// dupKey finds an object key that appears twice in an exec payload, at any
// depth, matching the way Go's decoder does (case-folded: "cmd" and "CMD" are
// one field to it). Go keeps the last value and the phone's decoder the
// first, so {"cmd":"echo shown","cmd":"rm ..."} can read as one command on
// the card while another runs.
func dupKey(raw json.RawMessage) (string, bool) {
	type frame struct {
		obj, wantKey bool
		keys         map[string]bool
	}
	var stack []*frame
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		t, err := dec.Token()
		if err != nil {
			return "", false // a bad payload fails where it is decoded
		}
		var top *frame
		if n := len(stack); n > 0 {
			top = stack[n-1]
		}
		if top != nil && top.obj && top.wantKey {
			if k, ok := t.(string); ok {
				f := strings.ToLower(strings.ToUpper(k))
				if top.keys[f] {
					return k, true
				}
				top.keys[f] = true
				top.wantKey = false
				continue
			}
		}
		switch t {
		case json.Delim('{'):
			stack = append(stack, &frame{obj: true, wantKey: true, keys: map[string]bool{}})
			continue
		case json.Delim('['):
			stack = append(stack, &frame{})
			continue
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
		if n := len(stack); n > 0 && stack[n-1].obj {
			stack[n-1].wantKey = true
		}
	}
}

// opsCommand: an ops/ script and its plain arguments as a card's text names
// it ("bash ops/backup.sh put <file> <dest>").
var opsCommand = regexp.MustCompile(`(?:bash\s+)?(?:/[\w.-]+)*/?\bops/[\w.-]+\.(?:sh|py|js)(?:[ \t]+[^\s;|&<>` + "`" + `'"()]+)*`)

// unrunnableNamed: the first ops/ command the text names that the sessions'
// own tools cannot run, or "". An exec none card is carried out by the
// session that wrote it once the owner approves; one naming a script its
// grant does not hold dead-ends there, and the Approve runs nothing.
func (q *Queue) unrunnableNamed(text string) string {
	if q.SessionTools == nil {
		return ""
	}
	for _, m := range opsCommand.FindAllString(text, -1) {
		if !sessionCanRun(q.SessionTools, q.Checkout, q.CloneRoot, m) {
			return strings.TrimSpace(m)
		}
	}
	return ""
}

// sessionCanRun: cmd matches a Bash(p:*) or Bash(p) grant, as written, with
// the checkout's path (or a session clone's) dropped, or with its "bash "
// dropped or added.
func sessionCanRun(tools []string, checkout, cloneRoot, cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	forms := []string{cmd}
	if checkout != "" {
		forms = append(forms, strings.ReplaceAll(cmd, strings.TrimRight(checkout, "/")+"/", ""))
	}
	if cloneRoot != "" {
		root := strings.TrimRight(cloneRoot, "/") + "/"
		f := cmd
		for {
			i := strings.Index(f, root)
			if i < 0 {
				break
			}
			rest := f[i+len(root):]
			j := strings.Index(rest, "/")
			if j < 0 {
				break
			}
			f = f[:i] + rest[j+1:]
		}
		forms = append(forms, f)
	}
	for _, f := range append([]string(nil), forms...) {
		forms = append(forms, strings.TrimPrefix(f, "bash "), "bash "+strings.TrimPrefix(f, "bash "))
	}
	for _, t := range tools {
		if !strings.HasPrefix(t, "Bash(") || !strings.HasSuffix(t, ")") {
			continue
		}
		p := strings.TrimSuffix(strings.TrimPrefix(t, "Bash("), ")")
		prefix := strings.HasSuffix(p, ":*")
		p = strings.TrimSuffix(p, ":*")
		for _, f := range forms {
			if f == p || (prefix && strings.HasPrefix(f, p+" ")) {
				return true
			}
		}
	}
	return false
}

// Propose records an action. Ungated actions run immediately (async).
func (q *Queue) Propose(p Proposal) (Action, error) {
	if k, ok := dupKey(p.ExecPayload); ok {
		return Action{}, fmt.Errorf("exec_payload has the key %q twice (or in another case): the card and the runner would read different values; send it once", k)
	}
	if p.ExecType == "relay" {
		if err := q.relayCard(&p); err != nil {
			return Action{}, err
		}
	}
	if strings.TrimSpace(p.Title) == "" {
		return Action{}, errors.New("title required")
	}
	// One spelling of a kind: gatedKinds["Money"] was false, so "Money" filed
	// ungated.
	if p.Kind = strings.ToLower(strings.TrimSpace(p.Kind)); p.Kind == "" {
		p.Kind = "other"
	}
	if p.ExecType == "" {
		p.ExecType = "none"
	}
	if !validExec[p.ExecType] {
		return Action{}, fmt.Errorf("bad exec_type %q", p.ExecType)
	}
	if len(p.ExecPayload) == 0 {
		p.ExecPayload = json.RawMessage("{}")
	}
	if r, ok := bidiControl(p.ExecPayload); ok {
		return Action{}, fmt.Errorf("exec_payload holds an invisible character (U+%04X, a direction control or a Unicode tag): the card would show something other than what runs; retype it without one", r)
	}
	gated := gatedKinds[p.Kind]
	if p.Gated != nil && *p.Gated {
		gated = true
	}
	relayLocked := false
	if p.ExecType == "relay" {
		// The allowance decides, whatever kind and gated say: inside it the
		// words go straight through; past it, the owner's card, saying which
		// limit. relayMu is held from the count to the insert below, so two
		// relays at the last free place cannot both be counted under it.
		relayMu.Lock()
		defer func() {
			if relayLocked {
				relayMu.Unlock()
			}
		}()
		relayLocked = true
		var rp relayPayload
		json.Unmarshal(p.ExecPayload, &rp)
		free, why := q.relayFree(p.ThreadID, rp.To)
		gated = !free
		if !free {
			p.Detail += "\n\nAsked because " + why + "."
		}
	}
	repeatable := false
	switch p.ExecType {
	case "claude":
		var cp struct {
			Prompt string `json:"prompt"`
		}
		json.Unmarshal(p.ExecPayload, &cp)
		if strings.TrimSpace(cp.Prompt) == "" {
			return Action{}, errors.New(`a claude card needs {"project":"…","prompt":"…"} in the payload`)
		}
		gated = true
	case "shell":
		var sp struct {
			Cmd string `json:"cmd"`
			Dir string `json:"dir"`
		}
		json.Unmarshal(p.ExecPayload, &sp)
		// Found here, not after the owner's Approve: a card with no
		// command, or one run in "/" because it named no dir (relative
		// ops/ paths not found), could only fail.
		if strings.TrimSpace(sp.Cmd) == "" {
			return Action{}, errors.New(`a shell card needs its command in the payload: --payload '{"cmd":"…","dir":"…"}' (words after the flags are not read)`)
		}
		if sp.Dir == "" && q.Checkout != "" {
			sp.Dir = q.Checkout
			p.ExecPayload, _ = json.Marshal(map[string]string{"cmd": sp.Cmd, "dir": sp.Dir})
		}
		if !freeShell(q.FreeShell, sp.Cmd) || !lsInRoots(q.LsRoots, sp.Cmd, sp.Dir) {
			gated = true
		} else {
			repeatable = freeShell(q.Repeatable, sp.Cmd)
		}
		// Only a card that reaches the owner: a free or standing run fails
		// with no card and the session reads why.
		if gated && strings.TrimSpace(p.Standing) == "" {
			if err := preflight(sp.Cmd, sp.Dir); err != nil {
				return Action{}, err
			}
		}
	}
	if gated && p.ExecType == "none" {
		if cmd := q.unrunnableNamed(p.Title + "\n" + p.Detail); cmd != "" {
			return Action{}, fmt.Errorf("this card names `%s`, which a session cannot run itself, and carries no command: approving an exec none card hands it back to you to carry out, so the owner's Approve would do nothing. Put the command on the card instead: --exec shell --payload '{\"cmd\":\"%s\",\"dir\":\"<the checkout>\"}', so Approve runs it", cmd, cmd)
		}
	}
	// A retry of a command that already ran, or may have, is the owner's to
	// approve: the card says which run it repeats. A Repeatable free command
	// runs again.
	if same := q.sameCommand(p.Kind, p.ExecType, strings.TrimSpace(p.ThreadID), p.ExecPayload); same != "" && !repeatable {
		p.Detail = strings.TrimRight(p.Detail, "\n") + "\n\n" + same
		gated = true
	}
	now := time.Now().UTC()
	a := Action{ID: newID(), CreatedAt: now, UpdatedAt: now, Project: p.Project, Kind: p.Kind, Title: p.Title,
		Detail: p.Detail, Gated: gated, ExecType: p.ExecType, ExecPayload: p.ExecPayload, State: "proposed", ThreadID: strings.TrimSpace(p.ThreadID),
		RunID: strings.TrimSpace(p.RunID), MessageID: p.MessageID, Source: strings.TrimSpace(p.Source)}
	if a.Source == "" && a.ThreadID != "" {
		a.Source = "claude:thread:" + a.ThreadID
	}
	standing := strings.TrimSpace(p.Standing)
	if !gated || standing != "" {
		a.State = "approved"
		a.DecidedVia = "auto"
		if standing != "" {
			a.DecidedVia = "standing"
		}
		a.DecidedAt = &now
	}
	a.stamp()
	// The item is the card; the run record keeps the proposal whole (its own
	// state and decision are the record as filed, never updated).
	// The trail's rows go in the same transaction as the row, so a reader
	// never sees approved before its approved line.
	side := []store.Stmt{
		stmt(`INSERT INTO actions (id,created_at,updated_at,project,kind,title,detail,gated,exec_type,exec_payload,state,decided_at,decided_via,thread_id,run_id,message_id,source)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			a.ID, ts(a.CreatedAt), ts(a.UpdatedAt), a.Project, a.Kind, a.Title, a.Detail, b2i(a.Gated), a.ExecType, string(a.ExecPayload), a.State, tsp(a.DecidedAt), a.DecidedVia, nullStr(a.ThreadID), a.RunID, a.MessageID, a.Source),
		eventStmt(a.ID, "proposed", a.Source, ""),
	}
	switch {
	case standing != "":
		side = append(side, eventStmt(a.ID, "approved", "standing", standing))
	case !gated:
		side = append(side, eventStmt(a.ID, "approved", "auto", "ungated"))
	}
	_, err := q.setState(a.ID, a.Source, "",
		stmt(`INSERT INTO items (id,src,created_at,updated_at,title,detail,kind,state,thread_id,run_id,message_id,source,resolved_at,resolved_by)
		VALUES (?,'action',?,?,?,?,?,?,?,?,?,?,?,?)`,
			a.ID, ts(a.CreatedAt), ts(a.UpdatedAt), a.Title, a.Detail, a.Kind, a.State, nullStr(a.ThreadID), a.RunID, a.MessageID, a.Source, tsp(a.DecidedAt), nullStr(a.DecidedVia)),
		side...)
	if relayLocked {
		// The row is in, so the next count sees it.
		relayMu.Unlock()
		relayLocked = false
	}
	if err != nil {
		return Action{}, err
	}
	if gated && standing == "" {
		if q.nfy != nil {
			// Spoken aloud: the verb first, no id to read out.
			msg := fmt.Sprintf("Please approve: %s\n%s", a.Title, truncate(a.Detail, 300))
			// The one push funnel (notify.Card, the lane an ask and a calendar
			// nag take too): a proposal is a card, so it speaks its own
			// sentence instead of the "Needs you" label, and the sentence is
			// kept on the row. A notifier without that lane still gets the
			// label push and stores nothing — `said` means spoken.
			say := strings.TrimSpace(p.Say)
			if say == "" {
				say = spokenApproval(a.Title)
			}
			if said, err := notify.Card(q.nfy, "approval", msg, say, a.ThreadID, a.ID); err != nil {
				log.Printf("notify: %v", err)
			} else if said != "" {
				a.Said = said
				q.db.Exec(`UPDATE items SET said=? WHERE id=?`, said, a.ID)
				q.db.Exec(`UPDATE actions SET notified_at=? WHERE id=?`, ts(time.Now()), a.ID)
			} else {
				q.db.Exec(`UPDATE actions SET notified_at=? WHERE id=?`, ts(time.Now()), a.ID)
			}
		}
	} else {
		go q.run(a.ID)
	}
	return a, nil
}

// Decide approves or denies a gated action. via = "app" | "web" | "cli".
// note is the owner's optional message to the proposing session ("yes, but only
// the first one"); stored on the action and relayed via OnDecided.
func (q *Queue) Decide(id string, approve bool, via, note string) (Action, error) {
	return q.decide(id, approve, via, note, true)
}

// DecideQuiet is Decide without the OnDecided relay: for a decision that
// arrived ON a prompt to the proposing session (threads.Manager.DecideAction),
// where the prompt itself is the relay. A row already in the asked-for state
// is left alone (nil error) — /actions/{id}/approve records first and then
// relays through the same prompt, so the second arrival must not be a fault.
func (q *Queue) DecideQuiet(id string, approve bool, via, note string) error {
	open, err := q.CanDecide(id, approve)
	if err != nil || !open {
		return err
	}
	_, err = q.decide(id, approve, via, note, false)
	return err
}

// CanDecide reads, and changes nothing: open = the row is proposed (a decide
// would record it); nil error with !open = already in the asked-for state; an
// error = the row refuses this answer. A prompt with several picks checks them
// all before deciding any, so a refused second pick never leaves the first
// decided with no message to its session.
func (q *Queue) CanDecide(id string, approve bool) (open bool, err error) {
	a, err := q.Get(id)
	if err != nil {
		return false, err
	}
	if a.State == "proposed" {
		return true, nil
	}
	// An approved row moves on to running/done/failed on its own.
	same := a.State == "denied"
	if approve {
		same = a.State == "approved" || a.State == "running" || a.State == "done" || a.State == "failed" || a.State == Uncertain
	}
	if same {
		return false, nil
	}
	return false, fmt.Errorf("action is %s, not proposed", a.State)
}

func (q *Queue) decide(id string, approve bool, via, note string, relay bool) (Action, error) {
	q.mu.Lock()
	a, err := q.Get(id)
	if err != nil {
		q.mu.Unlock()
		return Action{}, err
	}
	if a.State != "proposed" {
		q.mu.Unlock()
		return a, fmt.Errorf("action is %s, not proposed", a.State)
	}
	state := "denied"
	if approve {
		state = "approved"
	}
	now := time.Now().UTC()
	note = strings.TrimSpace(note)
	_, err = q.setState(id, via, note, stmt(`UPDATE items SET state=?, resolved_at=?, resolved_by=?, resolution=?, updated_at=? WHERE id=? AND src='action'`, state, ts(now), via, note, ts(now), id),
		eventStmt(id, state, via, note))
	q.mu.Unlock()
	if err != nil {
		return Action{}, err
	}
	if approve {
		go q.run(id)
	}
	a, err = q.Get(id)
	if err == nil && relay && q.OnDecided != nil {
		q.OnDecided(a, approve, note)
		// A job's proposal has no thread until the callback starts one
		// (SetThread); read again so the caller gets the session to hand
		// off to, as it does for a session's own proposal.
		if a.ThreadID == "" {
			if b, gerr := q.Get(id); gerr == nil {
				a = b
			}
		}
	}
	return a, err
}

// Dismiss is the silent close every card has, for a proposal that went out
// of date unanswered: the proposal leaves the owner's board,
// nothing runs, and the session is not told — so it needs no decider code,
// which guards only what can run. Only a proposed row can be dismissed;
// Reopen puts it back exactly as it was, with the trail showing both.
func (q *Queue) Dismiss(id, via string) (Action, error) {
	return q.move(id, "proposed", "dismissed", "dismissed", via)
}

// Reopen undoes a Dismiss (the folded card's one button).
func (q *Queue) Reopen(id, via string) (Action, error) {
	return q.move(id, "dismissed", "proposed", "reopened", via)
}

func (q *Queue) move(id, from, to, event, via string) (Action, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	a, err := q.Get(id)
	if err != nil {
		return Action{}, err
	}
	if a.State != from {
		return a, fmt.Errorf("action is %s, not %s", a.State, from)
	}
	if _, err := q.setState(id, via, event, stmt(`UPDATE items SET state=?, updated_at=? WHERE id=? AND src='action'`, to, ts(time.Now().UTC()), id), eventStmt(id, event, via, "")); err != nil {
		return Action{}, err
	}
	return q.Get(id)
}

func (q *Queue) run(id string) {
	a, err := q.Get(id)
	if err != nil || a.State != "approved" {
		return
	}
	// Claim it: of two runs racing on one approval, only one moves it on.
	// Nothing to execute goes straight to done.
	to := "running"
	if a.ExecType == "none" {
		to = "done"
	}
	var side []store.Stmt
	if a.ExecType == "none" {
		side = append(side, eventStmt(id, "ran", "hub", ""))
	}
	claimed, err := q.setState(id, "hub", "", stmt(`UPDATE items SET state=?, updated_at=? WHERE id=? AND src='action' AND state='approved'`, to, ts(time.Now()), id), side...)
	if err != nil {
		log.Printf("actions: run %s: %v", id, err)
		return
	}
	if !claimed || a.ExecType == "none" {
		return
	}
	if a.ExecType == "relay" {
		res, err := q.relay(a)
		q.finish(id, res, err, false)
		return
	}
	ctx, cancel := context.WithTimeout(progress.Start(context.Background(), a.ID), runTimeout)
	defer cancel()
	defer progress.End(a.ID)
	ctx = context.WithValue(ctx, startedKey{}, func(pgid int) {
		if _, err := q.db.Exec(`UPDATE actions SET pgid=? WHERE id=?`, pgid, a.ID); err != nil {
			log.Printf("actions: %s pgid not recorded: %v", a.ID, err)
		}
	})
	res, err := q.exec.Exec(ctx, a.ExecType, a.ExecPayload)
	q.finish(id, res, err, cutOff(ctx, err))
}

// runTimeout: how long an approved command may run before it is killed (a
// var so a test can cut one off).
var runTimeout = 30 * time.Minute

// finish records how a run ended: done, failed (it exited with an error), or
// uncertain (cut = it was stopped from outside, so how far it got is unknown).
func (q *Queue) finish(id, res string, err error, cut bool) {
	state, e := "done", ""
	if err != nil {
		state, e = "failed", err.Error()
		if cut {
			state = Uncertain
		}
	}
	now := ts(time.Now())
	// The trail's event is written with the state, in one transaction: written
	// after it, a reader that saw "done" could find no "ran" yet (the
	// intermittent TestEventsAndBacklink failure; 2 in 600 runs).
	ev := eventStmt(id, "ran", "hub", truncate(res, 2000))
	if err != nil {
		ev = eventStmt(id, state, "hub", truncate(e, 2000))
	}
	if _, dbErr := q.setState(id, "hub", truncate(e, 2000),
		stmt(`UPDATE items SET state=?, updated_at=? WHERE id=? AND src='action'`, state, now, id),
		stmt(`UPDATE actions SET result=?, error=?, updated_at=? WHERE id=?`, truncate(res, 20000), e, now, id), ev); dbErr != nil {
		log.Printf("actions: finish %s: %v", id, dbErr)
	}
	if cut {
		q.tellUncertain(id)
	}
}

// Dated: every action whose decided day — else its created day, both local
// (store.Day) — falls in [from, to], as agenda rows: the calendar is the
// "when" view over the same objects the board shows "now". Actor is who
// decided it, else who proposed it.
func (q *Queue) Dated(from, to string) ([]store.Dated, error) {
	// Decided/created instants are stored in UTC (store.TS, fixed width, so
	// string order is time order); the SQL window is padded a day each side
	// and the exact local-day test happens here.
	lo, err := time.ParseInLocation("2006-01-02", from, time.Local)
	if err != nil {
		return nil, errors.New("from must be YYYY-MM-DD")
	}
	hi, err := time.ParseInLocation("2006-01-02", to, time.Local)
	if err != nil {
		return nil, errors.New("to must be YYYY-MM-DD")
	}
	rows, err := q.db.Query(`SELECT `+cols+joined+`WHERE COALESCE(i.resolved_at, i.created_at) >= ? AND COALESCE(i.resolved_at, i.created_at) < ? ORDER BY i.created_at`,
		ts(lo.AddDate(0, 0, -1)), ts(hi.AddDate(0, 0, 2)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Dated{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		// The SQL window is padded a day each side (UTC instants, local days);
		// the row's own day decides whether it is really in range.
		d := Row(a)
		if d.Day < from || d.Day > to {
			continue
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Row projects one proposal into the shared read-model row (store.Dated,
// Phase 5) — the ONE place an action becomes a thing the board bundles or the
// agenda places on a day. Its day is the day it was decided, else the day it
// was proposed; its actor is whoever decided it, else whoever proposed it.
func Row(a Action) store.Dated {
	// …and its TIME is that same instant, not just the day (which would stack
	// every proposal in the calendar's all-day band). A proposal happens at a
	// moment; it belongs at that moment.
	when, actor := a.CreatedAt, a.Source
	if a.DecidedAt != nil {
		when = *a.DecidedAt
		if a.DecidedVia != "" {
			actor = a.DecidedVia
		}
	}
	d := store.Dated{
		// No Detail: a proposal argues its case at length and the agenda row is
		// one line. The board's card reads the whole Action out of Obj instead.
		ID: a.ID, Kind: "action", Ref: "action:" + a.ID, Title: a.Title, State: a.State,
		Day: store.Day(when), At: store.Clock(when), ThreadID: a.ThreadID, Actor: actor, Source: a.Source, RunID: a.RunID,
		// A proposal has no surface of its own: it is answerable wherever it is
		// seen, and the phone's rule is about its *session* running, not it.
		Surface: "any", Window: a.Window, Obj: a,
	}
	// Decided, it is a record: the OWNER's deed when they approved or
	// denied it from one of their surfaces, the hub's when the gate let it through
	// on its own. The verb is what the decider did — Approved even once the
	// action has since run, because the running was the hub's part.
	if a.DecidedAt != nil && a.State != "proposed" {
		d.Did = true
		d.Verb = store.ActionDidVerb(a.State, store.Owner(a.DecidedVia))
	}
	return d
}

// Open: the proposals waiting on the owner's decision, as rows — this table's share
// of store.Items (the list order: List's).
func (q *Queue) Open() ([]store.Dated, error) {
	if q == nil {
		return nil, nil
	}
	acts, err := q.List("proposed", 500)
	if err != nil {
		return nil, err
	}
	out := make([]store.Dated, 0, len(acts))
	for _, a := range acts {
		out = append(out, Row(a))
	}
	return out, nil
}

// event appends one audit line that goes with no state move. Failures are
// logged, never returned. A line that records a state move is eventStmt in
// the move's own transaction instead: if it cannot be written, the state
// does not move either.
func (q *Queue) event(id, event, actor, note string) {
	s := eventStmt(id, event, actor, note)
	if _, err := q.db.Exec(s.Q, s.Args...); err != nil {
		log.Printf("actions: event %s %s: %v", id, event, err)
	}
}

// eventStmt: one row of the trail, for a write that goes with a state move.
func eventStmt(id, event, actor, note string) store.Stmt {
	return stmt(`INSERT INTO action_events (action_id, ts, event, actor, note) VALUES (?,?,?,?,?)`, id, ts(time.Now()), event, actor, note)
}

// Events: the audit trail of one action, oldest first.
func (q *Queue) Events(id string) ([]Event, error) {
	rows, err := q.db.Query(`SELECT id, action_id, ts, event, actor, note FROM action_events WHERE action_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.ActionID, &e.TS, &e.Event, &e.Actor, &e.Note); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// cols / joined: a proposal is its item (i: the card and its decision)
// joined to its run record (r: what runs, and what it returned).
const cols = `i.id,i.created_at,i.updated_at,r.project,i.kind,i.title,i.detail,r.gated,r.exec_type,r.exec_payload,i.state,i.resolved_at,i.resolved_by,
	r.result,r.error,i.thread_id,i.resolution,COALESCE(i.run_id,''),COALESCE(i.message_id,0),i.source,i.said,i.win`

const joined = ` FROM items i JOIN actions r ON r.id=i.id AND i.src='action' `

func (q *Queue) Get(id string) (Action, error) {
	row := q.db.QueryRow(`SELECT `+cols+joined+`WHERE i.id=?`, id)
	return scan(row)
}

// List returns newest first; state="" = all, "open" = proposed|approved|running.
func (q *Queue) List(state string, limit int) ([]Action, error) {
	return q.ListFor(state, "", limit)
}

// ListFor narrows List to one thread's proposals ("" = every thread), so a
// chat reads its own cards instead of the whole queue.
func (q *Queue) ListFor(state, threadID string, limit int) ([]Action, error) {
	where := "WHERE 1=1"
	var args []any
	switch state {
	case "":
	case "open":
		where += " AND i.state IN ('proposed','approved','running')"
	default:
		where += " AND i.state = ?"
		args = append(args, state)
	}
	if threadID != "" {
		where += " AND i.thread_id = ?"
		args = append(args, threadID)
		// A chat never shows the standing approval's work (a landing, a
		// build) unless it went wrong: the session hears the result from
		// ops/land.sh, and the full queue still lists them.
		where += " AND NOT (COALESCE(i.resolved_by,'') = 'standing' AND i.state IN ('approved','running','done'))"
	}
	rows, err := q.db.Query(fmt.Sprintf(`SELECT `+cols+joined+`%s ORDER BY i.created_at DESC LIMIT %d`, where, limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Action{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scan(r scanner) (Action, error) {
	var a Action
	var created, updated string
	var decided, via, res, errS, thr, note, said sql.NullString
	var gated int
	var payload string
	if err := r.Scan(&a.ID, &created, &updated, &a.Project, &a.Kind, &a.Title, &a.Detail, &gated, &a.ExecType, &payload, &a.State, &decided, &via, &res, &errS, &thr, &note, &a.RunID, &a.MessageID, &a.Source, &said, &a.Window); err != nil {
		return Action{}, err
	}
	a.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	a.Gated = gated == 1
	a.ExecPayload = json.RawMessage(payload)
	if decided.Valid {
		t, _ := time.Parse(time.RFC3339Nano, decided.String)
		a.DecidedAt = &t
	}
	a.DecidedVia, a.Result, a.Error = via.String, res.String, errS.String
	a.ThreadID, a.Note, a.Said = thr.String, note.String, said.String
	a.stamp()
	return a, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ts(t time.Time) string { return store.TS(t) }
func tsp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
func truncate(s string, n int) string { return format.Truncate(s, n) }

// NoMCP: the headless runs the hub starts (scheduled jobs, the "claude"
// exec type) connect no MCP server. Without it the CLI connects every
// connector on the owner's account into an unattended run's context.
// Sessions pass the same flags (threads/runner.go).
var NoMCP = []string{"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`}

// ClaudeExecArgs: the headless CLI line for the "claude" exec type.
func ClaudeExecArgs(extra []string) []string {
	args := append([]string{"-p", "--output-format", "json", "--permission-mode", "acceptEdits"}, NoMCP...)
	return append(args, extra...)
}

// DefaultExecutor: shell (bash -c in a dir), claude (headless -p in a
// project dir). Nothing here can contact anyone: contacting others is a
// connector with its own gate.
type DefaultExecutor struct {
	ClaudeBin  string
	ProjectDir func(name string) (string, bool)
	// ClaudeArgs: --model and friends for the "claude" exec type, from the
	// model policy's `job` rule (these run unattended). nil = CLI defaults.
	ClaudeArgs func() []string
}

// shellGrace: slack past runTimeout before an open run's process group is
// taken for someone else's (closeOrphans, sweepOutputs).
var shellGrace = 10 * time.Second

// startedKey: run's hook that records a started command's process group.
type startedKey struct{}

// runShell runs an approved shell command in its own process group.
// CombinedOutput alone waits until every holder of the output pipe closes
// it, and the run timeout killed only bash: a hung child of a compound
// command or a script (`make`, a test, a background watchdog) kept the pipe
// open, so the action stayed "running" for good and was never marked cut
// off. Now the timeout kills the whole group. Unlike a scheduled job
// (sched.runGroup), nothing is killed after a clean exit: an approved start
// script may leave its daemon running.
// The output goes to a file, not a pipe (#205): a pipe the hub closed (after
// bash ended, or at a restart) killed such a daemon, or a command the hub no
// longer read, with SIGPIPE at its next line. The run ends when bash does;
// what a child prints later is not read.
// live (may be nil) also sees the output as it comes: the action's newest
// line on its session (progress.Lines). started (may be nil) is told the
// group once it exists.
func runShell(c *exec.Cmd, live io.Writer, started func(pgid int)) (string, error) {
	f, err := os.CreateTemp("", "life-action-*.out")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	c.Stdout, c.Stderr = f, f
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	if err := c.Start(); err != nil {
		return "", err
	}
	if started != nil {
		started(c.Process.Pid)
	}
	stop, tailed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(tailed)
		tailInto(f.Name(), live, stop)
	}()
	err = c.Wait()
	close(stop)
	<-tailed
	out, rerr := os.ReadFile(f.Name())
	if err == nil {
		err = rerr
	}
	return string(out), err
}

// tailInto copies what is appended to the file at path into w until stop
// closes, then whatever is left.
func tailInto(path string, w io.Writer, stop <-chan struct{}) {
	if w == nil {
		return
	}
	r, err := os.Open(path)
	if err != nil {
		return
	}
	defer r.Close()
	for {
		io.Copy(w, r)
		select {
		case <-stop:
			io.Copy(w, r)
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// preflight: what a shell card would fail on the moment it ran, told to the
// session before the card reaches the owner: a command bash cannot parse, a
// dir that is not there, and a script it names (`bash x.sh`,
// `ops/py.sh x.py`) that is missing or does not parse. A path holding $, ~
// or a quote is the shell's to read and is left alone.
func preflight(cmd, dir string) error {
	if out, err := exec.Command("/bin/bash", "-n", "-c", cmd).CombinedOutput(); err != nil {
		return fmt.Errorf("the command does not parse in bash, so the owner's Approve would only fail: %s", strings.TrimSpace(string(out)))
	}
	if dir != "" {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return fmt.Errorf("dir %s is not a folder on the hub's Mac", dir)
		}
	}
	resolve := func(p string) (string, bool) {
		if p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, "$~'\"`*?") {
			return "", false
		}
		if !filepath.IsAbs(p) {
			if dir == "" {
				return "", false
			}
			p = filepath.Join(dir, p)
		}
		return p, true
	}
	missing := func(p string) error {
		return fmt.Errorf("%s is not there (dir %q), so the owner's Approve would only fail; write it first or fix the path", p, dir)
	}
	f := strings.Fields(cmd)
	for i := 0; i+1 < len(f); i++ {
		switch w := f[i]; {
		case w == "bash" || w == "sh" || w == "/bin/bash" || w == "/bin/sh":
			p, ok := resolve(f[i+1])
			if !ok {
				continue
			}
			if _, err := os.Stat(p); err != nil {
				return missing(p)
			}
			if n, bad := syntaxLine(p, "/bin/bash", "-n", p); bad {
				return fmt.Errorf("%s does not parse in bash (line %d), so the owner's Approve would only fail", p, n)
			}
		case strings.HasSuffix(w, "py.sh") && strings.HasSuffix(f[i+1], ".py"):
			sh, ok := resolve(w)
			if !ok {
				continue
			}
			if _, err := os.Stat(sh); err != nil {
				return missing(sh)
			}
			p := filepath.Join(filepath.Dir(sh), f[i+1])
			if _, err := os.Stat(p); err != nil {
				return missing(p)
			}
			// The interpreter compiles it and runs nothing: a fixed program,
			// the path an argument, -I so no ast.py beside the hub's cwd or
			// on PYTHONPATH is imported in its place.
			if py, err := exec.LookPath("python3"); err == nil {
				if n, bad := syntaxLine(p, py, "-I", "-c", pyParse, p); bad {
					return fmt.Errorf("%s does not parse in python (line %d), so the owner's Approve would only fail", p, n)
				}
			}
		}
	}
	return nil
}

const pyParse = "import ast,sys\ntry: ast.parse(open(sys.argv[1],'rb').read(),'x')\nexcept SyntaxError as e: print(e.lineno or 0); sys.exit(1)"

var lineNo = regexp.MustCompile(`line (\d+)`)

// syntaxLine: a parse-only check, run as the hub's user, on a file a session
// names; bad when it fails. Only the line number comes back, never the
// checker's words: those quote the failing line, so a session could read a
// file it cannot open itself, one line per card. A FIFO, device or file over
// 1 MB is not read (a FIFO would hold the propose call open for good), and a
// checker still going after 5 s is killed.
func syntaxLine(p, name string, args ...string) (int, bool) {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err == nil || ctx.Err() != nil {
		return 0, false
	}
	n := 0
	if m := lineNo.FindSubmatch(out); m != nil {
		n, _ = strconv.Atoi(string(m[1]))
	} else {
		n, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	return n, true
}

func envGet(env []string, k string) string {
	v := ""
	for _, e := range env {
		if strings.HasPrefix(e, k+"=") {
			v = e[len(k)+1:]
		}
	}
	return v
}

// shellEnv: the hub's environment plus the action's own dir as a git
// safe.directory. A session user's clone (config session_user) belongs to that
// user and the hub runs as the owner's, so git refuses an approved command
// there with "detected dubious ownership". Only that one dir is trusted, for
// that one command; git's guard stays on everywhere else.
func shellEnv(env []string, dir string) []string {
	out := append([]string{}, env...)
	// The hub's own bin dir (ops/bin, lifectl beside it) first on PATH:
	// launchd's PATH has none, so a script calling lifectl failed after the
	// owner's Approve.
	if exe, err := os.Executable(); err == nil {
		out = append(out, "PATH="+filepath.Dir(exe)+":"+envGet(env, "PATH"))
	}
	if dir != "" {
		out = append(out, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0="+dir)
	}
	return out
}

func (e DefaultExecutor) Exec(ctx context.Context, typ string, payload json.RawMessage) (string, error) {
	switch typ {
	case "shell":
		var p struct {
			Cmd string `json:"cmd"`
			Dir string `json:"dir"`
		}
		if err := json.Unmarshal(payload, &p); err != nil || p.Cmd == "" {
			return "", errors.New("shell: need {cmd, dir?}")
		}
		c := exec.CommandContext(ctx, "/bin/bash", "-lc", p.Cmd)
		c.Dir = p.Dir
		c.Env = shellEnv(os.Environ(), p.Dir)
		if id := progress.ID(ctx); id != "" {
			// ops/hub.sh restart waits on running actions, never on this one
			c.Env = append(c.Env, "LIFE_ACTION="+id)
		}
		started, _ := ctx.Value(startedKey{}).(func(int))
		return runShell(c, progress.Lines(ctx), started)
	case "claude":
		var p struct {
			Project string `json:"project"`
			Prompt  string `json:"prompt"`
		}
		if err := json.Unmarshal(payload, &p); err != nil || p.Prompt == "" {
			return "", errors.New("claude: need {project, prompt}")
		}
		dir, ok := e.ProjectDir(p.Project)
		if !ok {
			return "", fmt.Errorf("unknown project %q", p.Project)
		}
		var extra []string
		if e.ClaudeArgs != nil {
			extra = e.ClaudeArgs()
		}
		c := exec.CommandContext(ctx, e.ClaudeBin, ClaudeExecArgs(extra)...)
		c.Dir = dir
		c.Stdin = strings.NewReader(p.Prompt)
		// runShell, not CombinedOutput: a Bash tool's backgrounded child
		// holds the pipe after claude prints its result and exits, and the
		// timeout killed only claude, so an approved claude action stayed
		// running as long as that child lived (the same hang sched.runGroup
		// fixed for jobs; life-distributable#58).
		started, _ := ctx.Value(startedKey{}).(func(int))
		s, err := runShell(c, nil, started) // one JSON result at the end: no line to show
		out := []byte(s)
		if err != nil {
			return s, err
		}
		var r struct {
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
		}
		if json.Unmarshal(out, &r) == nil {
			if r.IsError {
				return r.Result, errors.New("claude reported error")
			}
			return r.Result, nil
		}
		return string(out), nil
	}
	return "", fmt.Errorf("unknown exec type %q", typ)
}
