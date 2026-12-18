package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Requests through a link: something only the other hub can give (a data
// source it keeps, a change on its side) is asked for in plain words, to its
// POST /api/v1/guest/propose. The link that says `"propose": true`
// (config.ProposeLink) is where it goes. It lands in the chat that hub's
// door reaches, as data its session reads and takes to its own owner; it
// approves nothing on either hub, and this hub's gate keeps its own
// approvals. A session may file one with no card, like the lights, though
// its words reach another person: the preamble tells it to leave the
// owner's private details out, the other hub counts them (its door's cap a
// day) and each one sent is in this hub's log by its title. The limits are
// the door's, checked here first so a session hears what was wrong from its
// own hub.
const (
	proposeTitleMax  = 80
	proposeSayMax    = 300
	proposeDetailMax = 2000
)

var proposeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// postProposeOut: POST /api/v1/propose-out {title, say?, detail?, action_id?}
// → 202 {ok, action_id}: the request, filed with the other hub's team.
// action_id names it there (the id of an action this hub's gate holds, when
// the request is about one); none = a new req-… id.
func (s *Server) postProposeOut(w http.ResponseWriter, r *http.Request) {
	name, l, ok := s.cfg.ProposeLink()
	if !ok {
		jsonErr(w, 404, `no requests out: a hub.json links entry with "propose": true sends them to another hub`)
		return
	}
	var in struct {
		ActionID string `json:"action_id"`
		Title    string `json:"title"`
		Say      string `json:"say"`
		Detail   string `json:"detail"`
	}
	if !decode(w, r, &in, 64<<10) {
		return
	}
	in.Title, in.Say, in.Detail = oneLine(in.Title), oneLine(in.Say), strings.TrimSpace(in.Detail)
	if in.ActionID == "" {
		b := make([]byte, 4)
		rand.Read(b)
		in.ActionID = "req-" + hex.EncodeToString(b)
	}
	switch {
	case !proposeID.MatchString(in.ActionID):
		jsonErr(w, 400, "action_id: letters, digits and dashes, at most 64")
		return
	case in.Title == "" || utf8.RuneCountInString(in.Title) > proposeTitleMax:
		jsonErr(w, 400, "title: 1 to "+strconv.Itoa(proposeTitleMax)+" characters")
		return
	case utf8.RuneCountInString(in.Say) > proposeSayMax || utf8.RuneCountInString(in.Detail) > proposeDetailMax:
		jsonErr(w, 400, "say: at most "+strconv.Itoa(proposeSayMax)+" characters; detail: at most "+strconv.Itoa(proposeDetailMax))
		return
	}
	out := map[string]string{"action_id": in.ActionID, "title": in.Title}
	if in.Say != "" {
		out["say"] = in.Say
	}
	if in.Detail != "" {
		out["detail"] = in.Detail
	}
	body, _ := json.Marshal(out)
	rec := &bodyRecorder{header: http.Header{}}
	s.linkCall(rec, name, l, "POST", "/api/v1/guest/propose", body)
	switch {
	case rec.code >= 200 && rec.code < 300:
		// The owner's own trace of what left: the title, never the rest.
		log.Printf("link %s: request %s sent: %q", name, in.ActionID, in.Title)
		writeJSON(w, 202, map[string]any{"ok": true, "action_id": in.ActionID})
		return
	case rec.code == http.StatusNotFound:
		// Theirs, not ours: told apart from this hub's own 404 (no link).
		jsonErr(w, 502, "the other hub takes no requests on this link's key")
		return
	}
	for k, v := range rec.header {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.code)
	w.Write(rec.body)
}

// oneLine: the words with every run of spaces and line breaks made one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// bodyRecorder: linkCall's answer held, so a 202 can carry the request's id.
type bodyRecorder struct {
	header http.Header
	code   int
	body   []byte
}

func (b *bodyRecorder) Header() http.Header { return b.header }
func (b *bodyRecorder) WriteHeader(c int) {
	if b.code == 0 {
		b.code = c
	}
}
func (b *bodyRecorder) Write(p []byte) (int, error) {
	if b.code == 0 {
		b.code = 200
	}
	b.body = append(b.body, p...)
	return len(p), nil
}
