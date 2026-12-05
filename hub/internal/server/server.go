// Package server wires the HTTP API. Every route is listed in
// shared/api.md — keep them in sync (TestContractCoverage enforces it).
package server

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"life/hub/internal/actions"
	"life/hub/internal/budget"
	"life/hub/internal/calendar"
	"life/hub/internal/config"
	"life/hub/internal/goals"
	"life/hub/internal/notify"
	"life/hub/internal/obs"
	"life/hub/internal/recs"
	"life/hub/internal/sched"
	"life/hub/internal/spend"
	"life/hub/internal/syncruns"
	"life/hub/internal/threads"
	"life/hub/internal/usage"
	"life/hub/internal/workspace"
)

// The console, served under /static/. Globbed per file type rather than `web`
// so web/test/ (the Node tests, ops/webcheck.sh) never ends up in the binary —
// a bare `web/*.js` still picks up a newly added top-level script, which a
// hand-kept file list did not (composer.js 404'd on 2026-08-29). web/vendor is
// third-party code kept as shipped (KaTeX: its script, CSS and woff2 fonts).
//
//go:embed web/index.html web/*.css web/*.js web/views web/vendor
var webFS embed.FS

// consoleBuild identifies the console files inside THIS binary.
//
// The console is a hash-routed single page, so a tab left open overnight
// never fetches index.html again. Clicking from Money to an account only
// changes the fragment; the JS running in that tab is whatever
// the hub was serving when the tab was opened, for as long as the tab lives.
// The hub restarted with new files under it and the page could not know.
//
// So every response carries this stamp, the console remembers the first one it
// saw, and a poll that comes back with a different one means the console has
// been rebuilt underneath the tab: it reloads itself (app.js). It is a hash of
// the FILES, not a build time, so restarting the hub with no console change
// never yanks a page out from under a reader mid-read.
var consoleBuild = func() string {
	h := sha256.New()
	_ = fs.WalkDir(webFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := webFS.ReadFile(p)
		if err != nil {
			return err
		}
		h.Write([]byte(p))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}()

type Server struct {
	cfg   *config.Config
	token string
	// logins: the one-minute codes that set a browser's cookie (login.go).
	logins loginCodes
	// drops: the drop door's rate cap (drop.go).
	drops dropMeter
	acts  *actions.Queue
	sch   *sched.Scheduler
	goals *goals.Store
	obs   *obs.Store
	thr   *threads.Manager
	// Push: APNs sender (nil when the hub has no APNs key configured).
	Push *notify.APNs
	// Cal: the plan layer (dated steps, agent runs, reminders).
	Cal  *calendar.Calendar
	Recs *recs.Store
	// Usage: the opt-in weekly heartbeat (Settings turns it off).
	Usage *usage.Heartbeat
	// Runs: the sync_runs log every clock syncer's runs land in; Sources
	// health reads a connector's last run and failing streak from it.
	Runs *syncruns.Log
	// WS: the roles' workspaces (team mode; nil = the routes answer 503).
	WS *workspace.Store

	mux *http.ServeMux
	// StatusExtra lets main inject environment facts (profile expiry…).
	StatusExtra func() map[string]any

	// usage: the transcripts under claude_projects_dir, parsed incrementally
	// (spend.Cache) — the Spend tab and the plan meters read from it.
	usage  *spend.Cache
	quota  *spend.QuotaFetcher
	picker *spend.Picker
	budget *budget.Guard

	headMu sync.Mutex
	headAt time.Time
	headN  int
	// "has app/ changed since <commit>", cached per published commit
	appChangedFor string
	appChangedAt  time.Time
	appChangedN   bool

	// stopping closes when the hub starts shutting down (Draining).
	stopping chan struct{}
	stopOnce sync.Once

	// mic: the console's microphone switch and the helper behind it (mic.go).
	mic     *micState
	micOnce sync.Once
}

// Draining: main hands this to http.Server.RegisterOnShutdown. Parked
// /changes requests answer at once instead of holding Shutdown to its 5 s
// deadline — which they did on every restart, so each one was a ~6 s outage
// and a send in that window read "Failed to fetch" (2026-09-18: 19 restarts
// in 4 h of parallel sessions shipping hub changes).
func (s *Server) Draining() { s.stopOnce.Do(func() { close(s.stopping); s.micShutdown() }) }

func New(cfg *config.Config, token string, acts *actions.Queue, sch *sched.Scheduler, gs *goals.Store, os_ *obs.Store, thr *threads.Manager) *Server {
	s := &Server{cfg: cfg, token: token, acts: acts, sch: sch, goals: gs, obs: os_, thr: thr, mux: http.NewServeMux(), usage: spend.NewCache(cfg.ClaudeProjectsDir), quota: spend.NewQuotaFetcher(), stopping: make(chan struct{})}
	s.usage.Also = cfg.SessionProjectsDir
	s.register()
	s.decider().Armed() // a hash already on disk latches now, not at the first decision
	if os_ != nil {
		s.registerKinds()
	}
	// The mic helper warms up now (the speech model loaded, no input open);
	// the input itself opens only on the owner's switch.
	s.micStore()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	// Set before anything can write: a 304 out of the ETag layer keeps the
	// headers already on the map, so even a fully-cached poll carries it.
	w.Header().Set("X-Hub-Build", consoleBuild)
	timeBody(w, r)
	sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
	gw, done := maybeGzip(sw, r)
	// ETag sits above gzip: it hashes the plain JSON, so the tag is the same
	// whether or not the client asked for compression.
	cw, finish := maybeETag(gw, r)
	replays.serveOnce(cw, r, s.mux)
	finish()
	done()
	if took := time.Since(start); logRequest(r.Method, r.URL.Path, sw.code, took) {
		log.Printf("%s %s %d %s%s", r.Method, logPath(r.URL.Path), sw.code, took.Round(time.Millisecond), sw.why)
	}
}

// whyHeader carries jsonErr's words to the request log; statusWriter takes
// it off before the client sees the headers. A refusal used to log only its
// code ("POST /api/v1/drop 400"), never why.
const whyHeader = "X-Life-Log-Why"

// A request body that sends nothing for bodyIdle, or is still arriving after
// bodyTotal, is cut off. With only ReadHeaderTimeout, a caller could trickle
// a body, or none, after its headers and hold a handler for good.
// http.Server.ReadTimeout cannot do it: that deadline stays on the connection
// while the handler runs, and when it fires the server's background read
// cancels the request, which would kill a parked /changes poll or a land that
// runs make check for minutes. So the deadline is per body and comes off at
// its end.
var bodyIdle = 30 * time.Second // a var so the test can shorten it

const bodyTotal = 10 * time.Minute

// timeBody puts the body deadline on r (nothing for a request without one).
func timeBody(w http.ResponseWriter, r *http.Request) {
	if r.Body == nil || r.Body == http.NoBody {
		return
	}
	b := &timedBody{ReadCloser: r.Body, rc: http.NewResponseController(w), end: time.Now().Add(bodyTotal)}
	b.extend()
	r.Body = b
}

type timedBody struct {
	io.ReadCloser
	rc   *http.ResponseController
	end  time.Time
	done bool
}

func (b *timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.done {
		return n, err
	}
	if err != nil {
		// EOF (or the cut): the handler may now run as long as it needs.
		b.done = true
		_ = b.rc.SetReadDeadline(time.Time{})
		return n, err
	}
	b.extend()
	return n, err
}

func (b *timedBody) extend() {
	d := time.Now().Add(bodyIdle)
	if d.After(b.end) {
		d = b.end
	}
	_ = b.rc.SetReadDeadline(d) // ErrNotSupported under httptest's recorder
}

// secretPaths: open routes whose path segment after the prefix is the
// credential (the OTA bundle's token).
var secretPaths = []string{"/ota/"}

// logPath is the path as the request log may print it: a secret segment
// becomes REDACTED. The log is a file sessions can read, and a long download
// is always logged.
func logPath(p string) string {
	for _, pre := range secretPaths {
		if rest, ok := strings.CutPrefix(p, pre); ok && rest != "" {
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				return pre + "REDACTED" + rest[i:]
			}
			return pre + "REDACTED"
		}
	}
	return p
}

