// Package obs: the append-only observations table + content-addressed blob
// store (CLAUDE.md, convention 4). Adding a new input = new source/kind
// string; nothing here ever updates, and the ONE delete is
// PruneQuotaHeartbeats — a fixed WHERE on the hub's own 10-minute plan-quota
// readings, never a parameter another kind could be passed to.
package obs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"life/hub/internal/store"
)

type Observation struct {
	ID            int64           `json:"id"`
	Source        string          `json:"source"` // app | healthkit | polar | simplefin | claude:<job> …
	Kind          string          `json:"kind"`   // photo | note | meal | workout-survey | weight …
	TS            time.Time       `json:"ts"`
	TZ            string          `json:"tz"`
	Payload       json.RawMessage `json:"payload"`
	BlobRef       string          `json:"blob_ref,omitempty"`
	IngestedAt    time.Time       `json:"ingested_at"`
	SchemaVersion int             `json:"schema_version"`
	// UniqKey: optional identity within (source, kind) — "steps:2026-08-20", a
	// HealthKit sample UUID. Re-sending a row with a key already stored is a
	// no-op, so a connector can re-read a window (late-arriving samples) without
	// duplicating what it already sent.
	UniqKey string `json:"uniq_key,omitempty"`
	// Supersedes: the id of the row this one replaces — a later reading of a
	// revisable key (see revisable). Readers (List, Counts) skip a row once
	// something supersedes it; the old row itself is never touched.
	Supersedes int64 `json:"supersedes,omitempty"`
}

// revisable: sources whose uniq_key names a PERIOD that keeps filling in, not
// an immutable object. The phone's Health sync keys a day's total as
// "steps:2026-09-12"; plain INSERT OR IGNORE kept the first partial sync of
// each day forever (09-12 read 27 steps, 09-13 19 — every day 08-24..09-13
// held whatever the first sync after midnight saw). For these sources a
// re-sent key with a DIFFERENT payload appends a revision row
// ("steps:2026-09-12~r1", supersedes = the row it replaces); the same payload
// is still a duplicate. Everything else keeps first-write-wins.
//
// An entry is a whole source ("health") or one source/kind. The audience
// per-day snapshots joined 2026-09-14: PostHog re-sent the same 30 days on every
// 6-hour sync with no key at all, so `posthog/site-day` held 12,074 rows of
// which 8,579 were byte-identical copies (`ops/db.sh "select count(*),
// count(distinct payload) from observations where source='posthog' and
// kind='site-day'"`), and a 1,000-row read of "the last 31 days" reached back
// only ~20. Keyed and revisable, a day gets a new row only when its numbers move.
// New registers these; see Kind and Register (ingest.go).
var revisable = []Kind{
	{Source: "health", Revisable: true},
	{Source: "posthog", Kind: "site-day", Revisable: true},
	{Source: "posthog", Kind: "site-totals", Revisable: true},
	{Source: "youtube", Kind: "channel-stats", Revisable: true},
}

// BaseKey strips a revision suffix: "steps:2026-09-12~r2" → "steps:2026-09-12".
func BaseKey(k string) string {
	if i := strings.LastIndex(k, "~r"); i >= 0 {
		return k[:i]
	}
	return k
}

type Store struct {
	db      *store.DB
	BlobDir string
	// IntakeDir: `data/imports/intake`, the in-box a session reaches for a
	// file to import or file away. A file the owner sends a session (an
	// `app/upload`) is saved here too, under its own name (PutIntake), so a
	// document dragged onto a chat is in the intake the moment it lands and
	// never only a hash under blobs/. "" = no copy (tests that never set it).
	IntakeDir string

	mu    sync.RWMutex
	kinds []Kind // Register
}

func New(db *store.DB, blobDir string) (*Store, error) {
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		return nil, err
	}
	repairBlobModes(blobDir)
	s := &Store{db: db, BlobDir: blobDir}
	for _, k := range revisable {
		s.Register(k)
	}
	return s, nil
}

// PutBlob stores bytes under sha256/<hash>.<ext>; idempotent.
func (s *Store) PutBlob(r io.Reader, ext string) (ref string, size int64, err error) {
	ref, size, _, err = s.PutBlobNew(r, ext)
	return ref, size, err
}

