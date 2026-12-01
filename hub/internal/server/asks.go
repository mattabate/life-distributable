// Asks: list, add, get, resolve, retry, surface.
package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"life/hub/internal/threads"
)

// cardTitleTwoLines: the longest title a session may give a card.
const cardTitleTwoLines = 80

// asksTheirYes: words that hand the owner a choice to make.
var asksTheirYes = regexp.MustCompile(`(?i)\b(say (yes|the word|go)|if you (agree|say)|want me to|shall i|should i|let me know if)\b`)

// Asks: what agents need from the owner, as rows (docs/ASKS.md).
func (s *Server) listAsks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	as, err := s.thr.ListAsks(r.URL.Query().Get("state"), r.URL.Query().Get("thread"), limit)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, as)
}

func (s *Server) addAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string `json:"thread_id"`
		RunID    string `json:"run_id"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
		Kind     string `json:"kind"`
		Check    string `json:"check"`
		// Surface: where it gets done — mobile | web | any; "" infers it from
		// the text (threads/surface.go).
		Surface string `json:"surface"`
		// Say: the sentence the push speaks instead of the title (notify/voice.go).
		Say string `json:"say"`
		// Replaces: this thread's open cards the new one folds in, closed as it
		// lands, so one topic stays one card.
		Replaces []string `json:"replaces"`
		// NewTopic: this read card is about something none of the session's
		// open read cards cover (readGate).
		NewTopic bool `json:"new_topic"`
		// Goal: the goal this card serves when it is not the session's
		// (threads.SetAskGoal); "" keeps the session's.
		Goal string `json:"goal"`
	}
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	if msg := s.goalCheck(in.Goal); msg != "" {
		jsonErr(w, 400, msg)
		return
	}
	// A card is its session's: the owner's Done on it wakes that session with
	// "Done: <title>" in the owner's name, so a session raises cards on itself
	// only.
	if from := s.caller(r); from != "" {
		if in.ThreadID != "" && in.ThreadID != from {
			jsonErr(w, 403, "a session raises cards on itself, not on another session; to hand a task over: `lifectl relay <session-id> \"...\" --now|--todo \"title\"`")
			return
		}
		in.ThreadID = from
		// The team list clamps every line at two, so a session's title fits
		// in two. An install's title is the ship script's.
		// Counted as drawn: a link's address takes no room.
		if n := utf8.RuneCountInString(threads.PlainTitle(in.Title)); in.Kind != "install" && threads.InstallTarget(in.Kind, in.Title) == "" && n > cardTitleTwoLines {
			jsonErr(w, 400, fmt.Sprintf("a card's title fits two lines of the team list (≤%d characters, now %d); put the rest in --detail and --say", cardTitleTwoLines, n))
			return
		}
		// A read card that waits on the owner's yes is a decision: Read it has
		// no answer to give. The title and the spoken line only: a detail can
		// quote a draft that asks someone else.
		if threads.ClassFor(in.Kind) == threads.ClassRead && asksTheirYes.MatchString(in.Title+"\n"+in.Say) {
			jsonErr(w, 400, "this card waits on the owner's yes, so it is --kind decision, not read: ask the question in --say and the title")
			return
		}
	}
	// A card raised from inside a turn belongs IN that turn's tool chain, and
	// the only thing that ties it there is the run it was raised in. lifectl
	// reads that from LIFE_RUN_ID, which the runner puts in the claude
	// process's environment — so a process that was already running when that
	// env was added (or any lane that does not set it) posts run_id:"" and its
	// card lands nowhere: no segment cuts the chain, and finishTurn links
	// message_id by run_id, so it never gets one either. The hub already knows which run of this thread is in
	// flight, so it fills the gap itself.
	if in.RunID == "" {
		in.RunID = s.thr.LiveRun(in.ThreadID)
	}
	// Checked before the card exists, so a wrong id raises nothing: only an
	// open card on this same thread can be folded in.
	for _, id := range in.Replaces {
		old, err := s.thr.GetAsk(id)
		if err != nil || old.ThreadID != in.ThreadID || (old.State != "open" && old.State != "answered") {
			jsonErr(w, 400, "replaces: "+id+" is not an open card on this session")
			return
		}
	}
	if s.caller(r) != "" && !in.NewTopic && threads.ClassFor(in.Kind) == threads.ClassRead {
		if msg := s.readGate(in.ThreadID, in.Replaces); msg != "" {
			jsonErr(w, 409, msg)
			return
		}
	}
	a, err := s.thr.AddAskSaid(in.ThreadID, in.RunID, in.Title, in.Detail, in.Kind, in.Check, in.Surface, in.Say)
	if err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	if in.Goal != "" {
		if a, err = s.thr.SetAskGoal(a.ID, in.Goal); err != nil {
			jsonErr(w, 500, err.Error())
			return
		}
	}
	for _, id := range in.Replaces {
		s.thr.ResolveAsk(id, "dismissed", s.actor(r, "agent"), "folded into "+a.ID)
	}
	writeJSON(w, 201, struct {
		threads.Ask
		Note string `json:"note,omitempty"`
	}{a, s.readPile(a)})
}