// quietGET: a successful read faster than this is not logged. The console and
// the phone poll the same reads all day, which was ~1,500 lines an hour of
// "GET /api/v1/board 40ms" and a 138 MB hub.log (2026-09-14 cleanup); slow
// reads, errors and every write still land. The change feed is slow on
// purpose (it parks up to 30 s), so a successful one is never logged.
const quietGET = 250 * time.Millisecond

func logRequest(method, path string, code int, took time.Duration) bool {
	ok := code < 300 || code == http.StatusNotModified
	if method != http.MethodGet || !ok {
		return true
	}
	return took >= quietGET && path != "/api/v1/changes"
}

// statusWriter records the status the client actually got (a 304 from the
// ETag layer included) for the request log. Flush and Hijack pass through so
// the layers above it keep working.
type statusWriter struct {
	http.ResponseWriter
	code  int
	why   string // ": <jsonErr's message>", for the log line
	wrote bool
}

func (s *statusWriter) WriteHeader(code int) {
	if s.wrote {
		s.ResponseWriter.WriteHeader(code) // net/http logs the superfluous call
		return
	}
	s.wrote = true
	s.code = code
	if w := s.Header().Get(whyHeader); w != "" {
		s.Header().Del(whyHeader)
		if len(w) > 200 {
			w = w[:200] + "…"
		}
		s.why = ": " + w
	}
	s.ResponseWriter.WriteHeader(code)
}

