package threads

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// openRunFile opens a file in the runs folder for the hub to write. The
// session user may add files there (session-user-prep.sh's ACL), so a run's
// name could already be a link it planted to a file of the owner's, and the
// hub would write through it with the owner's rights. A symlink fails the open
// (O_NOFOLLOW), and a hard link or anything but a plain file is refused
// before a byte is written.
func openRunFile(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); !st.Mode().IsRegular() || !ok || sys.Nlink != 1 {
			err = errors.New("not a plain file of its own: " + path)
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// writeRunFile is os.WriteFile through openRunFile.
func writeRunFile(path string, b []byte) error {
	f, err := openRunFile(path, os.O_CREATE)
	if err != nil {
		return err
	}
	if err = f.Truncate(0); err == nil {
		_, err = f.Write(b)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// RunAs starts session processes as another macOS user (config session_user),
// so a session cannot write the owner's checkout, read ops/secrets or write
// the database. Empty User = sessions run as the hub's own user, as before.
//
// Normal Claude sign-in cannot save under sudo: that user's login keychain is
// locked. A `claude setup-token` token in a file in that user's home needs no
// keychain and no one logged in (sessionUserEnv).
type RunAs struct {
	User      string // the macOS user; sudoers lets the hub's user act as it
	ClaudeBin string // absolute; that user's own install
	TmuxBin   string // absolute: sudo's secure_path has no Homebrew
	// CloneRoot holds each session's own clone, th-<id>: that user cannot write
	// the main checkout, so it works in a clone and lands through the hub
	// (server/land.go).
	CloneRoot string
	// Repo is the main checkout (config Root): the project whose sessions get
	// a clone. A session of another project runs in its own directory.
	Repo string
}

// asSession runs one command as the session user, or as the hub's own.
func (m *Manager) asSession(name string, args ...string) ([]byte, error) {
	if m.RunAs.User == "" {
		return m.Run(name, args...)
	}
	return m.Run("/usr/bin/sudo", append([]string{"-n", "-H", "-u", m.RunAs.User, name}, args...)...)
}

// tmux runs one tmux command on the server that holds the session processes,
// which belongs to the session user when RunAs is on.
func (m *Manager) tmux(args ...string) ([]byte, error) {
	if m.RunAs.User == "" {
		return m.Run("tmux", args...)
	}
	return m.Run("/usr/bin/sudo", append([]string{"-n", "-H", "-u", m.RunAs.User, m.RunAs.TmuxBin}, args...)...)
}

// sessionClaudeBin is the CLI a session process runs.
func (m *Manager) sessionClaudeBin() string {
	if m.RunAs.User == "" {
		return m.ClaudeBin
	}
	return m.RunAs.ClaudeBin
}

// sessionUserEnv is what a session process needs that sudo clears: its login,
// the UTF-8 locale tmux wants, and Homebrew, its CLI and the main checkout's
// ops/bin (lifectl, which its grant names bare) on PATH. Expanded by the
// session user's own shell, so the hub never reads the token. A session as
// the hub's own user still needs ops/bin first on PATH, as a job gets it
// (sched.jobEnv): launchd and the login profile never put it there, and its
// grant names lifectl bare (#263).
func (m *Manager) sessionUserEnv() string {
	if m.RunAs.User == "" {
		env := ownerTokenEnv()
		if b := m.feedBin(); filepath.IsAbs(b) {
			return env + ` PATH=` + shellQuote(filepath.Dir(b)) + `:"$PATH"`
		}
		return env
	}
	return ` CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-token")" LANG=en_US.UTF-8 PATH=` +
		shellQuote(filepath.Join(m.RunAs.Repo, "ops", "bin")) + `:/opt/homebrew/bin:"$HOME/.local/bin":"$PATH"`
}

// ownerTokenEnv: a hub run as a daemon (ops/hub.sh daemon) has no login
// Keychain, so it starts with Claude's token from ~/.claude-token in its
// environment. The sessions' tmux server outlives a hub restart and keeps the
// environment it began with, so a session's own shell reads the file again at
// each start: a renewed token reaches it, and the value is never on the tmux
// command line. A hub launched any other way adds nothing.
func ownerTokenEnv() string {
	if os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") == "" || !fileExists(filepath.Join(os.Getenv("HOME"), ".claude-token")) {
		return ""
	}
	return ` CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-token")"`
}

// cloneLinks: git-ignored paths a clone reaches in the main checkout. data/
// (read through the hub; the session user cannot write it) and ops/hub.json,
// which lifectl and ops/hublib.py read. Never ops/secrets (that user cannot
// read it) and never ops/logs or ops/bin: a clone's logs and builds are its own.
var cloneLinks = []string{"data", "ops/hub.json"}

// sessionDir: the directory a thread's process runs in. As the session user,
// a session of the main checkout gets its own clone, caught up to main before
// each start. Any failure falls back to the shared checkout (logged): a
// session that runs, read-only, beats one that does not.
func (m *Manager) sessionDir(t Thread, dir string) string {
	if m.RunAs.User == "" || m.RunAs.CloneRoot == "" || filepath.Clean(dir) != filepath.Clean(m.RunAs.Repo) {
		return dir
	}
	wt := filepath.Join(m.RunAs.CloneRoot, "th-"+t.ID)
	if m.cloneExists(wt) {
		m.catchUp(t, wt)
		return wt
	}
	got := m.sessionClone(t, dir, wt)
	// A session that began in the shared tree has its transcript filed under
	// that directory: `--resume` from the clone would find nothing.
	if got == wt && t.ClaudeSessionID != "" && !m.transcriptUnder(wt, t.ClaudeSessionID) {
		m.carryTranscript(t, wt)
	}
	return got
}

// catchUp brings a clone's branch up to main before a process starts in it,
// when that is a fast-forward. A branch with unlanded commits is rebased onto
// main when its tree is clean: a clone that only fast-forwarded kept the
// scripts it was made with, so a fix to ops/land.sh never reached it and its
// commits could never leave. A conflict is aborted, and a dirty tree (rebase
// refuses it) is left as it is. A conflict whose every commit main already
// has under the same subject (landed under a new hash, then main moved on)
// moves the branch to main, the old tip kept on th-<id>-landed; otherwise
// such a clone conflicts at every start and keeps running old code.
func (m *Manager) catchUp(t Thread, wt string) {
	if _, err := m.asSession("git", "-C", wt, "fetch", "--quiet", "origin", "main"); err != nil {
		return
	}
	if _, err := m.asSession("git", "-C", wt, "merge", "--ff-only", "--quiet", "origin/main"); err == nil {
		return
	}
	out, err := m.asSession("git", "-C", wt, "rebase", "--quiet", "origin/main")
	if err == nil {
		return
	}
	m.asSession("git", "-C", wt, "rebase", "--abort")
	if m.allLanded(wt) {
		m.asSession("git", "-C", wt, "branch", "-f", "th-"+t.ID+"-landed", "HEAD")
		// --keep never touches a dirty tree: it refuses instead.
		out2, err2 := m.asSession("git", "-C", wt, "reset", "--keep", "--quiet", "origin/main")
		if err2 == nil {
			log.Printf("thread %s: clone's commits already on main: moved to main (old tip th-%s-landed)", t.ID, t.ID)
			return
		}
		out = out2
	}
	log.Printf("thread %s: clone not caught up to main: %s", t.ID, strings.TrimSpace(string(out)))
}

// allLanded: every commit the clone has and main lacks has a commit on main
// since the two forked with the same author, author time and subject, which a
// rebase keeps. The subject alone took two different "Fix parser" commits for
// one and reset unlanded work (#166).
func (m *Manager) allLanded(wt string) bool {
	const key = "--format=%ae %at %s"
	mine, err := m.asSession("git", "-C", wt, "log", key, "origin/main..HEAD")
	if err != nil {
		return false
	}
	theirs, err := m.asSession("git", "-C", wt, "log", key, "HEAD..origin/main")
	if err != nil {
		return false
	}
	onMain := map[string]bool{}
	for _, s := range strings.Split(string(theirs), "\n") {
		onMain[strings.TrimSpace(s)] = true
	}
	n := 0
	for _, s := range strings.Split(string(mine), "\n") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if !onMain[s] {
			return false
		}
		n++
	}
	return n > 0
}

// sessionClone: the session user's own clone of the main checkout, on branch
// th-<id>, which it lands through the hub (ops/land.sh, POST /api/v1/land).
func (m *Manager) sessionClone(t Thread, dir, wt string) string {
	if out, err := m.asSession("git", "clone", "--quiet", "--no-hardlinks", dir, wt); err != nil {
		log.Printf("thread %s: clone: %v %s; running in the shared tree", t.ID, err, strings.TrimSpace(string(out)))
		return dir
	}
	if _, err := m.asSession("git", "-C", wt, "checkout", "--quiet", "th-"+t.ID); err != nil {
		if out, err := m.asSession("git", "-C", wt, "checkout", "--quiet", "-b", "th-"+t.ID, "origin/main"); err != nil {
			log.Printf("thread %s: clone branch: %v %s; running in the shared tree", t.ID, err, strings.TrimSpace(string(out)))
			return dir
		}
	}
	for _, p := range cloneLinks {
		src := filepath.Join(dir, p)
		if !fileExists(src) {
			continue
		}
		if out, err := m.asSession("ln", "-s", src, filepath.Join(wt, p)); err != nil {
			log.Printf("thread %s: clone link %s: %v %s", t.ID, p, err, strings.TrimSpace(string(out)))
		}
	}
	if out, err := m.asSession("mkdir", "-p", filepath.Join(wt, "ops", "logs")); err != nil {
		log.Printf("thread %s: clone ops/logs: %v %s", t.ID, err, strings.TrimSpace(string(out)))
	}
	return wt
}

// cliProjectSlug: the CLI's projects/ folder name for a cwd: every character
// that is not a letter or digit becomes '-'.
func cliProjectSlug(cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// carryTranscript copies a session's transcript from wherever the CLI filed
// it to the folder for its clone, so `--resume` there finds the conversation.
func (m *Manager) carryTranscript(t Thread, wt string) {
	if m.Transcripts == "" {
		return
	}
	src, _ := filepath.Glob(filepath.Join(m.Transcripts, "*", t.ClaudeSessionID+".jsonl"))
	if len(src) == 0 {
		return
	}
	dst := filepath.Join(m.Transcripts, cliProjectSlug(wt))
	m.asSession("mkdir", "-p", dst)
	if out, err := m.asSession("cp", src[0], filepath.Join(dst, t.ClaudeSessionID+".jsonl")); err != nil {
		log.Printf("thread %s: transcript to clone: %v %s", t.ID, err, strings.TrimSpace(string(out)))
	}
}

// transcriptUnder: the CLI filed session id's transcript under cwd.
func (m *Manager) transcriptUnder(cwd, id string) bool {
	return m.Transcripts != "" && fileExists(filepath.Join(m.Transcripts, cliProjectSlug(cwd), id+".jsonl"))
}

// cloneExists asks as the session user, whose home the hub's user may not be
// able to list.
func (m *Manager) cloneExists(p string) bool {
	if _, err := os.Lstat(p); err == nil {
		return true
	}
	_, err := m.asSession("test", "-d", p)
	return err == nil
}