// PutBlobNew is PutBlob that also says whether the bytes were new to the
// disk: false when the blob was already stored, so a meter on the disk's
// growth charges a resend nothing (life-distributable#327).
func (s *Store) PutBlobNew(r io.Reader, ext string) (ref string, size int64, fresh bool, err error) {
	tmp, err := os.CreateTemp(s.BlobDir, ".upload-*")
	if err != nil {
		return "", 0, false, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(tmp, h), r)
	tmp.Close()
	if err != nil {
		return "", 0, false, err
	}
	if size == 0 {
		return "", 0, false, errors.New("empty blob")
	}
	// The ext is an upload's own filename (server/obs.go): letters and
	// digits only, or a quote in a name lands in the ref.
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if !blobExt.MatchString(ext) {
		ext = "bin"
	}
	sum := hex.EncodeToString(h.Sum(nil))
	ref = fmt.Sprintf("sha256/%s/%s.%s", sum[:2], sum, ext)
	dst := filepath.Join(s.BlobDir, filepath.FromSlash(ref))
	if _, err := os.Stat(dst); err == nil {
		return ref, size, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", 0, false, err
	}
	// CreateTemp makes the file 0600, and a rename keeps that: the session
	// user (threads/runas.go) then got EACCES on every photo the owner sent
	// from the phone.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", 0, false, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", 0, false, err
	}
	return ref, size, true, nil
}

// repairBlobModes makes every blob written before PutBlob's chmod readable
// by the session user, as the blob folder itself already is.
func repairBlobModes(dir string) {
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Mode().Perm()&0o044 != 0o044 {
			os.Chmod(p, fi.Mode().Perm()|0o044)
		}
		return nil
	})
}

// PutIntake saves the blob at ref into IntakeDir under its own name — the
// name the owner's file had, made one safe path component — and returns the
// absolute path ("" when there is no IntakeDir). The same bytes under the
// same name are the same file (a second send of the same statement changes
// nothing); a different file under a taken name becomes name-2, name-3…
// Nothing here is ever overwritten.
func (s *Store) PutIntake(ref, name string) (string, error) {
	if s.IntakeDir == "" {
		return "", nil
	}
	src, err := s.BlobPath(ref)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	return s.putIntake(intakeName(name, filepath.Ext(src)), data)
}

// PutIntakeText saves text pasted into a message (threads: a paste of 100+
// lines) into IntakeDir as name, by PutIntake's rules: the session Reads it
// from there like a file the owner sent.
func (s *Store) PutIntakeText(name, text string) (string, error) {
	if s.IntakeDir == "" {
		return "", nil
	}
	return s.putIntake(intakeName(name, ".txt"), []byte(text))
}