// Write without a WriteHeader first is a 200 (net/http's rule), taken here
// so the why header still comes off.
func (s *statusWriter) Write(b []byte) (int, error) {
	if !s.wrote {
		s.WriteHeader(http.StatusOK)
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := s.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("server: underlying writer cannot hijack")
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "time": time.Now()})
}

// index serves the dashboard. ?code=X (POST /api/v1/login-codes) on first
// visit sets the cookie so the browser can bookmark the bare URL afterwards. &next=/api/v1/blobs/…
// lands on that blob instead: the phone app's "Open in browser" on an .html
// card file hands Safari a page it can show. A local copy cannot cross from
// one app to Safari, so it is the hub's own URL with the cookie set on the way.
func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	pageHeaders(w)
	// A login code (login.go) sets the cookie to the token that minted it: a
	// session's code (ops/hub.sh url as the session user, which cannot read
	// hub.token) opens the console as that session, held to its limits.
	// Spent, unknown or expired, the visit still moves to a URL without it
	// (the #route rides along), where the cookie decides: browse.js goes to
	// every #route through the one URL.
	if code := r.URL.Query().Get("code"); code != "" {
		// The cookie is a browser token for whom the code's token proves,
		// never the token itself (sessiontoken.go BrowserToken).
		if t := s.logins.take(code, time.Now()); t != "" {
			if c := s.browserCookie(t, time.Now()); c != nil {
				http.SetCookie(w, c)
			}
		}
		next := "/"
		if n := r.URL.Query().Get("next"); strings.HasPrefix(n, "/api/v1/blobs/") && !strings.Contains(n, "..") {
			next = n
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	// Each load renews a cookie sign-in for another browserTTL (and swaps an
	// old raw-token cookie for a browser token, till legacyCookieUntil).
	renewed := s.renewCookie(r, time.Now())
	if renewed == nil && !s.authorized(r) {
		http.Error(w, "unauthorized: run ops/hub.sh url in a Terminal and open what it prints", http.StatusUnauthorized)
		return
	}
	if renewed != nil {
		http.SetCookie(w, renewed)
	}
	b, _ := webFS.ReadFile("web/index.html")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The document that names every script: it must never come out of a cache
	// on a reload, or the reload that fixes a stale tab loads the stale list.
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
}

func (s *Server) projects(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.cfg.AllProjects())
}

var startedAt = time.Now()

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	open, _ := s.acts.List("open", 500)
	pending := 0
	for _, a := range open {
		if a.State == "proposed" {
			pending++
		}
	}
	out := map[string]any{
		"ok": true, "time": time.Now(), "uptime_s": int(time.Since(startedAt).Seconds()),
		"pending_actions": pending, "jobs": len(s.sch.Table().Jobs),
		// The hub's own clock (hub.json time_zone, or this Mac's zone): the
		// zone the clients format "today" in. Omitted when the Mac's zone has
		// no findable name, and the clients then use the device's.
	}
	if z := s.cfg.ZoneName(); z != "" {
		out["time_zone"] = z
	}
	if s.StatusExtra != nil {
		for k, v := range s.StatusExtra() {
			out[k] = v
		}
	}
	if o := s.OTACurrent(); o != nil {
		out["ota"] = o
	}
	if s.Push != nil {
		out["devices"] = s.Push.Devices()
	}
	writeJSON(w, 200, out)
}

// writeJSON encodes before it writes: a NaN or Inf anywhere in v (a divide
// by zero) used to send a 200 with an empty body, and the page went blank
// with nothing in the log. Now it is a 500 that names the problem.
func writeJSON(w http.ResponseWriter, code int, v any) {
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(v); err != nil {
		log.Printf("writeJSON: %v", err)
		b.Reset()
		code = 500
		json.NewEncoder(&b).Encode(map[string]string{"error": "the answer could not be encoded: " + err.Error()})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(b.Bytes())
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set(whyHeader, strings.Join(strings.Fields(msg), " "))
	writeJSON(w, code, map[string]string{"error": msg})
}
