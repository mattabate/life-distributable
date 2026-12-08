// Gated actions: propose, list, approve/deny.
package server

import (
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"life/hub/internal/actions"
)

// decider: the second credential approve/deny needs, kept beside hub.token as
// a SHA-256 only. See actions/decider.go — the hub token belongs to every
// session, so on its own it must not be able to approve anything.
func (s *Server) decider() *actions.Decider {
	if s.cfg == nil || s.cfg.TokenFile == "" {
		return actions.NewDecider("")
	}
	return s.acts.Decider(filepath.Join(filepath.Dir(s.cfg.TokenFile), "decider.hash"))
}

// deciderStatus answers "is the code this surface holds the right one?" before
// an approval rides on it, instead of after. A phone with a WRONG code
// saved in the Keychain re-sends it silently on every approve, and without
// this nothing on either surface could say the stored value was bad.
//
// This is a guessing oracle by construction, which is only safe because the
// secret is 100 bits (actions.NewSecret). Never point it at a short code
// without a lockout — a session holding the hub token can call it in a loop.
//
// Every check is logged with the caller's User-Agent (2026-10-02): "the app
// loses my code once a week" could not be answered because the phone and the
// Mac both say via=app and a Check code tap left no trace — now a Settings
// check reads as one line, and a refusal names the device that sent it.
func (s *Server) deciderStatus(w http.ResponseWriter, r *http.Request) {
	d := s.decider()
	code := strings.TrimSpace(r.Header.Get("X-Life-Decider"))
	ok := !d.Armed() || d.Verify(code)
	log.Printf("decider: check armed=%v sent=%v ok=%v ua=%q", d.Armed(), code != "", ok, r.UserAgent())
	out := map[string]any{
		"armed": d.Armed(),
		"sent":  code != "",
		// Unarmed: approve/deny take the hub token alone, so whatever this
		// surface holds is good enough. Say so rather than reporting a
		// failure the owner cannot act on.
		"ok": ok,
	}
	// When the hub's code was made, so a refusal can be read against the
	// date on the Passwords entry instead of a bare "that one is old".
	if at := d.SetAt(); !at.IsZero() {
		out["set_at"] = at.UTC().Format(time.RFC3339)
	}
	writeJSON(w, 200, out)
}

func (s *Server) listActions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	as, err := s.acts.ListFor(r.URL.Query().Get("state"), r.URL.Query().Get("thread"), limit)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, as)
}

func (s *Server) proposeAction(w http.ResponseWriter, r *http.Request) {
	var p actions.Proposal
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		jsonErr(w, 400, "bad json: "+err.Error())
		return
	}
	// A proposal is its proposer's: approved, it is carried out by the session
	// it names, with that session's grants, under "the action you proposed".
	if from := s.caller(r); from != "" {
		if p.ThreadID != "" && p.ThreadID != from {
			jsonErr(w, 403, "a session proposes as itself, not as another session; to hand a task over: `lifectl relay <session-id> \"…\" --now|--todo \"title\"`")
			return
		}
		p.ThreadID, p.Source = from, "claude:thread:"+from
		s.sessionProposal(&p)
	}
	a, err := s.acts.Propose(p)
	if err != nil {
		jsonErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, a)
}

func (s *Server) getAction(w http.ResponseWriter, r *http.Request) {
	a, err := s.acts.Get(r.PathValue("id"))
	if err != nil {
		jsonErr(w, 404, "no such action")
		return
	}
	// The audit trail rides along on the one-action read only: the list and
	// the board keep the bare Action.
	events, err := s.acts.Events(a.ID)
	if err != nil {
		jsonErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, struct {
		actions.Action
		Events []actions.Event `json:"events"`
	}{a, events})
}

// moveAction is Dismiss (to `dismissed`) and its undo, Reopen (to
// `proposed`): the silent close every card has (2026-09-18). No decider —
// nothing runs and nobody is told; the code guards only what can run.
func (s *Server) moveAction(to string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		via := r.URL.Query().Get("via")
		if via == "" {
			via = "app"
		}
		move := s.acts.Dismiss
		if to == "proposed" {
			move = s.acts.Reopen
		}
		// A session withdraws only its own proposal, on the record as itself;
		// another session's, or a reopen, stays the owner's.
		if id := s.caller(r); id != "" {
			a, err := s.acts.Get(r.PathValue("id"))
			if err != nil {
				jsonErr(w, 404, err.Error())
				return
			}
			if to != "dismissed" || a.ThreadID != id {
				jsonErr(w, 403, "only the owner does this: a session dismisses only its own proposal")
				return
			}
			via = "claude:thread:" + id
		}
		a, err := move(r.PathValue("id"), via)
		if err != nil {
			jsonErr(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, a)
	}
}

// deciderOK is the gate on deciding a proposal: with a decider secret armed,
// the request must carry it in X-Life-Decider or it is refused (403, and the
// refusal is on the action's record). The same gate guards a prompt that
// carries an approve/deny (addPrompt), since the card arms the composer.
func (s *Server) deciderOK(w http.ResponseWriter, r *http.Request, id, what, via string) bool {
	d := s.decider()
	if !d.Armed() {
		return true
	}
	code := strings.TrimSpace(r.Header.Get("X-Life-Decider"))
	if d.Verify(code) {
		log.Printf("actions: %s of %s via %s — decider code accepted ua=%q", what, id, via, r.UserAgent())
		return true
	}
	tampered := d.Tampered()
	if err := s.acts.Refused(id, via, tampered); err != nil {
		log.Printf("actions: %v", err)
	}
	if tampered {
		log.Printf("decider: TAMPERED — decider.hash differs from the hash the hub armed with; every decision is refused until ops/decider-set.sh runs in a terminal")
	}
	log.Printf("actions: refused %s of %s via %s — %s decider code tampered=%v ua=%q",
		what, id, via, map[bool]string{true: "missing", false: "wrong"}[code == ""], tampered, r.UserAgent())
	jsonErr(w, 403, "this needs your decider code, which the hub token does not carry: "+
		"the phone sends it automatically (Settings → Decider code), the console asks you for it once. "+
		"Set or reset it with ops/decider-set.sh in a Terminal.")
	return false
}

func (s *Server) decideAction(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		via := r.URL.Query().Get("via")
		if via == "" {
			via = "app"
		}
		// Deciding is the one thing the hub token cannot do by itself.
		if !s.deciderOK(w, r, r.PathValue("id"), map[bool]string{true: "approve", false: "deny"}[approve], via) {
			return
		}
		// Optional body {message}: the owner's note to the proposing session.
		var body struct {
			Message string `json:"message"`
		}
		if r.Body != nil {
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
		}
		a, err := s.acts.Decide(r.PathValue("id"), approve, via, body.Message)
		if err != nil {
			jsonErr(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, a)
	}
}