func (s *Store) putIntake(name string, data []byte) (string, error) {
	if err := os.MkdirAll(s.IntakeDir, 0o755); err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	// The whole file is written to a hidden temp beside the in-box first and
	// hard-linked in under the free name: the link fails if the name is
	// taken, so the check and the claim are one step. A read-then-write let
	// two uploads under one name in flight at once both see it free, and the
	// second overwrote the first; a reader never sees a half-written copy.
	tmp, err := os.CreateTemp(s.IntakeDir, ".intake-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", err
	}
	for i := 1; i <= 99; i++ {
		cand := name
		if i > 1 {
			cand = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		dst := filepath.Join(s.IntakeDir, cand)
		err := os.Link(tmp.Name(), dst)
		if err == nil {
			return dst, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		have, err := os.ReadFile(dst)
		if errors.Is(err, os.ErrNotExist) {
			continue // renamed away since the link: the next name
		}
		if err != nil {
			return "", err
		}
		if bytes.Equal(have, data) {
			return dst, nil
		}
	}
	return "", errors.New("intake: too many files named " + name)
}

// intakeName: the upload's name as one path component — its base name,
// anything but letters, digits, space and ._-() replaced by _, no leading
// dot — with the blob's extension when the name has none. An empty name is
// "upload".
func intakeName(name, blobExt string) string {
	name = filepath.Base(strings.TrimSpace(name))
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ' ', c == '.', c == '_', c == '-', c == '(', c == ')':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	name = strings.Trim(b.String(), " .")
	if name == "" {
		name = "upload"
	}
	if filepath.Ext(name) == "" && blobExt != "" {
		name += strings.ToLower(blobExt)
	}
	return name
}

// IntakePath: where an upload's intake copy is, "" when it never had one or
// it is gone (a session renamed it `loaded_…`, the owner deleted it).
func (s *Store) IntakePath(ref string) string {
	rows, err := s.db.Query(`SELECT payload FROM observations WHERE blob_ref=? AND kind='upload' ORDER BY id DESC LIMIT 5`, ref)
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var pl struct {
			IntakePath string `json:"intake_path"`
		}
		if json.Unmarshal([]byte(raw), &pl) != nil || pl.IntakePath == "" {
			continue
		}
		if _, err := os.Stat(pl.IntakePath); err == nil {
			return pl.IntakePath
		}
	}
	return ""
}

var (
	blobExt = regexp.MustCompile(`^[a-z0-9]{1,8}$`)
	// The hash part is exact; the ext only refuses what could break out of
	// a quoted ref or a path (blobs from before PutBlob checked it may carry
	// an odd one).
	blobRef = regexp.MustCompile(`^sha256/([0-9a-f]{2})/([0-9a-f]{64})\.[^/\\"'<>&` + "`" + `\x00-\x1f]{1,32}$`)
)

func (s *Store) BlobPath(ref string) (string, error) {
	m := blobRef.FindStringSubmatch(ref)
	if m == nil || m[1] != m[2][:2] || strings.Contains(ref, "..") {
		return "", errors.New("bad blob ref")
	}
	p := filepath.Join(s.BlobDir, filepath.FromSlash(ref))
	if _, err := os.Stat(p); err != nil {
		return "", err
	}
	return p, nil
}

// PruneQuotaHeartbeats deletes the hub's own plan-quota readings (source
// `spend`, kind `quota` — written every 10 minutes by cmd/hub's quotaHistory)
// older than `before`, and returns how many went. They are a heartbeat, not
// evidence: the Spend page reads the last 8 h of them and nothing else reads
// them at all (docs/reviews/2026-08-28-followups.md §3). Both identifiers are
// literals in the statement on purpose — every other kind in this table is
// something a finance or audience session may cite years from now, so there
// is no general prune here and none may be added; a delete of anything else
// goes through `lifectl propose --kind delete`.
func (s *Store) PruneQuotaHeartbeats(before time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM observations WHERE source='spend' AND kind='quota' AND ts < ?`, store.TS(before))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Keys returns the uniq_keys already stored for (source, kind) — what a
// connector needs to know which remote objects it can skip fetching.
func (s *Store) Keys(source, kind string) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT uniq_key FROM observations WHERE source=? AND kind=? AND uniq_key IS NOT NULL`, source, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

type Query struct {
	Source, Kind string
	// Account matches payload.account exactly (a finance row's account name
	// or slug): one account's transactions without a client-side filter.
	Account      string
	Since, Until time.Time
	Limit        int
	// LatestBy: payload fields ("project_id", "date") that name one thing; List
	// then returns only the newest row (highest id) per distinct combination.
	// This is how a reader asks "what does each day say now" of a table that
	// may hold many copies of a day — in SQL, so a row limit can never decide
	// how many days come back.
	LatestBy []string
	// AfterID pages FORWARD through the table: only rows with a larger id,
	// oldest first. ids only grow, so a reader that keeps the last id it saw
	// (ops/trail.py) never misses a row or reads one twice — which paging by
	// ts could, with rows written late for an earlier ts or on one instant.
	// Forward asks for that order from the start (after_id=0).
	AfterID int64
	Forward bool
	// Text: the payload contains this, any case - "what do I know about X"
	// without hand-written SQL. A plain scan inside the other filters; Limit
	// still caps what comes back.
	Text string
}

var fieldName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func (s *Store) List(q Query) ([]Observation, error) {
	// a superseded reading is history, not the current value
	where := []string{"NOT EXISTS (SELECT 1 FROM observations r WHERE r.supersedes=o.id)"}
	var args []any
	if q.Source != "" {
		where = append(where, "source=?")
		args = append(args, q.Source)
	}
	if q.Kind != "" {
		where = append(where, "kind=?")
		args = append(args, q.Kind)
	}
	if q.Account != "" {
		where = append(where, "json_extract(payload,'$.account')=?")
		args = append(args, q.Account)
	}
	if q.Text != "" {
		where = append(where, "instr(lower(payload), lower(?))>0")
		args = append(args, q.Text)
	}
	if !q.Since.IsZero() {
		where = append(where, "ts>=?")
		args = append(args, store.TS(q.Since))
	}
	if !q.Until.IsZero() {
		where = append(where, "ts<?")
		args = append(args, store.TS(q.Until))
	}
	order := "ts DESC, id DESC"
	if q.AfterID > 0 || q.Forward {
		where = append(where, "id>?")
		args = append(args, q.AfterID)
		order = "id ASC"
	}
	// uniq_key comes back too: it is the row's identity within (source, kind),
	// and a reader that derives a table from these rows (internal/workouts)
	// needs it to give the same input the same derived id every rebuild.
	cond := strings.Join(where, " AND ")
	if len(q.LatestBy) > 0 {
		groups := make([]string, 0, len(q.LatestBy))
		for _, f := range q.LatestBy {
			if !fieldName.MatchString(f) {
				return nil, fmt.Errorf("obs: bad LatestBy field %q", f)
			}
			groups = append(groups, "json_extract(o.payload,'$."+f+"')")
		}
		cond = `o.id IN (SELECT MAX(o.id) FROM observations o WHERE ` + cond + ` GROUP BY ` + strings.Join(groups, ", ") + `)`
	}
	sql := `SELECT id,source,kind,ts,tz,payload,blob_ref,ingested_at,schema_version,uniq_key,supersedes FROM observations o WHERE ` + cond
	// Asking for MORE than the ceiling used to hand back 100 rows: the guard
	// read `<= 0 || > 1000` and fell through to the same default, so a caller
	// saying "give me everything" got a page. Found 2026-08-29 on the website
	// section — `Limit: 20000` over a 133-day PostHog history measured 6 days
	// and printed 22 visitors — and it was cutting the GitHub traffic history
	// and the X follower curve the same way. Too big now CLAMPS; only an unset
	// limit means "just a page".
	const maxRows = 50000
	switch {
	case q.Limit <= 0:
		q.Limit = 100
	case q.Limit > maxRows:
		q.Limit = maxRows
	}
	sql += fmt.Sprintf(" ORDER BY %s LIMIT %d", order, q.Limit)
	rows, err := s.db.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Observation{}
	for rows.Next() {
		var o Observation
		var ts, ing, payload string
		var blob, uniq *string
		var sup *int64
		if err := rows.Scan(&o.ID, &o.Source, &o.Kind, &ts, &o.TZ, &payload, &blob, &ing, &o.SchemaVersion, &uniq, &sup); err != nil {
			return nil, err
		}
		o.TS, _ = time.Parse(time.RFC3339Nano, ts)
		o.IngestedAt, _ = time.Parse(time.RFC3339Nano, ing)
		o.Payload = json.RawMessage(payload)
		if blob != nil {
			o.BlobRef = *blob
		}
		if uniq != nil {
			o.UniqKey = *uniq
		}
		if sup != nil {
			o.Supersedes = *sup
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Counts by source/kind — the "what data do we have" view.
type Count struct {
	Source string    `json:"source"`
	Kind   string    `json:"kind"`
	N      int       `json:"n"`
	First  time.Time `json:"first"`
	Last   time.Time `json:"last"`
}

func (s *Store) Counts() ([]Count, error) {
	rows, err := s.db.Query(`SELECT source, kind, COUNT(*), MIN(ts), MAX(ts) FROM observations o WHERE NOT EXISTS (SELECT 1 FROM observations r WHERE r.supersedes=o.id) GROUP BY source, kind ORDER BY MAX(ts) DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Count{}
	for rows.Next() {
		var c Count
		var f, l string
		if err := rows.Scan(&c.Source, &c.Kind, &c.N, &f, &l); err != nil {
			return nil, err
		}
		c.First, _ = time.Parse(time.RFC3339Nano, f)
		c.Last, _ = time.Parse(time.RFC3339Nano, l)
		out = append(out, c)
	}
	return out, rows.Err()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
