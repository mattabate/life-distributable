package server

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Doors: another hub's agent filing a request in ONE role's chat here
// (hub.json `doors`; config.Door). The key is "d1.<name>.<mac>", the hub's
// HMAC over the name and its generation, nothing stored: the owner reads it
// once (getDoorToken) and hands it over themselves. A key opens
// POST /api/v1/door/say and nothing else (it is not a bearer token anywhere
// else: authorized never takes it), and the words land fenced as the door's,
// never as the owner's (threads.DoorSend). Closed until hub.json names one.
// The key itself is checked in sessiontoken.go (DoorToken, doorKey).
const (
	doorSayMax      = 4000 // characters of one request
	doorSaysPerHour = 20
	doorSaysPerDay  = 60
)

var errNoRole = errors.New("no session in that role")

// doorMu holds a door's cap: every door shares it, they are few and quiet.
var doorMu sync.Mutex

// postDoorSay: POST /api/v1/door/say — a door's request, filed in the chat of
// the role hub.json names for it.
func (s *Server) postDoorSay(w http.ResponseWriter, r *http.Request) {
	name := s.doorKey(r)
	if name == "" {
		w.Header().Set("WWW-Authenticate", "Bearer")
		jsonErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// Every call through a door is in the hub's log, with whose key it was.
	log.Printf("door %s: say", name)
	d := s.cfg.Doors[name]
	thread, err := s.roleThread(d.Reaches)
	if err != nil {
		jsonErr(w, 503, "no one is there yet")
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &in, 64<<10) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" || utf8.RuneCountInString(in.Text) > doorSayMax {
		jsonErr(w, 400, "text: 1 to "+strconv.Itoa(doorSayMax)+" characters")
		return
	}
	// One request at a time across the count and the send, or a burst all
	// reads the same count and every one lands past the cap.
	doorMu.Lock()
	defer doorMu.Unlock()
	now := time.Now()
	day, err := s.thr.DoorSent(thread, name, now.Add(-24*time.Hour))
	hour, err2 := s.thr.DoorSent(thread, name, now.Add(-time.Hour))
	switch {
	case err != nil || err2 != nil:
		jsonErr(w, 503, "the count could not be read")
		return
	case hour >= doorSaysPerHour:
		jsonErr(w, http.StatusTooManyRequests, "too many this hour")
		return
	case day >= doorSaysPerDay:
		jsonErr(w, http.StatusTooManyRequests, "too many today")
		return
	}
	title := strings.TrimSpace(d.Title)
	if title == "" {
		title = name
	}
	if err := s.thr.DoorSend(thread, name, title, in.Text); err != nil {
		jsonErr(w, 409, "not now")
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

// getDoorToken: GET /api/v1/door/token?name= — an open door's key, for the
// owner to hand over themselves. Owner-only (sessionlimits.go), and refused to
// anything that names a session: a key never passes through a card, a chat or
// a file a session reads.
func (s *Server) getDoorToken(w http.ResponseWriter, r *http.Request) {
	if s.caller(r) != "" {
		jsonErr(w, 403, "a session does not get a door's key")
		return
	}
	name := r.URL.Query().Get("name")
	d, open := s.cfg.Doors[name]
	if !open || d.Gen < 1 {
		jsonErr(w, 404, "no open door by that name (hub.json doors)")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"name": name, "token": DoorToken(s.token, name, d.Gen)})
}

// listDoors: GET /api/v1/doors — every open door, whose chat it reaches and
// when it last filed. No key is in it.
func (s *Server) listDoors(w http.ResponseWriter, r *http.Request) {
	type door struct {
		Name     string     `json:"name"`
		Title    string     `json:"title"`
		Reaches  string     `json:"reaches"`
		Since    string     `json:"since"`
		Gen      int        `json:"gen"`
		Today    int        `json:"today"`
		LastSent *time.Time `json:"last_sent,omitempty"`
	}
	out := []door{}
	for name, d := range s.cfg.Doors {
		x := door{Name: name, Title: d.Title, Reaches: d.Reaches, Since: d.Since, Gen: d.Gen}
		if thread, err := s.roleThread(d.Reaches); err == nil {
			x.Today, _ = s.thr.DoorSent(thread, name, time.Now().Add(-24*time.Hour))
			if at := s.thr.DoorLast(thread, name); !at.IsZero() {
				x.LastSent = &at
			}
		}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b door) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, 200, map[string]any{"doors": out})
}

// roleThread: the session of the role with this key.
func (s *Server) roleThread(role string) (string, error) {
	ps, err := s.thr.Personas()
	if err != nil {
		return "", err
	}
	for _, t := range ps {
		if t.Persona == role {
			return t.ID, nil
		}
	}
	return "", errNoRole
}
