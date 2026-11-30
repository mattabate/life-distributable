package threads

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunAsOffIsPlainTmux(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	var got string
	m := &Manager{ClaudeBin: "/hub/claude", Run: func(n string, a ...string) ([]byte, error) {
		got = strings.Join(append([]string{n}, a...), " ")
		return nil, nil
	}}
	m.tmux("has-session", "-t", "x")
	if got != "tmux has-session -t x" {
		t.Fatalf("off: %q", got)
	}
	if m.sessionClaudeBin() != "/hub/claude" || m.sessionUserEnv() != "" {
		t.Fatalf("off: bin %q env %q", m.sessionClaudeBin(), m.sessionUserEnv())
	}
	if d := m.sessionDir(Thread{ID: "a"}, "/repo"); d != "/repo" {
		t.Fatalf("off: dir %q", d)
	}
}

// #263: a session as the hub's own user gets ops/bin first on PATH too, so
// its bare `lifectl` grant finds the command; never the token line.
func TestRunAsOffStillPutsOpsBinOnPath(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	m := &Manager{FeedBin: "/repo/ops/bin/lifectl"}
	env := m.sessionUserEnv()
	if !strings.Contains(env, "PATH=") || !strings.Contains(env, "/repo/ops/bin") || !strings.HasSuffix(env, `:"$PATH"`) {
		t.Fatalf("off: env %q", env)
	}
	if strings.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Fatalf("off: token line in %q", env)
	}
}

// A hub run as a daemon (ops/hub.sh daemon) has the token in its own
// environment; its sessions' shells read ~/.claude-token at each start, since
// the tmux server keeps the environment it began with. Without the file, or
// without the daemon's variable, nothing is added.
func TestDaemonHubSessionsReadTheTokenFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "from-the-daemon")
	m := &Manager{FeedBin: "/repo/ops/bin/lifectl"}
	if env := m.sessionUserEnv(); strings.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Fatalf("no file: env %q", env)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude-token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := m.sessionUserEnv()
	if !strings.Contains(env, `CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-token")"`) || !strings.Contains(env, "/repo/ops/bin") {
		t.Fatalf("daemon: env %q", env)
	}
	if strings.Contains(env, "from-the-daemon") {
		t.Fatalf("the value itself is in %q", env)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	if env := m.sessionUserEnv(); strings.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Fatalf("agent hub: env %q", env)
	}
}

func TestRunAsOnGoesThroughSudoAndNeverReadsTheToken(t *testing.T) {
	var got string
	m := &Manager{ClaudeBin: "/hub/claude", RunAs: RunAs{User: "life-agent", ClaudeBin: "/agent/claude", TmuxBin: "/brew/tmux"},
		Run: func(n string, a ...string) ([]byte, error) {
			got = strings.Join(append([]string{n}, a...), " ")
			return nil, nil
		}}
	m.tmux("kill-session", "-t", "x")
	// -n: a sudo that wants a password fails at once instead of hanging the hub.
	if got != "/usr/bin/sudo -n -H -u life-agent /brew/tmux kill-session -t x" {
		t.Fatalf("on: %q", got)
	}
	if m.sessionClaudeBin() != "/agent/claude" {
		t.Fatalf("on: bin %q", m.sessionClaudeBin())
	}
	// The session user's shell reads the file: the value is never in the hub.
	if env := m.sessionUserEnv(); !strings.Contains(env, `"$(cat "$HOME/.claude-token")"`) {
		t.Fatalf("on: env %q", env)
	}
}

