package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"life/hub/internal/config"
)

// Links: another hub's guest door, read and written for the owner from their
// own surfaces (hub.json `links`; config.Link). The other hub's owner opened
// the door and handed over its key; it sits in key_file, and this hub sends it
// on three calls only, GET /api/v1/guest/chat, POST /api/v1/guest/say and
// POST /api/v1/guest/cards/close, to a tailnet host (config refuses any other). The answer is passed through as
// JSON: the other hub decides what its door shows. Owner-only
// (sessionlimits.go): the words are the owner's, so no session writes them,
// and what the other hub shows its guest is the owner's to read, not a
// session's.
const (
	linkSayMax  = 4000
	linkBodyMax = 1 << 20
)

var linkClient = &http.Client{
	Timeout: 15 * time.Second,
	// A door answers where it is asked; a redirect would carry the key elsewhere.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// listLinks: GET /api/v1/links — every link, for its row on Sessions. No key
// and no address is in it.
func (s *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	type link struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	out := []link{}
	for name, l := range s.cfg.Links {
		t := strings.TrimSpace(l.Title)
		if t == "" {
			t = name
		}
		out = append(out, link{name, t})
	}
	slices.SortFunc(out, func(a, b link) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, 200, map[string]any{"links": out})
}

// getLinkChat: GET /api/v1/links/{name}/chat?after=&limit= — the other hub's
// GET /api/v1/guest/chat, as it answered.
func (s *Server) getLinkChat(w http.ResponseWriter, r *http.Request) {
	l, ok := s.link(w, r)
	if !ok {
		return
	}
	q := url.Values{}
	for _, k := range []string{"after", "limit"} {
		if n, err := strconv.ParseInt(r.URL.Query().Get(k), 10, 64); err == nil && n > 0 {
			q.Set(k, strconv.FormatInt(n, 10))
		}
	}
	path := "/api/v1/guest/chat"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	s.linkCall(w, r.PathValue("name"), l, "GET", path, nil)
}

// postLinkSay: POST /api/v1/links/{name}/say {text} — the owner's words, to
// the other hub's POST /api/v1/guest/say.
func (s *Server) postLinkSay(w http.ResponseWriter, r *http.Request) {
	l, ok := s.link(w, r)
	if !ok {
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &in, 64<<10) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" || utf8.RuneCountInString(in.Text) > linkSayMax {
		jsonErr(w, 400, "text: 1 to "+strconv.Itoa(linkSayMax)+" characters")
		return
	}
	body, _ := json.Marshal(map[string]string{"text": in.Text})
	s.linkCall(w, r.PathValue("name"), l, "POST", "/api/v1/guest/say", body)
}

// postLinkClose: POST /api/v1/links/{name}/cards/close {key, verb} — the owner
// closing one card the other hub shows them, by that hub's handle, with the
// verb the card itself carries (`close`: done or read), to its
// POST /api/v1/guest/cards/close. A card with no `close` has no button.
func (s *Server) postLinkClose(w http.ResponseWriter, r *http.Request) {
	l, ok := s.link(w, r)
	if !ok {
		return
	}
	var in struct {
		Key  string `json:"key"`
		Verb string `json:"verb"`
	}
	if !decode(w, r, &in, 4<<10) {
		return
	}
	if in.Key == "" || len(in.Key) > 256 || strings.ContainsFunc(in.Key, func(c rune) bool { return c <= ' ' || c > '~' }) {
		jsonErr(w, 400, "key: that hub's handle for the card")
		return
	}
	if in.Verb != "done" && in.Verb != "read" {
		jsonErr(w, 400, "verb: done or read")
		return
	}
	body, _ := json.Marshal(map[string]string{"key": in.Key, "verb": in.Verb})
	s.linkCall(w, r.PathValue("name"), l, "POST", "/api/v1/guest/cards/close", body)
}

func (s *Server) link(w http.ResponseWriter, r *http.Request) (config.Link, bool) {
	l, ok := s.cfg.Links[r.PathValue("name")]
	if !ok {
		jsonErr(w, 404, "no link by that name (hub.json links)")
	}
	return l, ok
}

// linkCall: one call to the other hub with the link's key, its answer passed
// through when it is JSON. A failure says whose hub, never the address.
func (s *Server) linkCall(w http.ResponseWriter, name string, l config.Link, method, path string, body []byte) {
	key, err := os.ReadFile(s.cfg.LinkKeyPath(l))
	if k := strings.TrimSpace(string(key)); err != nil || k == "" {
		jsonErr(w, 503, "this link has no key yet ("+l.KeyFile+")")
		return
	}
	req, err := http.NewRequest(method, strings.TrimRight(l.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		jsonErr(w, 500, "the link's url is not usable")
		return
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := linkClient.Do(req)
	if err != nil {
		log.Printf("link %s: %s %s: %v", name, method, path, err)
		jsonErr(w, 502, "the other hub could not be reached")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, linkBodyMax+1))
	if err != nil || len(out) > linkBodyMax || !json.Valid(out) {
		log.Printf("link %s: %s %s: %d, not a JSON answer", name, method, path, resp.StatusCode)
		jsonErr(w, 502, "the other hub's answer was not readable")
		return
	}
	code := resp.StatusCode
	switch {
	case code == 401 || code == 403:
		// Their refusal of this link's key, not of the owner's token here: the
		// console reloads on a 401 and would lock the owner out of their own hub.
		log.Printf("link %s: %s %s: %d, the key was refused", name, method, path, code)
		jsonErr(w, 502, "the other hub refused this link's key")
		return
	case code >= 300 && code < 400:
		code = 502
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	w.Write(out)
}
