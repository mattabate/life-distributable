package server

import (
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

// postDrop: POST /api/v1/drop — a phone scanner's one route: take pictures
// of a receipt, maybe say something about it, and send. Multipart: one or
// more "page" JPEGs, an optional "voice" m4a and an optional "note", the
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
	if err := s.drops.take(time.Now()); err != nil {
		jsonErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		jsonErr(w, 400, "multipart/form-data: page (jpg), voice (m4a), note")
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
			ref, n, err := s.obs.PutBlob(p, "jpg")
			if err != nil {
				jsonErr(w, 400, "page: "+err.Error())
				return
			}
			if err := s.drops.add(n); err != nil {
				jsonErr(w, http.StatusTooManyRequests, err.Error())
				return
			}
			pages = append(pages, ref)
		case "voice":
			if voice != "" {
				jsonErr(w, 400, "one voice note")
				return
			}
			var n int64
			if voice, n, err = s.obs.PutBlob(p, "m4a"); err != nil {
				jsonErr(w, 400, "voice: "+err.Error())
				return
			}
			if err := s.drops.add(n); err != nil {
				jsonErr(w, http.StatusTooManyRequests, err.Error())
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