// The session user may add files to the runs folder, so a run file's name may
// already be its link to a file of the owner's: the hub refuses to write
// through a symlink or a hard link, and leaves the target as it was.
func TestRunFilesRefuseAPlantedLink(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "hub.token")
	os.WriteFile(secret, []byte("owner-secret"), 0o600)
	os.Symlink(secret, filepath.Join(dir, "sym.tok"))
	os.Link(secret, filepath.Join(dir, "hard.tok"))
	for _, name := range []string{"sym.tok", "hard.tok"} {
		if err := writeRunFile(filepath.Join(dir, name), []byte("s1.th.mac")); err == nil {
			t.Errorf("%s: written", name)
		}
		if f, err := openRunFile(filepath.Join(dir, name), os.O_APPEND); err == nil {
			f.Close()
			t.Errorf("%s: opened to append", name)
		}
	}
	if b, _ := os.ReadFile(secret); string(b) != "owner-secret" {
		t.Fatalf("target changed: %q", b)
	}
	// A plain file is created, then overwritten whole.
	p := filepath.Join(dir, "ok.err")
	if err := writeRunFile(p, []byte("a longer first text")); err != nil {
		t.Fatal(err)
	}
	if err := writeRunFile(p, []byte("short")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "short" {
		t.Fatalf("plain file: %q", b)
	}
}