// readGate refuses a session's new read card while it still holds an open
// one it did not fold in: the readPile note was only a nudge, and a session
// running a long batch job still raised a fresh read card for every batch.
// The session updates the open card, folds it with --replaces, or says this
// is a separate topic with --new-topic: several topics are still several
// cards.
func (s *Server) readGate(thread string, replaces []string) string {
	open, _ := s.thr.ListAsks("active", thread, 0)
	folded := map[string]bool{}
	for _, id := range replaces {
		folded[id] = true
	}
	var b strings.Builder
	for _, o := range open {
		if o.Class != threads.ClassRead || o.State != "open" || folded[o.ID] {
			continue
		}
		fmt.Fprintf(&b, "\n  %s %q", o.ID, o.Title)
	}
	if b.Len() == 0 {
		return ""
	}
	return "not raised: this session already holds an open read card, and the owner wants the fewest cards on their screen:" + b.String() +
		"\nSame topic (a later step, a batch, a correction): update that card with the whole story, `lifectl ask <id> set --title … --say …`, or fold it into this one with `--replaces <id>`. A separate topic: add `--new-topic`. Finished work the owner asked for needs no card at all: end the turn with [end]. Stale cards: `lifectl ask <id> dismiss \"<why>\"`."
}

// readPile: the session's other open read cards, said back to it the moment
// it raises one more, so it folds by topic while it still holds the words:
// several read cards on one hand-off, one correcting another, read as noise.
// A nudge, not a cap: several topics are several cards.
func (s *Server) readPile(a threads.Ask) string {
	if a.Class != "read" {
		return ""
	}
	open, _ := s.thr.ListAsks("active", a.ThreadID, 0)
	var b strings.Builder
	n := 0
	for _, o := range open {
		if o.ID == a.ID || o.Class != "read" {
			continue
		}
		n++
		fmt.Fprintf(&b, "; %s %q", o.ID, o.Title)
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("You now hold %d more open read card(s)%s. Same topic, or one correcting another: fold them now (`lifectl ask %s set --title … --say …` with the whole story, then `lifectl ask <old> dismiss \"folded into %s\"`). A card only echoing another session's is not yours to raise: dismiss it.", n, b.String(), a.ID, a.ID)
}

func (s *Server) getAsk(w http.ResponseWriter, r *http.Request) {
	a, err := s.thr.GetAsk(r.PathValue("id"))
	if err != nil {
		jsonErr(w, 404, "no such ask")
		return
	}
	writeJSON(w, 200, a)
}

func (s *Server) resolveAsk(w http.ResponseWriter, r *http.Request) {
	var in struct{ State, By, Note string }
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	in.By = s.actor(r, in.By)
	a, err := s.thr.ResolveAsk(r.PathValue("id"), in.State, in.By, in.Note)
	if err != nil {
		jsonErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

// setAskSurface: move a card between surfaces — "web" (done at the Mac, quiet
// on the phone), "mobile", "any". The escape hatch for a bad inference.
func (s *Server) setAskSurface(w http.ResponseWriter, r *http.Request) {
	var in struct{ Surface string }
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	a, err := s.thr.SetAskSurface(r.PathValue("id"), in.Surface)
	if err != nil {
		jsonErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

// setAskKind: retag a card's answer vocabulary — the escape hatch for an ask
// filed under the wrong kind (a do-these-steps card offering Granted).
func (s *Server) setAskKind(w http.ResponseWriter, r *http.Request) {
	var in struct{ Kind string }
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	a, err := s.thr.SetAskKind(r.PathValue("id"), in.Kind)
	if err != nil {
		jsonErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

// rewordAsk: an open card's words rewritten in place (threads.RewordAsk) —
// `lifectl ask <id> set --title … --say … --detail …`. Quiet, unless it sat
// above the newest message: then it moves below it and speaks again.
func (s *Server) rewordAsk(w http.ResponseWriter, r *http.Request) {
	var in struct{ Title, Detail, Say, By string }
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	in.By = s.actor(r, in.By)
	// A session's new title fits the same two lines as a new card's.
	if n := utf8.RuneCountInString(threads.PlainTitle(in.Title)); s.caller(r) != "" && threads.InstallTarget("install", in.Title) == "" && n > cardTitleTwoLines {
		jsonErr(w, 400, fmt.Sprintf("a card's title fits two lines of the team list (≤%d characters, now %d); put the rest in --detail and --say", cardTitleTwoLines, n))
		return
	}
	a, err := s.thr.RewordAsk(r.PathValue("id"), in.Title, in.Detail, in.Say, in.By)
	if err != nil {
		code := 409
		if err.Error() == "no such ask" {
			code = 404
		}
		jsonErr(w, code, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

// tickAsk: one tick box in a card's steps on or off (threads.TickAsk) - the
// owner's tap on a surface, `lifectl ask <id> tick <n> on|off` from a session.
func (s *Server) tickAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		N  *int
		On *bool
	}
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	if in.N == nil || in.On == nil || *in.N < 0 {
		jsonErr(w, 400, `want {"n": <box, from 0>, "on": true|false}`)
		return
	}
	a, err := s.thr.TickAsk(r.PathValue("id"), *in.N, *in.On, s.actor(r, ""))
	if err != nil {
		code := 409
		if err.Error() == "no such ask" {
			code = 404
		}
		jsonErr(w, code, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

// setAskGoal refiles a card, open or closed, under the goal it serves
// ("none" unfiles it).
func (s *Server) setAskGoal(w http.ResponseWriter, r *http.Request) {
	var in struct{ Goal string }
	if err := json.NewDecoder(jsonBody(w, r)).Decode(&in); err != nil {
		jsonErr(w, 400, "bad json")
		return
	}
	if in.Goal == "" {
		jsonErr(w, 400, `goal required (a goal id, or "none" to unfile it)`)
		return
	}
	if in.Goal == "none" {
		in.Goal = ""
	} else if msg := s.goalCheck(in.Goal); msg != "" {
		jsonErr(w, 400, msg)
		return
	}
	a, err := s.thr.SetAskGoal(r.PathValue("id"), in.Goal)
	if err != nil {
		jsonErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

// goalCheck: "" when id is empty or names a goal, else the refusal.
func (s *Server) goalCheck(id string) string {
	if id == "" {
		return ""
	}
	if _, err := s.goals.Get(id); err != nil {
		return "no such goal: " + id + " (`lifectl goals` lists them)"
	}
	return ""
}

// retryAsk: the Restart button on an error card. Replays the turn the session
// died on and closes the card (threads.RetryAsk).
func (s *Server) retryAsk(w http.ResponseWriter, r *http.Request) {
	t, err := s.thr.RetryAsk(r.PathValue("id"))
	if err != nil {
		jsonErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, t)
}

// No per-ask web page any more — a card is read in the chat on either
// surface: GET /a/{token}/{id}, the `url`
// every ask carried and the Open page buttons on both surfaces are gone.
