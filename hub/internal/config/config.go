// Package config loads ops/hub.json — the single place that names projects,
// ports and secret paths. Keep it boring: plain JSON, no env-var magic.
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"life/hub/internal/spend"
)

// bindsAll: an empty host or any spelling of the unspecified address, IPv6's [::] included.
func bindsAll(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.Trim(addr, "[]")
	}
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsUnspecified()
}

// onTailnet: Tailscale's own ranges or a MagicDNS name. A LAN address passed
// bindsAll and put the hub on the home network.
func onTailnet(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.Trim(addr, "[]")
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return strings.HasSuffix(strings.ToLower(host), ".ts.net")
	}
	for _, cidr := range []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"} {
		if _, n, err := net.ParseCIDR(cidr); err == nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

// Door: one open door into this hub. Gen is its key's generation, 1 or more:
// raising it retires the key handed out. Since is the day it opened. Reaches
// is the role key whose chat its words land in; Title names the sender to it.
type Door struct {
	Gen     int    `json:"gen"`
	Since   string `json:"since"`
	Title   string `json:"title"`
	Reaches string `json:"reaches"`
}

// Link: another hub's guest door. URL is that hub's https://host:port on the
// tailnet; KeyFile holds the key its owner handed over (relative = under the
// checkout, normally ops/secrets/link-<name>). Lights: that hub shares its
// lights through its door, and this hub's /api/v1/lights goes there
// (server/lights.go); at most one link says so.
type Link struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	KeyFile string `json:"key_file"`
	Lights  bool   `json:"lights,omitempty"`
	// Propose: this hub's sessions file requests with the other hub's team
	// through its POST /api/v1/guest/propose (server/propose_out.go).
	Propose bool `json:"propose,omitempty"`
	// Cats: that hub shares its litter robots and cats through its door, and
	// this hub's GET /api/v1/cats reads them there, read-only
	// (server/cats.go); at most one link says so.
	Cats bool `json:"cats,omitempty"`
}

type Project struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