// As the session user, a session of the main checkout starts in a clone of its
// own on branch th-<id>, made and linked as that user, never with ops/secrets;
// the process runs there through sudo with its own token. A session of
// another project runs where it always did.
func TestSessionCloneAsSessionUser(t *testing.T) {
	dir := t.TempDir()
	m, _, _ := setupAt(t, dir)
	os.MkdirAll(filepath.Join(dir, "ops", "secrets"), 0o700)
	os.MkdirAll(filepath.Join(dir, "data"), 0o700)
	os.WriteFile(filepath.Join(dir, "ops", "hub.json"), []byte("{}"), 0o600)
	clones := filepath.Join(t.TempDir(), "worktrees")
	m.RunAs = RunAs{User: "life-agent", ClaudeBin: "/agent/claude", TmuxBin: "/brew/tmux", CloneRoot: clones, Repo: dir}
	m.SessionToken = func(id string) string { return "s1." + id }
	var cmds []string
	m.Run = func(n string, a ...string) ([]byte, error) {
		c := strings.Join(append([]string{n}, a...), " ")
		if strings.Contains(c, "has-session") {
			return nil, nil
		}
		cmds = append(cmds, c)
		if strings.Contains(c, " test -d ") || strings.Contains(c, "checkout --quiet th-") {
			return nil, errors.New("no")
		}
		return nil, nil
	}
	th, err := m.Create("", "life", "", "Hello", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(clones, "th-"+th.ID)
	all := strings.Join(cmds, "\n")
	sudo := "/usr/bin/sudo -n -H -u life-agent "
	for _, want := range []string{
		sudo + "git clone --quiet --no-hardlinks " + dir + " " + wt,
		sudo + "git -C " + wt + " checkout --quiet -b th-" + th.ID + " origin/main",
		sudo + "ln -s " + filepath.Join(dir, "data") + " " + filepath.Join(wt, "data"),
		sudo + "ln -s " + filepath.Join(dir, "ops", "hub.json") + " " + filepath.Join(wt, "ops", "hub.json"),
		sudo + "mkdir -p " + filepath.Join(wt, "ops", "logs"),
		sudo + "/brew/tmux new-session -d -s ",
		"-c " + wt + " ",
		`LIFE_SESSION_TOKEN="$(cat `,
		"'/agent/claude'",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "s1."+th.ID) {
		t.Errorf("the session token is on a command line:\n%s", all)
	}
	for _, c := range cmds {
		if strings.Contains(c, " ln ") && strings.Contains(c, "secrets") {
			t.Errorf("a clone links ops/secrets: %s", c)
		}
	}

	// A second start finds the clone and catches it up instead.
	cmds = nil
	m.Run = func(n string, a ...string) ([]byte, error) {
		cmds = append(cmds, strings.Join(append([]string{n}, a...), " "))
		return nil, nil
	}
	if d := m.sessionDir(th, dir); d != wt {
		t.Fatalf("second start: %q", d)
	}
	if got := strings.Join(cmds, "\n"); !strings.Contains(got, sudo+"git -C "+wt+" merge --ff-only --quiet origin/main") || strings.Contains(got, "clone") {
		t.Errorf("second start:\n%s", got)
	}

	// A clone with unlanded commits never fast-forwards, so it kept the
	// scripts it was made with: it is rebased onto main, and a rebase that
	// stops is aborted.
	for _, rebaseFails := range []bool{false, true} {
		cmds = nil
		m.Run = func(n string, a ...string) ([]byte, error) {
			line := strings.Join(append([]string{n}, a...), " ")
			cmds = append(cmds, line)
			if strings.Contains(line, " merge --ff-only ") || (rebaseFails && strings.Contains(line, " rebase --quiet ")) {
				return nil, os.ErrInvalid
			}
			return nil, nil
		}
		m.catchUp(th, wt)
		want := []string{
			sudo + "git -C " + wt + " fetch --quiet origin main",
			sudo + "git -C " + wt + " merge --ff-only --quiet origin/main",
			sudo + "git -C " + wt + " rebase --quiet origin/main",
		}
		if rebaseFails {
			want = append(want, sudo+"git -C "+wt+" rebase --abort",
				sudo+"git -C "+wt+" log --format=%ae %at %s origin/main..HEAD",
				sudo+"git -C "+wt+" log --format=%ae %at %s HEAD..origin/main")
		}
		if strings.Join(cmds, "\n") != strings.Join(want, "\n") {
			t.Errorf("diverged clone (rebase fails %v): %v", rebaseFails, cmds)
		}
	}
	// A clone whose one commit landed under a new hash while main moved on
	// conflicts at every start. A conflict whose every commit main has (same
	// author, author time and subject) moves the branch to main, the old tip
	// kept on a branch; one unlanded commit leaves the clone as it is, and so
	// does another commit of the same subject (#166: two "Fix parser" commits).
	for _, mine := range []string{
		"r@x 1730000000 Add a script\n",
		"r@x 1730000000 Add a script\nr@x 1730000500 Not landed\n",
		"r@x 1730000900 Add a script\n",
	} {
		cmds = nil
		m.Run = func(n string, a ...string) ([]byte, error) {
			line := strings.Join(append([]string{n}, a...), " ")
			cmds = append(cmds, line)
			switch {
			case strings.Contains(line, " merge --ff-only "), strings.Contains(line, " rebase --quiet "):
				return nil, os.ErrInvalid
			case strings.Contains(line, " log ") && !strings.Contains(line, "--format=%ae %at %s"):
				t.Errorf("landed check keyed by subject alone: %s", line)
			case strings.HasSuffix(line, " origin/main..HEAD"):
				return []byte(mine), nil
			case strings.HasSuffix(line, " HEAD..origin/main"):
				return []byte("g@x 1730001000 Later on main\nr@x 1730000000 Add a script\n"), nil
			}
			return nil, nil
		}
		m.catchUp(th, wt)
		all := strings.Join(cmds, "\n")
		landed := mine == "r@x 1730000000 Add a script\n"
		if got := strings.Contains(all, " reset --keep --quiet origin/main"); got != landed {
			t.Errorf("landed=%v: reset %v: %s", landed, got, all)
		}
		if got := strings.Contains(all, " branch -f th-"+th.ID+"-landed HEAD"); got != landed {
			t.Errorf("landed=%v: old tip kept %v: %s", landed, got, all)
		}
	}
	m.Run = func(n string, a ...string) ([]byte, error) {
		cmds = append(cmds, strings.Join(append([]string{n}, a...), " "))
		return nil, nil
	}

	// Another project's directory is not cloned.
	cmds = nil
	if d := m.sessionDir(Thread{ID: "b"}, "/elsewhere"); d != "/elsewhere" || len(cmds) != 0 {
		t.Errorf("other project: %q %v", d, cmds)
	}
}
