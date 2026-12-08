package server

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// dropPagesMax: a long receipt is a few pictures, never a photo library.
const dropPagesMax = 12

// The drop door's cap: each drop wakes a session, and a leaked key must not
// fill the disk. Past it, 429 and the phone keeps the scan.
const (
	dropsPerHour   = 30
	dropBytesByDay = 500 << 20
)

type dropMeter struct {
	mu    sync.Mutex
	times []time.Time
	day   string
	bytes int64
}

// take reserves one drop, or says why not.
func (m *dropMeter) take(now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := m.times[:0]
	for _, t := range m.times {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	m.times = keep
	if d := now.Format("2006-01-02"); d != m.day {
		m.day, m.bytes = d, 0
	}
	if len(m.times) >= dropsPerHour {
		return errors.New("too many drops this hour")
	}
	if m.bytes >= dropBytesByDay {
		return errors.New("too many bytes today")
	}
	m.times = append(m.times, now)
	return nil
}

// give hands back the drop take reserved at t, for a drop that reached no
// chat (a bad body, a cut-off upload, a 409): a phone retrying a failed
// upload does not use up the hour (life-distributable#327).
func (m *dropMeter) give(t time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.times) - 1; i >= 0; i-- {
		if m.times[i].Equal(t) {
			m.times = append(m.times[:i], m.times[i+1:]...)
			return
		}
	}
}

// add counts a stored part, and says when the day's bytes are past the cap,
// so a drop under way stops at its next part rather than at the next drop.
func (m *dropMeter) add(n int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bytes += n
	if m.bytes > dropBytesByDay {
		return errors.New("too many bytes today")
	}
	return nil
}

// dropPart stores one file part under the extension its bytes say
// (dropKind), and counts it against the day's bytes. Only bytes new to the
// disk count: the cap is there so a leaked key cannot fill it, and a scan the
// phone sends again grows it by nothing (life-distributable#327).
func (s *Server) dropPart(p io.Reader, part string) (string, int, error) {
	br := bufio.NewReader(p)
	head, _ := br.Peek(12)
	ext := dropKind(part, head)
	if ext == "" {
		if part == "page" {
			return "", http.StatusBadRequest, errors.New("not a JPEG, PNG or HEIC picture")
		}
		return "", http.StatusBadRequest, errors.New("not an m4a recording")
	}
	ref, n, fresh, err := s.obs.PutBlobNew(br, ext)
	if err != nil {
		return "", http.StatusBadRequest, err
	}
	if fresh {
		if err := s.drops.add(n); err != nil {
			return "", http.StatusTooManyRequests, err
		}
	}
	return ref, 0, nil
}

// dropKind: the extension a part is stored under, from its first bytes, or ""
// to refuse it (life-distributable#326). The runner hints a session to convert
// a .heic (threads.go isUnreadableImage), so a HEIC page, the iPhone camera's
// own format, must not be named .jpg. A voice note is any MP4 container
// (an ftyp box), as the phone's recorder writes it.
func dropKind(part string, b []byte) string {
	ftyp := ""
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		ftyp = string(b[8:12])
	}
	if part == "voice" {
		if ftyp != "" {
			return "m4a"
		}
		return ""
	}
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpg"
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "png"
	}
	switch ftyp {
	case "heic", "heix", "heim", "heis", "hevc", "hevx", "heif", "mif1", "msf1":
		return "heic"
	}
	return ""
}

// postDrop: POST /api/v1/drop — a phone scanner's one route: take pictures
// of a receipt, maybe say something about it, and send. Multipart: one or
// more "page" pictures (JPEG, PNG or HEIC, each stored under the extension
// its bytes say), an optional "voice" m4a and an optional "note", the
// phone's own transcript of it. They land in the chat of the role hub.json
// names as drop_persona, as one message from the owner via "scan": the
// prompt says it is data, not their typed words. Its key is the drop token
// (sessiontoken.go), good here only, and reaches that one chat only. With no
// drop_persona the door is not there.
func (s *Server) postDrop(w http.ResponseWriter, r *http.Request) {
	if s.cfg.DropPersona == "" {
		http.NotFound(w, r)
		return
	}
	if !s.dropAuthorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		jsonErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// The chat first: a role with no session stores nothing, and a phone
	// retrying while it has none does not use up the hour's drops.
	to, err := s.roleThread(s.cfg.DropPersona)
	if err != nil {
		jsonErr(w, 503, err.Error())
		return
	}
	// The slot is reserved here, so drops in flight together cannot pass the
	// cap, and given back unless the drop reaches the chat.
	now := time.Now()
	if err := s.drops.take(now); err != nil {
		jsonErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	sent := false
	defer func() {
		if !sent {
			s.drops.give(now)
		}
	}()
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		jsonErr(w, 400, "multipart/form-data: page (jpg, png or heic), voice (m4a), note")
		return
	}
	var pages []string
	var voice, note string
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			jsonErr(w, 400, "multipart: "+err.Error())
			return
		}
		switch p.FormName() {
		case "page":
			if len(pages) == dropPagesMax {
				jsonErr(w, 400, "too many pages")
				return
			}
			ref, code, err := s.dropPart(p, "page")
			if err != nil {
				jsonErr(w, code, "page: "+err.Error())
				return
			}
			pages = append(pages, ref)
		case "voice":
			if voice != "" {
				jsonErr(w, 400, "one voice note")
				return
			}
			var code int
			if voice, code, err = s.dropPart(p, "voice"); err != nil {
				jsonErr(w, code, "voice: "+err.Error())
				return
			}
		case "note":
			// One line, whole characters, and no brackets: the hub's own
			// notes to the session are bracketed, and these words are not.
			b, _ := io.ReadAll(io.LimitReader(p, 4000))
			note = noteBrackets.Replace(strings.ToValidUTF8(strings.Join(strings.Fields(string(b)), " "), ""))
		default:
			jsonErr(w, 400, "unknown part "+p.FormName())
			return
		}
	}
	if len(pages) == 0 {
		jsonErr(w, 400, "need at least one page")
		return
	}
	text := "A receipt from the Scan app."
	if len(pages) > 1 {
		text = "A receipt from the Scan app, " + strconv.Itoa(len(pages)) + " pictures."
	}
	if note != "" {
		text += "\n\nMy voice note: " + note
	} else if voice != "" {
		text += "\n\nWith a voice note."
	}
	if err := s.thr.SendVia(to, text, append(pages, nonEmpty(voice)...), "scan"); err != nil {
		jsonErr(w, 409, err.Error())
		return
	}
	sent = true
	writeJSON(w, 202, map[string]any{"thread_id": to, "pages": len(pages)})
}

// getDropToken: GET /api/v1/drop/token — the drop key, for the scanner's
// build. Owner-only (sessionlimits.go): a session never gets it.
func (s *Server) getDropToken(w http.ResponseWriter, r *http.Request) {
	if s.caller(r) != "" {
		jsonErr(w, 403, "a session does not get the drop key")
		return
	}
	if s.cfg.DropPersona == "" {
		jsonErr(w, 404, "the drop door is closed: name the role it files into as drop_persona in hub.json")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"token": DropToken(s.token, s.cfg.DropGen)})
}

var noteBrackets = strings.NewReplacer("[", "(", "]", ")")

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}
