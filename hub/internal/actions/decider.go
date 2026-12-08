package actions

// The second credential.
//
// Every gated action needs the owner's approval, but without this "the
// owner" means "whoever holds the hub token" — and every session holds the
// hub token, because it is in ops/secrets/hub.token, in the prompt footer, and
// in lifectl's environment. A session that swallowed an injected instruction
// could therefore propose a money/delete/commit action and approve its own
// proposal in the next tool call.
//
// The decider secret closes that: approve/deny also require a value that
// exists only on the owner's phone (Keychain) and in their browser
// (localStorage).
// The hub never stores the secret — only its SHA-256, in a file beside
// hub.token. A session can read that hash and learn nothing: the secret is
// 100 bits of randomness, so there is nothing to guess.
//
// It is armed by ops/decider-set.sh, which refuses to run without a terminal,
// so no session can mint one either. While no hash file exists, approve/deny
// behave exactly as they always did.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"life/hub/internal/store"
)

type Decider struct {
	path string
	db   *store.DB
}

func NewDecider(hashPath string) *Decider { return &Decider{path: hashPath} }

// Decider is the queue's: once a hash has been seen, the hub's database
// remembers it was armed, so emptying or deleting the file afterwards no
// longer falls back to the hub token alone (a session can write files, and an
// empty decider.hash used to make every approval the token's). Nothing but
// the hub writes its database.
func (q *Queue) Decider(hashPath string) *Decider {
	if q == nil {
		return NewDecider(hashPath)
	}
	return &Decider{path: hashPath, db: q.db}
}

const armedKey = "decider_armed"

// pinKey holds the hash the hub first saw, beside the latch: a file a session
// rewrote with the hash of a code of its own no longer matches it, so every
// decision is refused and logged as tampering (#182: with no session_user a
// session runs as the owner and can write the file).
// Only ops/decider-set.sh moves it, from a terminal, with the new file.
const pinKey = "decider_hash"

// Armed reports whether a decider secret has been set. Never armed = the old
// behaviour, so a fresh hub works before the owner runs ops/decider-set.sh.
// Armed once = armed for good: a missing or empty file then refuses every
// decision (Verify has no hash to match) until decider-set.sh writes a new
// one.
func (d *Decider) Armed() bool {
	if h := d.hash(); h != "" {
		if d.db != nil {
			now := time.Now().UTC().Format(time.RFC3339)
			if d.db.Setting(armedKey) == "" {
				d.db.SetSetting(armedKey, now)
			}
			if d.db.Setting(pinKey) == "" {
				d.db.SetSetting(pinKey, h)
			}
		}
		return true
	}
	return d.db != nil && d.db.Setting(armedKey) != ""
}

// Tampered: the hash file no longer holds the hash the hub pinned.
func (d *Decider) Tampered() bool {
	if d == nil || d.db == nil {
		return false
	}
	pin := d.db.Setting(pinKey)
	return pin != "" && d.hash() != pin
}

func (d *Decider) hash() string {
	if d == nil || d.path == "" {
		return ""
	}
	b, err := os.ReadFile(d.path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// SetAt is when the code the hub holds was made: the hash file's write time
// (decider-set.sh replaces the file, so it is the last rotation). Zero when
// unarmed. It is the one fact about the current code that is not a secret,
// and it is what a refused code gets compared with, so a refusal can say
// which side is older with a date on each.
func (d *Decider) SetAt() time.Time {
	if d == nil || d.path == "" {
		return time.Time{}
	}
	fi, err := os.Stat(d.path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// deciderDashes are the hyphens a keyboard or a password manager may put
// where the code has "-": U+2010 hyphen, U+2011 non-breaking hyphen, U+2012
// figure dash, U+2013 en dash, U+2014 em dash, U+2212 minus sign. The same
// six as the phone's (HubClient.swift normalizeDecider) and secrets.Redact's
// decider pattern.
var deciderDashes = func() *strings.Replacer {
	var pairs []string
	for _, r := range []rune{0x2010, 0x2011, 0x2012, 0x2013, 0x2014, 0x2212} {
		pairs = append(pairs, string(r), "-")
	}
	return strings.NewReplacer(pairs...)
}()

// normalizeDecider turns a typed or pasted decider code into the form whose
// hash decider-set.sh stores: uppercase, ASCII dashes, no spaces. It is done
// here, in the hub, so every client is covered: the phone already did it and
// the console only uppercased, so a code with a smart dash worked on one and
// was refused as wrong on the other (#321). Every code ever armed is
// NewSecret's or decider-set.sh's alphabet, uppercase with ASCII dashes, so
// this never changes what an armed code hashes to.
func normalizeDecider(s string) string {
	s = deciderDashes.Replace(strings.ToUpper(s))
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// deciderShape is NewSecret's shape: four groups of five from its alphabet.
var deciderShape = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{5}(?:-[0-9A-HJKMNP-TV-Z]{5}){3}$`)

// Verify is constant-time and never logs the secret.
func (d *Decider) Verify(secret string) bool {
	want := d.hash()
	secret = normalizeDecider(secret)
	if want == "" || secret == "" || d.Tampered() {
		return false
	}
	sum := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(want)) == 1
}

// Arm stores the hash of secret (mode 0600). The secret itself is the
// caller's to hand to the owner and forget. Only a code of NewSecret's shape
// (100 bits) is taken: GET /decider answers whether a code is right, so a
// shorter one could be guessed through it (#321).
func (d *Decider) Arm(secret string) error {
	secret = normalizeDecider(secret)
	if !deciderShape.MatchString(secret) {
		return errors.New("decider secret must be NewSecret's shape: XXXXX-XXXXX-XXXXX-XXXXX")
	}
	sum := sha256.Sum256([]byte(secret))
	h := hex.EncodeToString(sum[:])
	if err := os.WriteFile(d.path, []byte(h+"\n"), 0o600); err != nil {
		return err
	}
	if d.db != nil {
		return d.db.SetSetting(pinKey, h)
	}
	return nil
}

// Refused records an approve/deny that arrived without a valid decider code.
// It belongs in the action's own audit trail: a session trying to approve its
// own proposal is the exact event this whole mechanism exists to catch.
// A refusal it could not record is returned, never only logged, so the caller
// says so beside its own refusal line; an id that names no action writes no
// row (the trail holds actions, not whatever id a caller sent).
func (q *Queue) Refused(id, via string, tampered bool) error {
	note := "approve/deny without a valid decider code"
	if tampered {
		note = "refused: decider.hash differs from the hash the hub armed with (rewritten outside decider-set.sh)"
	}
	s := eventStmt(id, "refused", via, note)
	res, err := q.db.Exec(`INSERT INTO action_events (action_id, ts, event, actor, note) SELECT ?,?,?,?,? WHERE EXISTS (SELECT 1 FROM items WHERE id=? AND src='action')`, append(s.Args, id)...)
	if err != nil {
		return fmt.Errorf("refused %s: trail row not written: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("refused %s: no such action, no trail row", id)
	}
	return nil
}

// NewSecret returns 100 bits of randomness in Crockford-ish base32, grouped
// for typing by hand: XXXXX-XXXXX-XXXXX-XXXXX.
func NewSecret() (string, error) {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // no I, L, O, U
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	var sb strings.Builder
	for i, c := range b {
		if i > 0 && i%5 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return sb.String(), nil
}