type Config struct {
	// ListenAddr is the Tailscale IP:port. Never 0.0.0.0 — Load refuses it.
	ListenAddr string `json:"listen_addr"`
	CertFile   string `json:"cert_file"`
	KeyFile    string `json:"key_file"`
	TokenFile  string `json:"token_file"`
	// ClaudeProjectsDir is where Claude Code writes transcripts.
	ClaudeProjectsDir string `json:"claude_projects_dir"`
	// JobsDir stores results of headless spawn-with-prompt runs.
	JobsDir string `json:"jobs_dir"`
	// ProjectsRoot: every subdirectory becomes a project automatically.
	ProjectsRoot string    `json:"projects_root"`
	Projects     []Project `json:"projects"`
	// TmuxPrefix namespaces the tmux sessions the hub owns.
	TmuxPrefix string `json:"tmux_prefix"`
	// ClaudeBin is the absolute path to the claude CLI. launchd's PATH does
	// not include nvm/npm bins, so never rely on lookup.
	ClaudeBin string `json:"claude_bin"`
	// OwnerName is what the agent calls the person it works for (session
	// preamble, cards). Empty = "the owner".
	OwnerName string `json:"owner_name"`
	// MicInput picks the console microphone's input (ops/mic.swift):
	// "default" = whatever macOS has as the default input (AirPods when in
	// - their mic drops the music to headset quality), "builtin" = the
	// Mac's own microphone. Empty = default.
	MicInput string `json:"mic_input"`
	// ModelLadder: models for sessions, best first; a run moves down a rung
	// when the rung's plan bucket is full. Empty = spend.DefaultLadder. An
	// entry may be a family word ("opus", "sonnet"): the newest id of that
	// family this build knows (spend.ResolveLadder).
	ModelLadder []string `json:"model_ladder"`
	// ModelStepDown[i]: utilization % (shared 5h/7d or the rung's own bucket)
	// at which rung i closes, so the ladder steps down BEFORE a limit is
	// reached. Empty = spend.DefaultStepDown (85, 95).
	ModelStepDown []float64 `json:"model_step_down"`
	// ModelWeekStepDown[i]: a flat % at which a 7-day bucket closes rung i,
	// in place of the weekly pace line ([50] = the top rung only until the
	// week is half used). Empty = the pace line.
	ModelWeekStepDown []float64 `json:"model_week_step_down"`
	// ModelStrict: no session runs a model off ModelLadder's families, even
	// one pinned at birth or named by model_policy; it starts at the top.
	ModelStrict bool `json:"model_strict"`
	// ModelPolicy: which wakes run on which rung, at what effort, with what
	// caps, plus the daily budget (spend/policy.go). Missing pieces fall back
	// to spend.DefaultPolicy(); nil = the default policy entirely.
	ModelPolicy *spend.Policy `json:"model_policy"`
	// AutoCompactWindow caps how large a session's context may grow before the
	// CLI compacts it, in tokens (exported as CLAUDE_CODE_AUTO_COMPACT_WINDOW
	// on every thread run). Threads `--resume` forever, so without a cap they
	// grow monotonically and every later turn re-reads the whole transcript at
	// the cache-read rate — measured 2026-08-25: zero compactions had EVER
	// fired, because `opus[1m]` gives a 1M window and auto-compact only trips
	// near it, while the median hub turn was already re-reading 339k tokens.
	// The CLI clamps this to 100k..1M. 0 = leave the CLI's own default alone.
	AutoCompactWindow int `json:"auto_compact_window"`
	// DBPath is the SQLite file (under data/, backed up nightly).
	DBPath string `json:"db_path"`
	// SchedulePath is the cron table (ops/schedule.json).
	SchedulePath string `json:"schedule_path"`
	// BlobDir: content-addressed photo/file store (under data/).
	BlobDir string `json:"blob_dir"`
	// APNs push (needs a paid Apple Developer team). Key file, key id, team
	// id and bundle id are all needed to enable it; the .p8 key lives under
	// ops/secrets/. apns_production=false → sandbox host, which is what
	// development-signed (install-phone) builds receive from.
	APNsKeyFile    string `json:"apns_key_file"`
	APNsKeyID      string `json:"apns_key_id"`
	APNsTeamID     string `json:"apns_team_id"`
	APNsProduction bool   `json:"apns_production"`
	// APNsBundleID is the app's bundle id (the push topic) — the same value
	// as LIFE_BUNDLE_ID in app/local.yml.
	APNsBundleID string `json:"apns_bundle_id"`
	// PublicHost is host[:port] the phone reaches the hub at (the Tailscale
	// MagicDNS name + port); used to mint links such as OAuth callbacks.
	PublicHost string `json:"public_host"`
	// UsageOptIn: the setup answer to "send an anonymous weekly heartbeat?"
	// (hub/internal/usage). Recorded once; Settings is the switch after that.
	// UsageHost/UsageToken: empty = the distributable's PostHog project.
	UsageOptIn bool   `json:"usage_opt_in"`
	UsageHost  string `json:"usage_host"`
	UsageToken string `json:"usage_token"`
	// Surfaces: the setup answer to "which apps?" (phone, desktop, web);
	// empty = all three. `setup.py show` reads it to list what is left.
	Surfaces []string `json:"surfaces"`
	// ModelCap: the best model sessions may start on, one of ModelLadder (or
	// spend.DefaultLadder). Empty = the top of the ladder. The ladder below
	// the cap still steps down as buckets fill.
	ModelCap string `json:"model_cap"`
	// TimeZone is the household's wall clock, an IANA name such as
	// "America/Los_Angeles": every "today", day boundary and HH:MM schedule
	// in the hub and lifectl. Empty = the Mac's own zone (#55).
	TimeZone string `json:"time_zone"`
	// SessionTokens gives each session and scheduled job a hub token of its
	// own (server/sessiontoken.go), so a call from one is never the owner's.
	// On unless hub.json says "session_tokens": false.
	SessionTokens bool `json:"session_tokens"`
	// BrowserGen: the console cookies' generation (server/sessiontoken.go
	// BrowserToken). Raising it signs every browser out at the next hub
	// restart; the hub token stays.
	BrowserGen int `json:"browser_gen,omitempty"`
	// SessionUser starts sessions as this macOS user (threads/runas.go), which
	// cannot write the owner's checkout, ops/secrets or the database: each
	// session works in its own clone and lands through the hub (server/land.go).
	// Empty (the default) = sessions run as the hub's own user. The other four
	// default from that user's home: ~/.local/bin/claude,
	// /opt/homebrew/bin/tmux, ~/worktrees (its clones) and ~/.claude/projects
	// (its CLI's transcripts, read beside ClaudeProjectsDir).
	SessionUser        string `json:"session_user,omitempty"`
	SessionClaudeBin   string `json:"session_claude_bin,omitempty"`
	SessionTmuxBin     string `json:"session_tmux_bin,omitempty"`
	SessionWorktrees   string `json:"session_worktrees,omitempty"`
	SessionProjectsDir string `json:"session_projects_dir,omitempty"`
	// Doors: other hubs' agents that may file a request in one role's chat
	// here, by key name (server/door.go). Empty = no door is open.
	Doors map[string]Door `json:"doors,omitempty"`
	// DropPersona: the role whose chat the drop door files pictures into
	// (server/drop.go). Empty = the door is closed: no drop and no key.
	DropPersona string `json:"drop_persona,omitempty"`
	// DropGen: the drop key's generation (server/drop.go DropToken). Raising
	// it revokes a leaked key; the next one handed out is the new one.
	DropGen int `json:"drop_gen,omitempty"`
	// Links: other hubs' guest doors this hub reads and writes for the owner,
	// by name (server/link.go), each a row on Sessions. Empty = none.
	Links map[string]Link `json:"links,omitempty"`
	// Root is the repo checkout (~/life), derived at load time from the
	// config file's location (<root>/ops/hub.json); never written in the file.
	Root string `json:"-"`
}

// OpsPath joins parts under <root>/ops.
func (c *Config) OpsPath(parts ...string) string {
	return filepath.Join(append([]string{c.Root, "ops"}, parts...)...)
}

func expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{TmuxPrefix: "life", SessionTokens: true}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, p := range []*string{&c.CertFile, &c.KeyFile, &c.TokenFile, &c.ClaudeProjectsDir, &c.JobsDir, &c.ProjectsRoot, &c.ClaudeBin, &c.DBPath, &c.SchedulePath, &c.BlobDir, &c.APNsKeyFile} {
		*p = expand(*p)
	}
	if abs, err := filepath.Abs(path); err == nil {
		c.Root = filepath.Dir(filepath.Dir(abs))
	}
	if c.OwnerName == "" {
		c.OwnerName = "the owner"
	}
	for i := range c.Projects {
		c.Projects[i].Dir = expand(c.Projects[i].Dir)
	}
	// Every problem at once, one line: a moved hub.json is fixed in one
	// restart, not one per missing field.
	var bad []string
	if c.ClaudeBin == "" {
		bad = append(bad, "claude_bin required (run `which claude`)")
	} else if _, err := os.Stat(c.ClaudeBin); err != nil {
		bad = append(bad, fmt.Sprintf("claude_bin: %v", err))
	}
	if c.SessionUser != "" {
		c.sessionDefaults()
		if !validUser(c.SessionUser) {
			bad = append(bad, fmt.Sprintf("session_user %q is not a macOS short name", c.SessionUser))
		}
		if !filepath.IsAbs(c.SessionClaudeBin) || !filepath.IsAbs(c.SessionTmuxBin) || !filepath.IsAbs(c.SessionWorktrees) || !filepath.IsAbs(c.SessionProjectsDir) {
			bad = append(bad, "session_user needs absolute session_claude_bin, session_tmux_bin, session_worktrees and session_projects_dir")
		}
		if !c.SessionTokens {
			bad = append(bad, "session_user needs session_tokens: the session user cannot read hub.token")
		}
	}
	if c.DBPath == "" {
		bad = append(bad, "db_path required")
	}
	if c.ListenAddr == "" {
		bad = append(bad, "listen_addr required")
	} else if bindsAll(c.ListenAddr) {
		bad = append(bad, fmt.Sprintf("listen_addr %q would bind all interfaces, refused", c.ListenAddr))
	} else if !onTailnet(c.ListenAddr) {
		bad = append(bad, fmt.Sprintf("listen_addr %q is not a Tailscale address, refused", c.ListenAddr))
	}
	if _, err := c.Zone(); err != nil {
		bad = append(bad, fmt.Sprintf("time_zone %q: %v", c.TimeZone, err))
	}
	bad = append(bad, c.checkDoors()...)
	if len(bad) > 0 {
		return nil, fmt.Errorf("%s: %s", path, strings.Join(bad, "; "))
	}
	return c, nil
}

// sessionDefaults fills the session user's paths left empty, from its home
// (/Users/<session_user>).
func (c *Config) sessionDefaults() {
	home := filepath.Join("/Users", c.SessionUser)
	for _, d := range []struct {
		p   *string
		def string
	}{
		{&c.SessionClaudeBin, filepath.Join(home, ".local", "bin", "claude")},
		{&c.SessionTmuxBin, "/opt/homebrew/bin/tmux"},
		{&c.SessionWorktrees, filepath.Join(home, "worktrees")},
		{&c.SessionProjectsDir, filepath.Join(home, ".claude", "projects")},
	} {
		if *d.p == "" {
			*d.p = d.def
		}
	}
}

// validUser: a macOS short name, so it goes into sudo -u and paths as is.
func validUser(u string) bool {
	if u == "" || len(u) > 32 || u[0] == '-' {
		return false
	}
	for _, r := range u {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// Zone is time_zone loaded, or the Mac's own zone when it is empty.
func (c *Config) Zone() (*time.Location, error) {
	if c.TimeZone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(c.TimeZone)
}

// ZoneName is the IANA name of Zone(): time_zone when set, else the Mac's own
// zone read from $TZ or the /etc/localtime link. Empty when the Mac's zone has
// no name that can be found (clients then use their own device's zone).
func (c *Config) ZoneName() string {
	if c.TimeZone != "" {
		return c.TimeZone
	}
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil && tz != "Local" {
			return tz
		}
	}
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(link, "zoneinfo/"); i >= 0 {
			name := link[i+len("zoneinfo/"):]
			if _, err := time.LoadLocation(name); err == nil {
				return name
			}
		}
	}
	if n := time.Local.String(); n != "" && n != "Local" {
		return n
	}
	return ""
}

// AllProjects merges the explicit list with subdirectories of ProjectsRoot.
func (c *Config) AllProjects() []Project {
	seen := map[string]bool{}
	var out []Project
	for _, p := range c.Projects {
		seen[p.Name] = true
		out = append(out, p)
	}
	if c.ProjectsRoot != "" {
		ents, _ := os.ReadDir(c.ProjectsRoot)
		for _, e := range ents {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !seen[e.Name()] {
				out = append(out, Project{Name: e.Name(), Dir: filepath.Join(c.ProjectsRoot, e.Name())})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (c *Config) Project(name string) (Project, bool) {
	for _, p := range c.AllProjects() {
		if p.Name == name {
			return p, true
		}
	}
	return Project{}, false
}
