package server

import (
	"bytes"
	"context"
	"encoding/base64"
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
// on four calls only, GET /api/v1/guest/chat, POST /api/v1/guest/say,
// POST /api/v1/guest/cards/close and POST /api/v1/guest/cards/hide, to a tailnet host (config refuses any other). The answer is passed through as
// JSON: the other hub decides what its door shows. Owner-only
// (sessionlimits.go): the words are the owner's, so no session writes them,
// and what the other hub shows its guest is the owner's to read, not a
// session's. A link that says "lights" also gets its key on the guest
// lights calls, which a session may make (lights.go), and one that says
// "propose" on a session's request to guest/propose (propose_out.go), and
// one that says "cats" on a read of guest/cats (cats.go).
const (
	linkSayMax  = 4000
	linkBodyMax = 1 << 20
)

// Each call's deadline is linkCall's: 15 s, or 90 s for one carrying
// pictures (up to 20 MB over a relayed tailnet), inside the phone's own 120 s
// so the owner hears this hub's answer, not a timeout, and does not resend.
var linkClient = &http.Client{
	// A door answers where it is asked; a redirect would carry the key elsewhere.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// listLinks: GET /api/v1/links — every link, for its row on Sessions. No key
// and no address is in it. `lights` marks the one that shares its bulbs and
// plugs, so Configuration knows to show the Lights card; `cats` the one that
// shares its cats, for the Cats card.
func (s *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	type link struct {
		Name   string `json:"name"`
		Title  string `json:"title"`
		Lights bool   `json:"lights,omitempty"`
		Cats   bool   `json:"cats,omitempty"`
	}
	out := []link{}
	for name, l := range s.cfg.Links {
		t := strings.TrimSpace(l.Title)
		if t == "" {
			t = name
		}
		out = append(out, link{name, t, l.Lights, l.Cats})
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

// postLinkSay: POST /api/v1/links/{name}/say {text, pictures?} — the owner's
// words and pictures, to the other hub's POST /api/v1/guest/say. A picture is
// base64, at most linkPicMax bytes once decoded and a JPEG, PNG, GIF or WebP
// by its own bytes (the door refuses the rest, HEIC included, so the owner's
// surfaces convert first); the other hub keeps its own day's count.
func (s *Server) postLinkSay(w http.ResponseWriter, r *http.Request) {
	l, ok := s.link(w, r)
	if !ok {
		return
	}
	var in struct {
		Text     string   `json:"text"`
		Pictures []string `json:"pictures"`
	}
	if !decode(w, r, &in, 64<<10+linkPicsMax*(linkPicMax/3*4+8)) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if n := utf8.RuneCountInString(in.Text); n > linkSayMax || n == 0 && len(in.Pictures) == 0 {
		jsonErr(w, 400, "text: 1 to "+strconv.Itoa(linkSayMax)+" characters, or a picture")
		return
	}
	if len(in.Pictures) > linkPicsMax {
		jsonErr(w, 400, "pictures: at most "+strconv.Itoa(linkPicsMax)+" a message")
		return
	}
	for i, p := range in.Pictures {
		b, err := base64.StdEncoding.DecodeString(p)
		if err != nil || len(b) == 0 || len(b) > linkPicMax || !linkPicKinds[http.DetectContentType(b)] {
			jsonErr(w, 400, "pictures["+strconv.Itoa(i)+"]: a base64 JPEG, PNG, GIF or WebP of at most 3.75 MB")
			return
		}
	}
	out := map[string]any{"text": in.Text}
	if len(in.Pictures) > 0 {
		out["pictures"] = in.Pictures
	}
	body, _ := json.Marshal(out)
	s.linkCall(w, r.PathValue("name"), l, "POST", "/api/v1/guest/say", body)
}

const (
	linkPicsMax = 4
	linkPicMax  = 3840 << 10 // 3.75 MB, the door's own cap per picture
)

var linkPicKinds = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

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
	if !linkKeyOK(in.Key) {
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

// postLinkHide: POST /api/v1/links/{name}/cards/hide {key} — the owner taking
// one shared card off their own view, by that hub's handle, to its
// POST /api/v1/guest/cards/hide. The card stays open for that hub's owner;
// any card may be hidden, a decision too.
func (s *Server) postLinkHide(w http.ResponseWriter, r *http.Request) {
	l, ok := s.link(w, r)
	if !ok {
		return
	}
	var in struct {
		Key string `json:"key"`
	}
	if !decode(w, r, &in, 4<<10) {
		return
	}
	if !linkKeyOK(in.Key) {
		jsonErr(w, 400, "key: that hub's handle for the card")
		return
	}
	body, _ := json.Marshal(map[string]string{"key": in.Key})
	s.linkCall(w, r.PathValue("name"), l, "POST", "/api/v1/guest/cards/hide", body)
}

// linkKeyOK: a card handle as a door hands it out, printable ASCII, no spaces.
func linkKeyOK(k string) bool {
	return k != "" && len(k) <= 256 && !strings.ContainsFunc(k, func(c rune) bool { return c <= ' ' || c > '~' })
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
	wait := 15 * time.Second
	if len(body) > 64<<10 {
		wait = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(l.URL, "/")+path, bytes.NewReader(body))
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
