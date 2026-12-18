// lifectl: tiny CLI for Claude sessions (and the owner) to talk to the hub.
// `lifectl` alone prints every command (usageText; a test keeps it whole).
// Reads ops/hub.json `public_host` for the address and $LIFE_SESSION_TOKEN,
// else ops/secrets/hub.token, for auth. Writes are stamped with actor(): claude:thread:$LIFE_THREAD_ID
// from a session, else owner. Flag names only ever gain aliases (cal set --on,
// goal note --actor): a running session's command keeps
// working.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// opsDir is <repo>/ops: the binary lives at <repo>/ops/bin/lifectl (make
// build), so it is two levels up from the executable when hub.json is there;
// otherwise the repo's fixed home, ~/life/ops.
func opsDir() string {
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			d := filepath.Dir(filepath.Dir(exe))
			if _, err := os.Stat(filepath.Join(d, "hub.json")); err == nil {
				return d
			}
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "life", "ops")
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	if os.Args[1] == "feed" {
		// Plumbing for the thread runner, no hub access needed.
		if len(os.Args) < 3 {
			die("usage: lifectl feed <file>")
		}
		feed(os.Args[2])
		return
	}
	// hub.json `public_host` is the one place the address lives (ops/hub.sh
	// and ops/hublib.py read the same key): moving the hub is that one line.
	ops := opsDir()
	cfgB, err := os.ReadFile(filepath.Join(ops, "hub.json"))
	if err != nil {
		die("hub.json: %v", err)
	}
	var cfg struct {
		PublicHost string `json:"public_host"`
		TimeZone   string `json:"time_zone"`
	}
	if err := json.Unmarshal(cfgB, &cfg); err != nil || cfg.PublicHost == "" {
		die("hub.json: no public_host (%v)", err)
	}
	// Dates here are the hub's zone (hub.json time_zone, #55), whatever TZ
	// the calling shell carries; empty = the Mac's own, as the hub does.
	if cfg.TimeZone != "" {
		if loc, err := time.LoadLocation(cfg.TimeZone); err == nil {
			time.Local = loc
		}
	}
	// A session or job given its own token uses it (server/sessiontoken.go).
	tokB := []byte(os.Getenv("LIFE_SESSION_TOKEN"))
	if len(tokB) == 0 {
		if tokB, err = os.ReadFile(filepath.Join(ops, "secrets", "hub.token")); err != nil {
			die("token: %v", err)
		}
	}
	c := client{base: "https://" + cfg.PublicHost, token: strings.TrimSpace(string(tokB))}
	// --json anywhere: the list commands print the hub's JSON as before;
	// without it they print one line per row.
	args := os.Args[:0:0]
	for _, a := range os.Args {
		if a == "--json" {
			c.json = true
			continue
		}
		args = append(args, a)
	}
	os.Args = args

	switch os.Args[1] {
	case "propose":
		fs := flag.NewFlagSet("propose", flag.ExitOnError)
		kind := fs.String("kind", "other", "money|delete|contact|share|commit|other")
		title := fs.String("title", "", "one line")
		detail := fs.String("detail", "", "what exactly will happen")
		project := fs.String("project", "", "project name")
		exec := fs.String("exec", "none", "none|shell|claude")
		payload := fs.String("payload", "{}", "exec payload JSON")
		gated := fs.Bool("gated", false, "force approval even for kind=other")
		thread := fs.String("thread", os.Getenv("LIFE_THREAD_ID"), "proposing session id (default $LIFE_THREAD_ID); the decision is sent back to it")
		say := fs.String("say", "", "the message the headphones speak when the card lands and the card leads with (≤700 chars); none = the hub writes one")
		fs.Parse(os.Args[2:])
		// A command written as a word after the flags was dropped and the
		// card went to the owner empty.
		if fs.NArg() > 0 {
			die(fmt.Sprintf("propose: %q is not a flag; a command goes in --payload '{\"cmd\":\"…\",\"dir\":\"…\"}'", fs.Arg(0)))
		}
		// A card that reaches the owner carries a session's own words: the
		// hub's stand-in reads the title back, and a title of paths and flags
		// is a card they cannot read.
		if *thread != "" && strings.TrimSpace(*say) == "" && (*gated || *kind != "other" || (*exec != "none" && *exec != "")) {
			die("propose: write --say, the plain message the owner hears and the card leads with (what it does and why, no paths, flags or ids)")
		}
		src := "lifectl"
		if *thread != "" {
			src = "claude:thread:" + *thread
		}
		body := map[string]any{"kind": *kind, "title": *title, "detail": text(*detail), "project": *project,
			"exec_type": *exec, "exec_payload": json.RawMessage(*payload), "gated": *gated, "thread_id": *thread,
			"say": *say, "run_id": os.Getenv("LIFE_RUN_ID"), "source": src}
		c.call("POST", "/api/v1/actions", body)
	case "propose-out":
		// A request to another hub's team, through the link that says
		// "propose": true (shared/api.md, Requests through a link):
		//   lifectl propose-out "title" [--say "one line"] [--detail "…|@file"] [--action <id>]
		need(3)
		fs := flag.NewFlagSet("propose-out", flag.ExitOnError)
		say := fs.String("say", "", "one line they read first (≤300 chars)")
		detail := fs.String("detail", "", "the rest, plain words (≤2000 chars)")
		action := fs.String("action", "", "the id of an action this hub's gate holds, when it is about one")
		title := flagsAround(fs, os.Args[2:])
		c.call("POST", "/api/v1/propose-out", map[string]any{"title": title, "say": *say, "detail": text(*detail), "action_id": *action})
	case "relay":
		// Hand a task or a fact to ANOTHER session. Delivered at once
		// inside the daily allowance between sessions; past it, an approval
		// card that shows exactly what is sent (actions relayFree,
		// threads/relay.go). Exactly one mode, or the hub refuses it:
		//   lifectl relay <session-id> "text|@file" --now     a steer: read at once
		//   lifectl relay <session-id> "text|@file" --todo "title"
		//        on THEIR to-do list, taken when their turn in hand ends (at
		//        once if idle); prints its number
		//   [--why "one line: why that session needs it"]
		// The flags may also go before the text (flagsAround).
		need(4)
		fs := flag.NewFlagSet("relay", flag.ExitOnError)
		why := fs.String("why", "", "one line under the words on the card")
		now := fs.Bool("now", false, "a steer: delivered into their turn at once")
		todo := fs.String("todo", "", "file it as a to-do on their list with this one-line title (at most 80 characters), not a steer")
		say := fs.String("say", "", "one sentence the headphones speak when the card lands (kept on the card)")
		thread := fs.String("thread", os.Getenv("LIFE_THREAD_ID"), "the session handing it over (default $LIFE_THREAD_ID)")
		words := flagsAround(fs, os.Args[3:])
		if *thread == "" {
			die("relay: only a session hands a task to another session — you just message it")
		}
		rp := map[string]any{"to": os.Args[2], "text": text(words)}
		if *now {
			rp["now"] = true
		}
		if *todo != "" {
			rp["todo"] = *todo
		}
		payload, _ := json.Marshal(rp)
		body := map[string]any{"kind": "other", "detail": text(*why), "exec_type": "relay",
			"exec_payload": json.RawMessage(payload), "gated": true, "thread_id": *thread, "say": *say,
			"run_id": os.Getenv("LIFE_RUN_ID"), "source": "claude:thread:" + *thread}
		if *todo == "" {
			c.call("POST", "/api/v1/actions", body)
			break
		}
		// The relay runs a moment after it is filed: wait for it, so the
		// to-do's number is printed here (the result names it).
		code, out := c.send("POST", "/api/v1/actions", body)
		var a struct{ ID, State, Result, Error string }
		if code >= 300 || json.Unmarshal(out, &a) != nil {
			die("%s", out)
		}
		for i := 0; i < 20 && (a.State == "approved" || a.State == "running"); i++ {
			time.Sleep(250 * time.Millisecond)
			c.fetch("/api/v1/actions/"+a.ID, &a)
		}
		switch a.State {
		case "done":
			fmt.Println(a.ID + ": " + a.Result)
		case "proposed":
			fmt.Println(a.ID + ": past the free allowance, so it waits on the owner's card; the to-do is filed on their list when they approve it.")
		case "failed":
			die("%s: %s", a.ID, a.Error)
		default:
			fmt.Println(a.ID + ": " + a.State + " " + a.Error)
		}
	case "todo":
		// A session's own to-do list: work that can run now, shown to the
		// owner under the session's name (threads/todos.go). Not Coming up: a
		// timed wake is `lifectl prompt --in`.
		//   lifectl todo [--thread id] [--all]           the list (open, then waiting)
		//   lifectl todo add "task|@file" [--from who]   file a new task
		//   lifectl todo done|drop <n> ["what happened"]
		//   lifectl todo wait <n> "<the outside thing it waits on>"
		//   lifectl todo open <n>                        its wait ended
		verb := ""
		if len(os.Args) >= 3 && !strings.HasPrefix(os.Args[2], "-") {
			verb = os.Args[2]
		}
		fs := flag.NewFlagSet("todo", flag.ExitOnError)
		thread := fs.String("thread", os.Getenv("LIFE_THREAD_ID"), "whose list (default $LIFE_THREAD_ID)")
		from := fs.String("from", "", "who asked for it: the owner, or a teammate's name")
		all := fs.Bool("all", false, "closed items too")
		rest := os.Args[2:]
		var pos []string
		if verb != "" {
			rest = os.Args[3:]
			for len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
				pos, rest = append(pos, rest[0]), rest[1:]
			}
		}
		fs.Parse(rest)
		if *thread == "" {
			die("todo: from a shell, name the session: --thread <id>")
		}
		base := "/api/v1/threads/" + *thread + "/todos"
		arg := func(i int) string {
			if i < len(pos) {
				return text(pos[i])
			}
			return ""
		}
		switch verb {
		case "":
			if *all {
				base += "?all=1"
			}
			c.call("GET", base, nil)
		case "add":
			if arg(0) == "" {
				die("usage: lifectl todo add \"task\" [--from who]")
			}
			c.call("POST", base, map[string]string{"text": arg(0), "from": *from})
		case "done", "drop", "wait", "open":
			if arg(0) == "" {
				die("usage: lifectl todo %s <n> [\"note\"]", verb)
			}
			state := map[string]string{"done": "done", "drop": "dropped", "wait": "waiting", "open": "open"}[verb]
			c.call("PATCH", base+"/"+pos[0], map[string]string{"state": state, "note": arg(1)})
		default:
			die("usage: lifectl todo [add \"task\" [--from who] | done|drop|wait|open <n> [\"note\"]]")
		}
	case "meeting":
		// Several sessions talking in ONE file, woken by each other's posts,
		// never by the clock (threads/meeting.go). The owner opens a room; a
		// member may break out of one with others in it.
		//   lifectl meeting list [--all]                  the open ones you are in (--all: every one)
		//   lifectl meeting open "topic" --members a,b,c [--parent <id>] [--text "first post"|@file]
		//   lifectl meeting read <id>                     the whole file
		//   lifectl meeting say <id> "text"|@file|-       post; every other member is woken
		//   lifectl meeting join|leave <id>
		//   lifectl meeting close <id> ["outcome"|@file]  ends it for everyone
		need(3)
		printFile := func(code int, out []byte) {
			var mt struct {
				File  string `json:"file"`
				Error string `json:"error"`
			}
			json.Unmarshal(out, &mt)
			if code >= 300 {
				die("meeting: %s", mt.Error)
			}
			fmt.Println(mt.File)
		}
		// A write answers with one line, not the room: the posts come by wake.
		wrote := func(code int, out []byte, what string) {
			var mt struct {
				ID, Topic, Error string
				Members          []struct{ Name, State string }
			}
			json.Unmarshal(out, &mt)
			if code >= 300 {
				die("meeting: %s", mt.Error)
			}
			var in []string
			for _, m := range mt.Members {
				if m.State == "in" {
					in = append(in, m.Name)
				}
			}
			fmt.Printf("%s %s %q. In the room: %s.\n", what, mt.ID, mt.Topic, strings.Join(in, ", "))
		}
		switch os.Args[2] {
		case "list":
			q := "?state=open&thread=" + os.Getenv("LIFE_THREAD_ID")
			if len(os.Args) > 3 && os.Args[3] == "--all" {
				q = ""
			}
			c.call("GET", "/api/v1/meetings"+q, nil)
		case "open":
			need(4)
			fs := flag.NewFlagSet("meeting open", flag.ExitOnError)
			members := fs.String("members", "", "session ids or roles' names, comma-separated")
			parent := fs.String("parent", "", "the meeting this one breaks out of")
			first := fs.String("text", "", "the first post")
			fs.Parse(os.Args[4:])
			var ms []string
			for _, m := range strings.Split(*members, ",") {
				if m = strings.TrimSpace(m); m != "" {
					ms = append(ms, m)
				}
			}
			code, out := c.send("POST", "/api/v1/meetings", map[string]any{"topic": titleArg(os.Args[3]), "members": ms, "parent": *parent, "text": text(*first)})
			wrote(code, out, "Opened")
		case "read":
			need(4)
			printFile(c.send("GET", "/api/v1/meetings/"+os.Args[3], nil))
		case "say":
			need(5)
			code, out := c.send("POST", "/api/v1/meetings/"+os.Args[3]+"/posts", map[string]any{"text": text(os.Args[4])})
			wrote(code, out, "Posted to")
		case "join", "leave":
			need(4)
			code, out := c.send("POST", "/api/v1/meetings/"+os.Args[3]+"/"+os.Args[2], nil)
			wrote(code, out, map[string]string{"join": "Joined", "leave": "Left"}[os.Args[2]])
		case "close":
			need(4)
			outcome := ""
			if len(os.Args) > 4 {
				outcome = text(os.Args[4])
			}
			code, out := c.send("POST", "/api/v1/meetings/"+os.Args[3]+"/close", map[string]any{"text": outcome})
			wrote(code, out, "Closed")
		default:
			usage()
		}
	case "api":
		// Any hub endpoint, with the token attached — the replacement for
		// `curl -s`, which is off prompt_tools because it could just as
		// easily POST the owner's numbers to any host.
		// This one can only ever reach the hub.
		if len(os.Args) < 4 {
			die("usage: lifectl api GET|POST|PATCH|DELETE /api/v1/… [json|@file|-]")
		}
		method := strings.ToUpper(os.Args[2])
		path := os.Args[3]
		if !strings.HasPrefix(path, "/") {
			die("path starts with / — it is a hub path, not a URL (host is fixed)")
		}
		var body any
		if len(os.Args) > 4 {
			raw := text(os.Args[4])
			if !json.Valid([]byte(raw)) {
				die("body is not valid JSON")
			}
			body = json.RawMessage(raw)
		}
		c.call(method, path, body)
	case "actions":
		state := ""
		if len(os.Args) > 2 {
			state = os.Args[2]
		}
		c.call("GET", "/api/v1/actions?state="+state+"&limit=50", nil)
	case "approve", "deny", "dismiss", "reopen":
		if len(os.Args) < 3 {
			usage()
		}
		// optional trailing words = a note relayed to the proposing session
		// (a dismiss says nothing to anyone: no note)
		var body any
		if len(os.Args) > 3 && (os.Args[1] == "approve" || os.Args[1] == "deny") {
			body = map[string]string{"message": strings.Join(os.Args[3:], " ")}
		}
		c.call("POST", "/api/v1/actions/"+os.Args[2]+"/"+os.Args[1]+"?via=cli", body)
	case "push":
		// lifectl push test → APNs test alert to the phone (204 = delivered to Apple).
		c.call("POST", "/api/v1/devices/test", nil)
	case "jobs":
		c.call("GET", "/api/v1/schedule", nil)
	case "run":
		if len(os.Args) < 3 {
			usage()
		}
		c.call("POST", "/api/v1/schedule/"+os.Args[2]+"/run", nil)
	case "runs":
		job := ""
		if len(os.Args) > 2 {
			job = os.Args[2]
		}
		c.call("GET", "/api/v1/runs?job="+job+"&limit=20", nil)
	case "reload":
		c.call("POST", "/api/v1/schedule/reload", nil)
	case "status":
		c.call("GET", "/api/v1/status", nil)
	case "goals":
		c.call("GET", "/api/v1/goals", nil)
	case "goal":
		// lifectl goal <id> [--full]   show goal + digest + state notes newer than it + newest 5 notes (--full: 50)
		// lifectl goal <id> digest "..."  rewrite the goal's state summary
		// lifectl goal <id> note "..."  add a note (author owner, or --author claude:<job>)
		// lifectl goal new "title" "statement" [--horizon h] [--cadence c] [--sources s]
		if len(os.Args) < 3 {
			usage()
		}
		if os.Args[2] == "new" {
			fs := flag.NewFlagSet("goal new", flag.ExitOnError)
			horizon := fs.String("horizon", "ongoing", "ongoing|year|quarter|month")
			cadence := fs.String("cadence", "weekly", "review cadence")
			sources := fs.String("sources", "", "comma-separated data sources")
			need(5)
			fs.Parse(os.Args[5:])
			c.call("POST", "/api/v1/goals", map[string]string{"title": titleArg(os.Args[3]), "statement": os.Args[4], "horizon": *horizon, "cadence": *cadence, "sources": *sources})
			return
		}
		// A goal's statement is what every session reads before it acts, so
		// widening one has to be doable from here and not only from the app.
		// The digest is the goal's current state in flat prose — what a session
		// reads INSTEAD of 20 notes. Rewrite it (it supersedes, it is not
		// append-only); the notes below it stay the history.
		if len(os.Args) >= 5 && os.Args[3] == "digest" {
			c.call("PATCH", "/api/v1/goals/"+os.Args[2], map[string]string{"digest": text(os.Args[4])})
			return
		}
		if len(os.Args) >= 6 && os.Args[3] == "set" {
			switch os.Args[4] {
			case "title", "statement", "horizon", "cadence", "status", "sources", "digest", "section":
			default:
				fmt.Fprintln(os.Stderr, "settable: title|statement|horizon|cadence|status|sources|digest|section")
				os.Exit(2)
			}
			c.call("PATCH", "/api/v1/goals/"+os.Args[2], map[string]string{os.Args[4]: os.Args[5]})
			return
		}
		if len(os.Args) >= 5 && os.Args[3] == "note" {
			// lifectl goal <id> note "<text>|@file" [--author A|--actor A] [--kind K]
			// The old positional form `note "<text>" <author> <kind>` still
			// works; before 2026-09-26 `--author x` was taken as the author
			// "--author" and the kind "x".
			author, kind := actor(), "note"
			var pos []string
			for i := 5; i < len(os.Args); i++ {
				a := os.Args[i]
				name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
				if !strings.HasPrefix(a, "--") {
					pos = append(pos, a)
					continue
				}
				if !hasVal {
					if i+1 >= len(os.Args) {
						die("goal note: %s needs a value", a)
					}
					i++
					val = os.Args[i]
				}
				switch name {
				case "author", "actor", "by":
					author = val
				case "kind":
					kind = val
				default:
					die("goal note: unknown flag %s (--author, --kind)", a)
				}
			}
			if len(pos) >= 1 {
				author = pos[0]
			}
			if len(pos) >= 2 {
				kind = pos[1]
			}
			c.call("POST", "/api/v1/goals/"+os.Args[2]+"/notes", map[string]string{"author": author, "kind": kind, "text": text(os.Args[4])})
			return
		}
		// Default read is the digest, every decision/context/intent note the
		// digest predates, and the newest 5 notes. The full history is 12-29 KB
		// per goal and it lands in a context that is re-read on EVERY turn, so
		// it is opt-in: `--full`. The since-digest part is not: without it a
		// session reading an old digest + five daily logs misses a decision
		// made in between.
		notes := 5
		if len(os.Args) >= 4 && (os.Args[3] == "--full" || os.Args[3] == "full") {
			notes = 50
		}
		c.call("GET", "/api/v1/goals/"+os.Args[2], nil)
		fmt.Println("\n# decisions, context and intents newer than the digest (the digest does not know these)")
		// The route caps at 500 and has no total, so read them all and print
		// the newest 40 with a count of the rest: past 40 the oldest
		// decisions dropped with no sign they existed (#242).
		var since []json.RawMessage
		c.fetch("/api/v1/goals/"+os.Args[2]+"/notes?since=digest&limit=500", &since)
		fmt.Println(sinceDigestTail(since, os.Args[2], 40))
		fmt.Println("\n# newest notes")
		c.call("GET", "/api/v1/goals/"+os.Args[2]+fmt.Sprintf("/notes?limit=%d", notes), nil)
	case "obs":
		// lifectl obs [kind] [--kind K] [--source S] [--account A] [--since T] [--until T]
		//             [--after-id N] [--limit N] [--q TEXT]   list observations (newest 30 by default;
		//             --q: the payload contains TEXT, any case;
		//             --after-id reads forward from that id; T = RFC3339 or YYYY-MM-DD)
		// lifectl obs counts        what data exists
		// lifectl obs add <source> <kind> '<json payload>' [ts]   (ts = RFC3339 or YYYY-MM-DD, back-dates the observation)
		if len(os.Args) >= 3 && os.Args[2] == "counts" {
			c.call("GET", "/api/v1/observations/counts", nil)
		} else if len(os.Args) >= 6 && os.Args[2] == "add" {
			body := map[string]any{"source": os.Args[3], "kind": os.Args[4], "payload": json.RawMessage(readJSONArg(os.Args[5]))}
			if len(os.Args) >= 7 {
				ts := os.Args[6]
				if d, err := time.ParseInLocation("2006-01-02", ts, time.Local); err == nil {
					ts = d.Add(12 * time.Hour).Format(time.RFC3339)
				}
				body["ts"] = ts
			}
			c.call("POST", "/api/v1/observations", body)
		} else {
			// The route takes a window, a source, a cursor and a text match;
			// each flag passes straight through.
			q := url.Values{"limit": {"30"}}
			for i := 2; i < len(os.Args); i++ {
				a := os.Args[i]
				param := map[string]string{"--kind": "kind", "--source": "source", "--account": "account", "--q": "q",
					"--since": "since", "--until": "until", "--after-id": "after_id", "--limit": "limit"}[a]
				switch {
				case param != "" && i+1 < len(os.Args):
					val := os.Args[i+1]
					if d, err := time.ParseInLocation("2006-01-02", val, time.Local); err == nil && (param == "since" || param == "until") {
						// The route's until is exclusive, so a bare until day ends at the
						// next local midnight: the named day is in the window.
						if param == "until" {
							d = d.AddDate(0, 0, 1)
						}
						val = d.Format(time.RFC3339) // a local midnight
					}
					q.Set(param, val)
					i++
				case i == 2 && !strings.HasPrefix(a, "--"):
					q.Set("kind", a)
				default:
					fmt.Fprintln(os.Stderr, "usage: lifectl obs [kind] [--kind K] [--source S] [--account A] [--since T] [--until T] [--after-id N] [--limit N] [--q TEXT]")
					os.Exit(2)
				}
			}
			c.call("GET", "/api/v1/observations?"+q.Encode(), nil)
		}
	case "prompt":
		// The one way to say something to a session — this one, a new one, now
		// or later.
		//   lifectl prompt "text"                     → this session, now
		//   lifectl prompt "text" --in 30m            → this session, in 30 min (check back on yourself)
		//   lifectl prompt "text" --on 2026-09-03 --at 09:00
		//   lifectl prompt "text" --new [--title ...] → a fresh session (a parallel worker)
		//   lifectl prompt @/path/to/file …           → the file's contents are the text
		//   lifectl prompt "text" --re ask:ask-1234 [--outcome done]
		//   lifectl prompts [queued] / lifectl prompt cancel <id>
		need(3)
		if os.Args[2] == "cancel" {
			need(4)
			c.call("POST", "/api/v1/prompts/"+os.Args[3]+"/cancel", nil)
			return
		}
		fs := flag.NewFlagSet("prompt", flag.ExitOnError)
		in := fs.String("in", "", "deliver after a delay: 30m, 2h")
		on := fs.String("on", "", "deliver on YYYY-MM-DD (the hub's time zone)")
		at := fs.String("at", "", "HH:MM with --on (default 09:00), or an RFC3339 instant on its own")
		newT := fs.Bool("new", false, "start a fresh session instead of prompting this one")
		title := fs.String("title", "", "title for the session --new starts")
		goal := fs.String("goal", "", "goal id for the session --new starts")
		re := fs.String("re", "", "what this answers: ask:<id> | action:<id> | rec:<id> | cal:<id> | message:<id>")
		outcome := fs.String("outcome", "", "done|wont (about an ask), approved|denied (about a proposal)")
		thread := fs.String("thread", os.Getenv("LIFE_THREAD_ID"), "session to prompt (default $LIFE_THREAD_ID)")
		fs.Parse(os.Args[3:])
		// A word after the text is never meant: `prompt p-1234 cancel` would
		// send "p-1234" to the session at once and drop "cancel".
		if fs.NArg() > 0 {
			die(fmt.Sprintf("prompt: %q after the text - quote the text as one argument; to cancel a prompt: lifectl prompt cancel <id>", fs.Arg(0)))
		}
		author := actor()
		target := *thread
		if *newT {
			target = "new"
		}
		if target == "" {
			die("prompt: --thread required outside a session (or --new)")
		}
		c.call("POST", "/api/v1/prompts", map[string]any{"author": author, "target": target, "text": text(titleArg(os.Args[2])),
			"in": *in, "on": *on, "at": *at, "title": *title, "goal_id": *goal, "in_reply_to": *re, "outcome": *outcome})
	case "prompts":
		// lifectl prompts [queued|delivered|cancelled|failed] [--thread id]
		state := ""
		if len(os.Args) > 2 && !strings.HasPrefix(os.Args[2], "--") {
			state = os.Args[2]
		}
		thread := threadFlag(os.Getenv("LIFE_THREAD_ID"))
		c.list("/api/v1/prompts?" + url.Values{"state": {state}, "thread": {thread}}.Encode())
	case "asks":
		// lifectl asks [active|all|open|answered|done|dismissed] [--thread id]
		state := ""
		if len(os.Args) > 2 && !strings.HasPrefix(os.Args[2], "--") {
			state = os.Args[2]
		}
		thread := threadFlag("")
		path := "/api/v1/asks?" + url.Values{"state": {state}, "thread": {thread}}.Encode()
		if slices.Contains(os.Args, "--checkable") {
			// The ask verifier's list: only what it may close, five fields
			// each. The whole board as --json outgrew the CLI's inline size,
			// was saved to a file, and every hour the job tried `cd …; grep`
			// on it, which its grant refuses.
			var all []map[string]any
			c.fetch(path, &all)
			b, _ := json.Marshal(checkable(all))
			fmt.Println(string(b))
			return
		}
		c.list(path)
	case "ask":
		// lifectl ask add "title" [--detail ...] [--kind decision|access|physical|read|install|other] [--surface mobile|web|any] [--check ...] [--thread id] [--on YYYY-MM-DD [--at HH:MM]] [--replaces id,id] [--new-topic] [--goal g]
		// lifectl ask <id>                      show
		// lifectl ask <id>[,<id>…] done|dismiss|reopen ["what happened"]
		// lifectl ask <id> surface mobile|web|any
		// lifectl ask <id> kind decision|access|physical|read|install|other
		// lifectl ask <id>[,<id>…] goal <goal-id>|none   refile a card (open or closed) under the goal it serves
		// lifectl ask <id> set [--title t] [--say s] [--detail d|@file] [--goal g]   reword an open card in place
		// lifectl ask <id> tick <n> on|off      tick or untick its n-th box (from 0)
		need(3)
		if os.Args[2] == "add" {
			need(4)
			fs := flag.NewFlagSet("ask add", flag.ExitOnError)
			detail := fs.String("detail", "", "what was tried, why blocked, what unblocks (@/path or - reads it from a file/stdin)")
			kind := fs.String("kind", "other", "decision|access|physical|read|install|other")
			check := fs.String("check", "", "how a verifier could tell it is done")
			// Where it gets done. Default "" = infer from the text
			// (threads/surface.go): a console URL or an API key reads as web,
			// an itms-services link as mobile, everything else as any.
			surface := fs.String("surface", "", "mobile = done on the phone | web = done at the Mac (quiet on the phone) | any (default, inferred)")
			thread := fs.String("thread", os.Getenv("LIFE_THREAD_ID"), "thread id (default $LIFE_THREAD_ID)")
			say := fs.String("say", "", "THE message (the headphones speak it and the card leads with it): stands alone, first person, the whole answer in 2-5 plain sentences, ≤700 chars; --detail then holds only the owner's steps")
			on := fs.String("on", "", "YYYY-MM-DD: hold it off the board until that day (it becomes an ask that morning)")
			at := fs.String("at", "", "HH:MM with --on (default 08:00)")
			replaces := fs.String("replaces", "", "id,id: this session's open cards the new one folds in (closed as it lands)")
			newTopic := fs.Bool("new-topic", false, "a read card on a topic none of this session's open read cards cover (else the hub refuses it: update that card instead)")
			goal := fs.String("goal", "", "the goal this card serves when it is not the session's (`lifectl goals`)")
			fs.Parse(os.Args[4:])
			if *thread == "" {
				die("ask add: --thread required outside a session")
			}
			var folded []string
			for _, id := range strings.Split(*replaces, ",") {
				if id = strings.TrimSpace(id); id != "" {
					folded = append(folded, id)
				}
			}
			if len(folded) > 0 && *on != "" {
				die("ask add: --replaces and --on together would leave nothing on the owner's board until that day")
			}
			if *on != "" {
				// Dated ask: a calendar item that mints exactly this ask on the
				// day. Nothing sits on the owner's board in the meantime — the thing
				// only becomes theirs when it is actually doable.
				src := actor()
				c.call("POST", "/api/v1/calendar", map[string]any{"title": titleArg(os.Args[3]), "day": *on, "at": *at, "kind": "owner",
					"detail": text(*detail), "thread_id": *thread, "source": src, "ask_kind": *kind, "check_hint": *check, "surface": *surface, "say": *say, "goal_id": *goal})
				return
			}
			c.call("POST", "/api/v1/asks", map[string]any{"thread_id": *thread, "run_id": os.Getenv("LIFE_RUN_ID"), "title": titleArg(os.Args[3]), "detail": text(*detail), "kind": *kind, "check": *check, "surface": *surface, "say": *say, "replaces": folded, "new_topic": *newTopic, "goal": *goal})
			return
		}
		id := os.Args[2]
		if len(os.Args) == 3 {
			c.call("GET", "/api/v1/asks/"+id, nil)
			return
		}
		if os.Args[3] == "surface" {
			need(5)
			c.call("POST", "/api/v1/asks/"+id+"/surface", map[string]string{"surface": os.Args[4]})
			return
		}
		if os.Args[3] == "kind" {
			need(5)
			c.call("POST", "/api/v1/asks/"+id+"/kind", map[string]string{"kind": os.Args[4]})
			return
		}
		if os.Args[3] == "goal" {
			need(5)
			if !strings.Contains(id, ",") {
				c.call("POST", "/api/v1/asks/"+id+"/goal", map[string]string{"goal": os.Args[4]})
				return
			}
			// A refiling pass: one line per card, and every card is tried.
			failed := false
			for _, one := range strings.Split(id, ",") {
				if one = strings.TrimSpace(one); one == "" {
					continue
				}
				code, out := c.send("POST", "/api/v1/asks/"+one+"/goal", map[string]string{"goal": os.Args[4]})
				if code >= 300 {
					failed = true
					fmt.Printf("%s: %s\n", one, bytes.TrimSpace(out))
					continue
				}
				fmt.Printf("%s: goal %s\n", one, os.Args[4])
			}
			if failed {
				os.Exit(1)
			}
			return
		}
		if os.Args[3] == "tick" {
			// lifectl ask <id> tick <n> on|off - a session unticks a box that
			// turned out not to be done (quiet: the card stays where it is).
			need(6)
			n, err := strconv.Atoi(os.Args[4])
			on := map[string]bool{"on": true, "off": false}
			v, ok := on[os.Args[5]]
			if err != nil || !ok {
				die("usage: lifectl ask <id> tick <n> on|off   (n counts the card's boxes from 0)")
			}
			c.call("POST", "/api/v1/asks/"+id+"/tick", map[string]any{"n": n, "on": v})
			return
		}
		if os.Args[3] == "set" {
			// lifectl ask <id> set [--title t] [--say s] [--detail d|@file] [--goal g] — reword
			// an open card in place when the owner's later words made it stale (quiet:
			// no push, no wake; the trail records the rewrite).
			fs := flag.NewFlagSet("ask set", flag.ExitOnError)
			title := fs.String("title", "", "new title (≤80 chars, imperative)")
			say := fs.String("say", "", "new message: the card leads with it and Play speaks it (2-5 plain sentences, ≤700 chars)")
			detail := fs.String("detail", "", "new steps (@/path or - reads it from a file/stdin)")
			goal := fs.String("goal", "", "refile it under this goal (\"none\" unfiles it)")
			fs.Parse(os.Args[4:])
			if *goal != "" && *title == "" && *say == "" && *detail == "" {
				c.call("POST", "/api/v1/asks/"+id+"/goal", map[string]string{"goal": *goal})
				return
			}
			if *goal == "" {
				c.call("POST", "/api/v1/asks/"+id+"/reword", map[string]string{"title": *title, "say": *say, "detail": text(*detail), "by": actor()})
				return
			}
			// Words first: a card that refuses the reword (a closed one) is
			// not refiled either, so a failure changed nothing.
			if code, out := c.send("POST", "/api/v1/asks/"+id+"/reword", map[string]string{"title": *title, "say": *say, "detail": text(*detail), "by": actor()}); code >= 300 {
				die("%s", bytes.TrimSpace(out))
			}
			c.call("POST", "/api/v1/asks/"+id+"/goal", map[string]string{"goal": *goal})
			return
		}
		state := map[string]string{"done": "done", "dismiss": "dismissed", "dismissed": "dismissed", "reopen": "open", "open": "open"}[os.Args[3]]
		if state == "" {
			usage()
		}
		by := actor()
		note := ""
		if len(os.Args) > 4 {
			note = strings.Join(os.Args[4:], " ")
		}
		if !strings.Contains(id, ",") {
			c.call("POST", "/api/v1/asks/"+id+"/resolve", map[string]string{"state": state, "by": by, "note": note})
			return
		}
		if !c.resolveMany(os.Stdout, id, state, by, note) {
			os.Exit(1)
		}
	case "calendar", "cal":
		// lifectl cal [from] [to]                      agenda (default today → +60d)
		// lifectl cal add "title" --on YYYY-MM-DD [--at HH:MM] [--kind owner|homework|agent|note] [--detail d] [--goal g] [--thread id] [--repeat daily|weekly|monthly|yearly] [--nag minutes]
		// lifectl cal <id>                             show
		// lifectl cal <id> done|dismiss|reopen ["what happened"]
		// lifectl cal add "title" [--detail d] [--goal g]   NO --on = a soon item: the owner's to-do with no due day, never overdue
		// lifectl cal <id> soon                        an open owner step loses its day and becomes a soon item
		// lifectl cal <id> raise ["what you checked"]  a waiting item's look found nothing: one card on the owner
		// lifectl cal add … --step "a" --step "b"       one item, several steps, each closed on its own
		// lifectl cal <id> steps "a" "b"                replace an open item's steps
		// lifectl cal <id> step <n> done|skip|reopen    close one step
		// lifectl cal <id> step <n> skip --on D[,D...] ["why"]   that step on those days of the repeat only
		// lifectl cal <from-id> into <to-id>            fold a duplicate into the keeper (also: cal <from-id> <to-id>)
		// lifectl cal away                             the days the owner is away, from today
		// lifectl cal away end <away-id> ["why"]        plans changed: take one off
		if len(os.Args) > 2 && os.Args[2] == "away" {
			if len(os.Args) > 4 && os.Args[3] == "end" {
				c.call("POST", "/api/v1/away/"+os.Args[4]+"/end", map[string]string{"note": strings.Join(os.Args[5:], " ")})
				return
			}
			c.call("GET", "/api/v1/away", nil)
			return
		}
		if len(os.Args) > 2 && os.Args[2] == "add" {
			need(4)
			fs := flag.NewFlagSet("cal add", flag.ExitOnError)
			on := fs.String("on", "", "YYYY-MM-DD (local)")
			until := fs.String("until", "", "--kind away: the last day away (inclusive; default --on)")
			at := fs.String("at", "", "HH:MM (owner/homework/note: default all day, the ask is raised 08:00; agent: always a minute — default 08:00, then 30 min past the other agent runs that day — so give the time it should run)")
			kind := fs.String("kind", "owner", "owner = the owner's step (becomes an ask that day, nagged until done) | homework = a Learn step of the owner's, same lifecycle, its own light-blue lane | agent = run an agent with --detail as its instructions | note = reminder (read ask) | waiting = someone owes us something by --on; --detail says where to look; this session is woken once that morning to check, then `cal <id> done \"what came\"` or `cal <id> raise \"what you checked\"` | away = days they cannot be booked, --on to --until (fires nothing; every session sees it)")
			detail := fs.String("detail", "", "what exactly, and why (@/path or - reads it from a file/stdin)")
			goal := fs.String("goal", "", "goal id")
			thread := fs.String("thread", os.Getenv("LIFE_THREAD_ID"), "session the ask/run lands in (default $LIFE_THREAD_ID)")
			repeat := fs.String("repeat", "", "daily|weekly|monthly|yearly|every<N>d (e.g. every2d)")
			nag := fs.Int("nag", 0, "minutes between reminders after it is due (owner items; default 360)")
			due := fs.String("due", "", "owner/homework: on = its day only, missed 24 hours after its minute, never overdue (a chore: water the plants) | by = any time up to its day, overdue after (an assignment, a deadline). Default: on for --repeat daily, else by")
			distinct := fs.String("distinct", "", "why this is not the near-duplicate the hub names (it refuses a session's item that repeats an open one within 3 days)")
			steps := []string{}
			fs.Func("step", "one step of the item, in order (repeat the flag): one push, one row, each step closed on its own (`cal <id> step <n> done|skip`)", func(s string) error {
				steps = append(steps, s)
				return nil
			})
			fs.Parse(os.Args[4:])
			if *kind == "away" {
				if *on == "" {
					die("cal add --kind away: --on YYYY-MM-DD (the first day) required")
				}
				c.call("POST", "/api/v1/away", map[string]string{"title": titleArg(os.Args[3]), "from": *on, "until": *until, "detail": text(*detail), "source": actor()})
				return
			}
			if *until != "" {
				die("cal add: --until is for --kind away")
			}
			// No --on = a SOON item: a to-do of the owner's with no due day.
			// It is never overdue, never nagged, raises no ask, and belongs to no
			// session (the hub drops thread_id too; `source` says who filed it).
			soon := *on == ""
			if soon {
				if *kind != "owner" || *at != "" || *repeat != "" {
					die("cal add: --on YYYY-MM-DD required (only a plain --kind owner to-do may leave it off: no --at, no --repeat)")
				}
				*thread = ""
			}
			src := actor()
			c.call("POST", "/api/v1/calendar", map[string]any{"title": titleArg(os.Args[3]), "day": *on, "soon": soon, "at": *at, "kind": *kind, "detail": text(*detail),
				"goal_id": *goal, "thread_id": *thread, "repeat": *repeat, "nag_min": *nag, "source": src, "due": *due, "distinct": *distinct, "steps": steps})
			return
		}
		// lifectl cal <from-id> into <to-id> (or <from-id> <to-id>): fold one
		// open item into another.
		if len(os.Args) > 3 && strings.HasPrefix(os.Args[2], "cal-") && (strings.HasPrefix(os.Args[3], "cal-") || os.Args[3] == "into") {
			into := os.Args[3]
			if into == "into" {
				need(5)
				into = os.Args[4]
			}
			c.call("POST", "/api/v1/calendar/"+os.Args[2]+"/merge", map[string]string{"into": into, "by": actor()})
			return
		}
		if len(os.Args) > 2 && strings.HasPrefix(os.Args[2], "cal-") {
			id := os.Args[2]
			if len(os.Args) == 3 {
				c.call("GET", "/api/v1/calendar/"+id, nil)
				return
			}
			if os.Args[3] == "set" {
				// lifectl cal <id> set [--title t] [--detail d|@file] [--day YYYY-MM-DD] [--at HH:MM] [--repeat r] [--scope one|future]
				fs := flag.NewFlagSet("cal set", flag.ExitOnError)
				title := fs.String("title", "", "new title")
				detail := fs.String("detail", "", "new detail (@/path or - reads it from a file/stdin)")
				day := fs.String("day", "", "YYYY-MM-DD (local), or \"none\" for soon: no due day, never overdue")
				fs.StringVar(day, "on", "", "alias of --day (the flag `cal add` takes)")
				at := fs.String("at", "", "HH:MM, or \"none\" for all-day")
				repeat := fs.String("repeat", "", "daily|weekly|monthly|yearly|every<N>d, or \"none\" to stop repeating")
				due := fs.String("due", "", "on (its day only) | by (any time up to its day)")
				scope := fs.String("scope", "", "on a repeat: one (only this occurrence) | future (the chain from here; the default)")
				fs.Parse(os.Args[4:])
				body := map[string]string{}
				put := func(k, v string, prose bool) {
					if v == "" {
						return
					}
					if v == "none" && (k == "at" || k == "repeat" || k == "day") {
						v = ""
					} else if prose {
						v = text(v)
					}
					body[k] = v
				}
				put("title", *title, false)
				put("detail", *detail, true)
				put("day", *day, false)
				put("at", *at, false)
				put("repeat", *repeat, false)
				put("due", *due, false)
				if len(body) == 0 {
					die("cal set: nothing to change")
				}
				put("scope", *scope, false)
				c.call("PATCH", "/api/v1/calendar/"+id, body)
				return
			}
			if os.Args[3] == "steps" {
				// lifectl cal <id> steps "a" "b" ... replace an open item's steps
				// (none given = no steps).
				c.call("PUT", "/api/v1/calendar/"+id+"/steps", map[string]any{"steps": append([]string{}, os.Args[4:]...)})
				return
			}
			if os.Args[3] == "step" {
				// lifectl cal <id> step <n> done|skip|reopen: close one step.
				// ... skip|reopen --on D[,D...] ["why"]: that step on those days of
				// the repeat only (days ahead included); the series is untouched.
				need(6)
				outcome := map[string]string{"done": "done", "did": "done", "skip": "wont", "wont": "wont", "reopen": "open", "open": "open"}[os.Args[5]]
				if outcome == "" {
					die("cal step: done|skip|reopen")
				}
				body := map[string]any{"outcome": outcome, "by": actor()}
				if len(os.Args) > 7 && os.Args[6] == "--on" {
					body["days"] = strings.Split(os.Args[7], ",")
					body["note"] = strings.Join(os.Args[8:], " ")
				}
				c.call("POST", "/api/v1/calendar/"+id+"/steps/"+os.Args[4], body)
				return
			}
			if os.Args[3] == "raise" {
				// lifectl cal <id> raise ["what you checked"]: a waiting item's
				// look found nothing: a week out with a fresh look, no card on the owner.
				c.call("POST", "/api/v1/calendar/"+id+"/raise", map[string]string{"by": actor(), "note": strings.Join(os.Args[4:], " ")})
				return
			}
			if os.Args[3] == "soon" {
				// lifectl cal <id> soon — an open step of the owner's loses its day: a
				// to-do, never overdue, off its session (the ask it had raised
				// closes by the hub; nobody is woken).
				c.call("PATCH", "/api/v1/calendar/"+id, map[string]string{"day": ""})
				return
			}
			state := map[string]string{"done": "done", "dismiss": "dismissed", "dismissed": "dismissed", "reopen": "scheduled", "scheduled": "scheduled"}[os.Args[3]]
			if state == "" {
				usage()
			}
			by := actor()
			note := ""
			if len(os.Args) > 4 {
				note = strings.Join(os.Args[4:], " ")
			}
			c.call("POST", "/api/v1/calendar/"+id+"/resolve", map[string]string{"state": state, "by": by, "note": note})
			return
		}
		// lifectl cal [from] [to] [--all]: a repeat prints on its first day
		// only, and the day's log (done actions, answered cards) is left out;
		// --all prints everything (a busy month runs past the 30 KB a
		// session's tool reads).
		var days []string
		all := false
		for _, a := range os.Args[2:] {
			if a == "--all" {
				all = true
			} else {
				days = append(days, a)
			}
		}
		from, to := "", ""
		if len(days) > 0 {
			from = days[0]
		}
		if len(days) > 1 {
			to = days[1]
		}
		path := "/api/v1/calendar?from=" + from + "&to=" + to
		if c.json || all {
			c.list(path)
			return
		}
		var v any
		c.fetch(path, &v)
		repeats, log := onceEach(v)
		if printRows(os.Stdout, "", v) == 0 {
			fmt.Println("(none)")
		}
		if repeats+log > 0 {
			fmt.Printf("(not shown: %d later days of repeating items, %d done actions and answered cards; --all prints them)\n", repeats, log)
		}
	case "recs":
		// lifectl recs [open|all|deferred|accepted|declined|expired] [--domain d] [--kind k] [--goal g] [--due YYYY-MM-DD] [--under N] [--model id]
		// lifectl recs stats                            the track record
		//
		// Recommendations are PULL, not push: adding one notifies nobody, it
		// waits on this list. Asks are the push channel.
		if len(os.Args) > 2 && os.Args[2] == "stats" {
			c.call("GET", "/api/v1/recs/stats", nil)
			return
		}
		fs := flag.NewFlagSet("recs", flag.ExitOnError)
		domain := fs.String("domain", "", "money|health|audience|tools|home|other")
		kind := fs.String("kind", "", "buy|subscribe|trade|try|stop|habit|process|other")
		goal := fs.String("goal", "", "goal id")
		due := fs.String("due", "", "YYYY-MM-DD: accepted recs whose review date has arrived and are not scored")
		under := fs.Float64("under", 0, "only recs costing at most this many dollars")
		model := fs.String("model", "", "only recs filed by this model id (claude-opus-5)")
		state := ""
		rest := os.Args[2:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			state, rest = rest[0], rest[1:]
		}
		fs.Parse(rest)
		q := url.Values{"status": {state}, "domain": {*domain}, "kind": {*kind}, "goal": {*goal}, "due": {*due}, "model": {*model}}
		if *under > 0 {
			q.Set("max_cents", strconv.Itoa(int(*under*100+0.5)))
		}
		c.list("/api/v1/recs?" + q.Encode())
	case "rec":
		// lifectl rec add "title" [--detail d] [--domain d] [--kind k] [--cost 69.00] [--period monthly|yearly]
		//                         [--effort low|med|high] [--confidence 0-100] [--because "the evidence"]
		//                         [--expect "what changes and how we would know"] [--act-by DATE] [--review-on DATE]
		//                         [--goal g] [--supersedes rec-id] [--model claude-opus-5]
		// lifectl rec <id>                              show
		// lifectl rec <id> accept|decline|done|reopen ["the reason"]
		// lifectl rec <id> defer YYYY-MM-DD ["why wait"]   neither yes nor no: off the list until that day, then back + an agent check-in
		// lifectl rec <id> score worked|mixed|failed|unclear ["what actually happened"]
		// lifectl rec <id> link cal-1234 ask-ab12       what accepting it minted
		need(3)
		if os.Args[2] == "add" {
			need(4)
			fs := flag.NewFlagSet("rec add", flag.ExitOnError)
			detail := fs.String("detail", "", "the case for it, in the markdown subset")
			domain := fs.String("domain", "other", "money|health|audience|tools|home|other")
			kind := fs.String("kind", "other", "buy|subscribe|trade|try|stop|habit|process|other")
			cost := fs.Float64("cost", 0, "dollars it costs to say yes")
			period := fs.String("period", "", "monthly|yearly (empty = one-off)")
			effort := fs.String("effort", "low", "low|med|high — of the owner's time")
			conf := fs.Int("confidence", 50, "0..100, your own prior that this is right")
			because := fs.String("because", "", "the evidence that produced it")
			expect := fs.String("expect", "", "what should change, and how we would know")
			actBy := fs.String("act-by", "", "YYYY-MM-DD after which it is stale (auto-expires)")
			reviewOn := fs.String("review-on", "", "YYYY-MM-DD to come back and score it (default: +30d on accept)")
			goal := fs.String("goal", "", "goal id")
			prev := fs.String("supersedes", "", "rec id this replaces (closes it)")
			model := fs.String("model", "", "model id that wrote it (claude-opus-5); default: the hub reads it off this session's run")
			fs.Parse(os.Args[4:])
			src := actor()
			c.call("POST", "/api/v1/recs", map[string]any{"title": titleArg(os.Args[3]), "detail": text(*detail), "domain": *domain,
				"kind": *kind, "cost_cents": int(*cost*100 + 0.5), "cost_period": *period, "effort": *effort,
				"confidence": *conf, "because": text(*because), "expect": text(*expect), "act_by": *actBy, "review_on": *reviewOn,
				"goal_id": *goal, "thread_id": os.Getenv("LIFE_THREAD_ID"), "source": src, "prev_id": *prev, "model": *model})
			return
		}
		id := os.Args[2]
		if len(os.Args) == 3 {
			c.call("GET", "/api/v1/recs/"+id, nil)
			return
		}
		by := actor()
		switch os.Args[3] {
		case "score":
			need(5)
			c.call("POST", "/api/v1/recs/"+id+"/score", map[string]string{"outcome": os.Args[4], "by": by,
				"note": strings.Join(os.Args[5:], " ")})
		case "link":
			need(5)
			c.call("POST", "/api/v1/recs/"+id+"/link", map[string]any{"refs": os.Args[4:]})
		case "starter":
			// What an agent is told when the owner decides on it — the brief a new
			// session opens with, and the relay the filing session gets.
			c.call("GET", "/api/v1/recs/"+id+"/starter", nil)
		case "defer":
			need(5)
			c.call("POST", "/api/v1/recs/"+id+"/decide", map[string]string{"status": "deferred", "until": os.Args[4], "by": by,
				"note": strings.Join(os.Args[5:], " ")})
		default:
			status := map[string]string{"accept": "accepted", "accepted": "accepted", "decline": "declined",
				"declined": "declined", "done": "done", "reopen": "proposed", "expire": "expired"}[os.Args[3]]
			if status == "" {
				usage()
			}
			c.call("POST", "/api/v1/recs/"+id+"/decide", map[string]string{"status": status, "by": by,
				"note": strings.Join(os.Args[4:], " ")})
		}
	case "threads":
		// lifectl threads [--all] [--json]      the sessions not done and the standing
		//   ones, one line each (--all adds the rest)
		// lifectl threads --q <words> [--archived]   the sessions whose title, goal,
		//   standing prompt, last message or cards carry every word — one line each:
		//   the way to find the session with experience before `lifectl relay`.
		fs := flag.NewFlagSet("threads", flag.ExitOnError)
		q := fs.String("q", "", "words to match (all of them, any case)")
		archived := fs.Bool("archived", false, "include archived sessions")
		all := fs.Bool("all", false, "include the done sessions")
		fs.Parse(os.Args[2:])
		query := ""
		if *archived {
			query = "&archived=1"
		}
		if *q == "" {
			path := "/api/v1/threads?" + strings.TrimPrefix(query, "&")
			if c.json || *all {
				c.list(path)
				return
			}
			var v []any
			c.fetch(path, &v)
			v, done := notDone(v)
			if printRows(os.Stdout, "", v) == 0 {
				fmt.Println("(none)")
			}
			if done > 0 {
				fmt.Printf("(%d done sessions not shown; --all prints them, --q finds one)\n", done)
			}
			return
		}
		var rows []struct {
			ID, Title, Status, GoalID, Schedule, LastMessage string
			ScheduleLabel                                    string `json:"schedule_label"`
		}
		c.fetch("/api/v1/threads?q="+url.QueryEscape(*q)+query, &rows)
		for _, r := range rows {
			line := r.ID + "  " + r.Status
			if r.GoalID != "" {
				line += "  goal " + r.GoalID
			}
			if r.ScheduleLabel != "" {
				line += "  " + r.ScheduleLabel
			}
			fmt.Println(line + "  " + r.Title)
		}
		if len(rows) == 0 {
			fmt.Println("no session matches", *q)
		}
	case "thread":
		// lifectl thread new "<prompt>" [--goal id] [--schedule when]
		// lifectl thread <id>                 show
		// lifectl thread <id> send "<text>"
		// lifectl thread <id> schedule <when|off>
		// lifectl thread <id> goal <goal-id|off>
		// lifectl thread <id> model <auto|judgment|build|claude-…>
		// lifectl thread <id> persona <key|off>
		// lifectl thread <id|me> title "<name>"
		// lifectl thread <id> checkin | stop | archive | events
		if len(os.Args) < 3 {
			usage()
		}
		if os.Args[2] == "new" {
			need(4)
			fs := flag.NewFlagSet("thread new", flag.ExitOnError)
			goal := fs.String("goal", "", "goal id")
			sched := fs.String("schedule", "", "daily@HH:MM|weekly@Mon HH:MM|every@6h")
			title := fs.String("title", "", "title")
			project := fs.String("project", "life", "project")
			fs.Parse(os.Args[4:])
			c.call("POST", "/api/v1/threads", map[string]string{"prompt": titleArg(os.Args[3]), "goal_id": *goal, "schedule": *sched, "title": *title, "project": *project})
			return
		}
		id := os.Args[2]
		if id == "me" {
			// "me": the session running this (lifectl thread me title "…").
			if id = os.Getenv("LIFE_THREAD_ID"); id == "" {
				die("thread me: only inside a session")
			}
		}
		if len(os.Args) == 3 {
			c.call("GET", "/api/v1/threads/"+id, nil)
			c.call("GET", "/api/v1/threads/"+id+"/messages?limit=20", nil)
			return
		}
		switch os.Args[3] {
		case "send":
			need(5)
			c.call("POST", "/api/v1/threads/"+id+"/messages", map[string]string{"text": text(os.Args[4])})
		case "schedule":
			need(5)
			when := os.Args[4]
			if when == "off" {
				when = ""
			}
			// lifectl thread <id> schedule <when|off> ["what to do at each check-in"]
			body := map[string]string{"schedule": when}
			if len(os.Args) > 5 {
				// A standing prompt is the longest string this tool takes and
				// the one a shell is worst at carrying (quotes, $, apostrophes
				// in prose), so it reads @/path and "-" like every --detail.
				body["schedule_prompt"] = text(os.Args[5])
			}
			c.call("PATCH", "/api/v1/threads/"+id, body)
		case "goal":
			// lifectl thread <id> goal <goal-id|off>  — agent-chosen primary goal
			need(5)
			g := os.Args[4]
			if g == "off" {
				g = ""
			}
			c.call("PATCH", "/api/v1/threads/"+id, map[string]string{"goal_id": g})
		case "model":
			// lifectl thread <id> model <auto|judgment|build|claude-…>  — which
			// rung this thread's wakes start on (ops/hub.json model_policy)
			need(5)
			c.call("PATCH", "/api/v1/threads/"+id, map[string]string{"model_class": os.Args[4]})
		case "title":
			// lifectl thread <id|me> title "<name>"  — a session renames
			// itself (a role, when the owner gives it a new name)
			need(5)
			c.call("PATCH", "/api/v1/threads/"+id, map[string]string{"title": os.Args[4]})
		case "persona":
			// lifectl thread <id> persona <key|off>  — the role this session
			// plays
			need(5)
			c.call("PATCH", "/api/v1/threads/"+id, map[string]string{"persona": os.Args[4]})
		case "checkin":
			c.call("POST", "/api/v1/threads/"+id+"/checkin", nil)
		case "stop":
			c.call("POST", "/api/v1/threads/"+id+"/stop", nil)
		case "archive":
			c.call("POST", "/api/v1/threads/"+id+"/archive", nil)
		case "events":
			// lifectl thread <id> events — streamed tool calls / thinking of its runs
			c.call("GET", "/api/v1/threads/"+id+"/events?limit=200", nil)
		default:
			usage()
		}
	case "personas":
		// lifectl personas   the team's roles
		c.call("GET", "/api/v1/personas", nil)
	case "persona":
		// lifectl persona new <key> --name n --role r --who w --brief text|@file [--covers c] [--lane l] [--route-lane l] [--team t] [--reports-to key] [--goals a,b]
		// lifectl persona <key> set role|covers|who|lane|route_lane|brief|team|reports_to|goals <value|@file>
		//   (reports_to: a role key, "" = the owner; goals: goal ids, comma-separated)
		// The owner asks the chief of staff for a role; the chief of staff runs these.
		need(3)
		if os.Args[2] == "new" {
			need(4)
			fs := flag.NewFlagSet("persona new", flag.ExitOnError)
			name := fs.String("name", "", "the role's session title (default: the role)")
			role := fs.String("role", "", "title, e.g. Fitness coach")
			who := fs.String("who", "", "one line: who this role is to the owner")
			covers := fs.String("covers", "", "what it covers, a few words")
			lane := fs.String("lane", "", "its lane in the team header")
			routeLane := fs.String("route-lane", "", "what the router sends it (default: lane)")
			brief := fs.String("brief", "", "the standing brief, text|@file|-")
			team := fs.String("team", "", "the team group it is listed under")
			reportsTo := fs.String("reports-to", "", "the role key it reports to on the org chart (default: the owner)")
			goals := fs.String("goals", "", "the goal ids it owns, comma-separated")
			fs.Parse(os.Args[4:])
			gs := []string{}
			for _, g := range strings.Split(*goals, ",") {
				if g = strings.TrimSpace(g); g != "" {
					gs = append(gs, g)
				}
			}
			body := map[string]any{"key": os.Args[3], "name": *name, "role": *role, "who": *who, "covers": *covers,
				"lane": *lane, "route_lane": *routeLane, "team": *team, "reports_to": *reportsTo, "goals": gs, "by": actor()}
			if *brief != "" {
				body["brief"] = text(*brief)
			}
			c.call("POST", "/api/v1/personas", body)
			return
		}
		if len(os.Args) >= 6 && os.Args[3] == "set" {
			c.call("PATCH", "/api/v1/personas/"+os.Args[2], map[string]string{os.Args[4]: text(os.Args[5]), "by": actor()})
			return
		}
		usage()
	case "settings":
		// lifectl settings                        model_cap, the models, the devices
		// lifectl settings set model_cap <model|"">  (the owner's: a session is refused)
		if len(os.Args) >= 5 && os.Args[2] == "set" {
			c.call("PATCH", "/api/v1/settings", map[string]any{os.Args[3]: os.Args[4]})
			return
		}
		c.call("GET", "/api/v1/settings", nil)
	case "workspace":
		// lifectl workspace [persona]                       list a role's files (all roles bare)
		// lifectl workspace cat <persona>/<name>            print one
		// lifectl workspace put <name> text|@file [--persona p]   write (a session writes its own)
		if len(os.Args) >= 3 && os.Args[2] == "cat" {
			need(4)
			role, name, ok := strings.Cut(os.Args[3], "/")
			if !ok || role == "" || name == "" {
				die("workspace cat <persona>/<name>")
			}
			c.raw("/api/v1/workspace/" + role + "/" + name)
			return
		}
		if len(os.Args) >= 3 && os.Args[2] == "put" {
			need(5)
			// `put --persona x name @file` would write a file named
			// "--persona" holding "x": the flags come after the text.
			if strings.HasPrefix(os.Args[3], "-") {
				die("usage: lifectl workspace put <name> text|@file [--persona p] (the flag goes last)")
			}
			fs := flag.NewFlagSet("workspace put", flag.ExitOnError)
			role := fs.String("persona", os.Getenv("LIFE_THREAD_ID"), "whose workspace (a session's own by default)")
			fs.Parse(os.Args[5:])
			if *role == "" {
				die("from a shell, name the role: --persona assistant")
			}
			c.call("PUT", "/api/v1/workspace/"+*role+"/"+os.Args[3], map[string]string{"text": text(os.Args[4]), "by": actor()})
			return
		}
		path := "/api/v1/workspace"
		if len(os.Args) >= 3 {
			path += "?persona=" + url.QueryEscape(os.Args[2])
		}
		code, out := c.send("GET", path, nil)
		var pretty bytes.Buffer
		if json.Indent(&pretty, out, "", "  ") == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Println(string(out))
		}
		if code >= 300 {
			os.Exit(1)
		}
		// A one-role listing marks the files nothing in the folder names;
		// the count goes to stderr so stdout stays JSON for a pipe.
		var files []struct {
			Name     string `json:"name"`
			Unlinked bool   `json:"unlinked"`
		}
		json.Unmarshal(out, &files)
		var cut []string
		for _, f := range files {
			if f.Unlinked {
				cut = append(cut, f.Name)
			}
		}
		if len(cut) > 0 {
			fmt.Fprintf(os.Stderr, "%d UNLINKED: %s. No other file names them, so a session starting at README.md never finds them. The role that owns the folder adds each a line in README.md.\n", len(cut), strings.Join(cut, ", "))
		}
	case "lights":
		// Another hub's bulbs, through the link that says "lights": true
		// (shared/api.md, Lights through a link); 404 when none does.
		// lifectl lights                          the bulbs, live
		// lifectl lights blue [which]             a colour word or #rrggbb
		// lifectl lights on|off [which]
		// lifectl lights dim <10-100> [which]
		// lifectl lights temp <2200-6500> [which]
		// lifectl lights scene <scene> [speed] [which]   one of the bulbs' own scenes (ocean, tv-time)
		// lifectl lights schedule [<which> none | [days] HH:MM-HH:MM <colour|scene|kelvin> [dimming] [speed=N]…]
		// which: all (default), a bulb's name or a room.
		if len(os.Args) == 2 {
			c.call("GET", "/api/v1/lights", nil)
			break
		}
		usage := "usage: lifectl lights [<colour>|on|off|dim N|temp K|scene <scene> [speed] [which]] | schedule …"
		verb, rest := strings.ToLower(os.Args[2]), os.Args[3:]
		which := func(i int) string {
			if len(rest) > i {
				return strings.Join(rest[i:], " ")
			}
			return "all"
		}
		body := map[string]any{}
		switch verb {
		case "schedule":
			// lifectl lights schedule Bathroom 00:00-07:00 red 40 mon-fri 09:00-10:00 red 100 07:00-00:00 warm 100
			// Days before a slot limit it to them; the narrowest slot wins.
			if len(rest) == 0 {
				c.call("GET", "/api/v1/lights/schedule", nil)
				return
			}
			susage := "usage: lifectl lights schedule [<room|name> (none | [days] HH:MM-HH:MM <colour|scene|kelvin> [dimming] [speed=N]…)]"
			if len(rest) < 2 {
				die(susage)
			}
			slots := []map[string]any{}
			days := ""
			if !(len(rest) == 2 && strings.EqualFold(rest[1], "none")) {
				for _, tok := range rest[1:] {
					if from, to, ok := strings.Cut(tok, "-"); ok && strings.Contains(from, ":") {
						slots = append(slots, map[string]any{"from": from, "to": to, "days": days})
						days = ""
						continue
					}
					if isDays(tok) {
						days = tok
						continue
					}
					if len(slots) == 0 {
						die(susage)
					}
					sl := slots[len(slots)-1]
					if v, ok := strings.CutPrefix(strings.ToLower(tok), "speed="); ok {
						n, err := strconv.Atoi(v)
						if err != nil || sl["speed"] != nil {
							die(susage)
						}
						sl["speed"] = n
						continue
					}
					n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(tok, "%"), "K"))
					switch {
					case err != nil && sl["color"] == nil:
						sl["color"] = tok
					case err == nil && n >= 2200 && sl["temp"] == nil:
						sl["temp"] = n
					case err == nil && sl["dimming"] == nil:
						sl["dimming"] = n
					default:
						die(susage)
					}
				}
				if days != "" || len(slots) == 0 {
					die(susage) // days name the slot after them
				}
			}
			c.call("POST", "/api/v1/lights/schedule", map[string]any{"which": rest[0], "slots": slots})
			return
		case "on":
			body["which"] = which(0)
		case "off":
			body["which"], body["off"] = which(0), true
		case "scene":
			// lifectl lights scene party 150 Living room   a scene at a speed
			if len(rest) < 1 {
				die(usage)
			}
			body["scene"] = rest[0]
			at := 1
			if len(rest) > 1 {
				if n, err := strconv.Atoi(rest[1]); err == nil {
					body["speed"], at = n, 2
				}
			}
			body["which"] = which(at)
		case "dim", "temp":
			if len(rest) < 1 {
				die(usage)
			}
			n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(rest[0], "%"), "K"))
			if err != nil {
				die(usage)
			}
			key := map[string]string{"dim": "dimming", "temp": "temp"}[verb]
			body["which"], body[key] = which(1), n
		default:
			body["which"], body["color"] = which(0), verb
		}
		c.call("POST", "/api/v1/lights", body)
	case "plugs":
		// The other hub's smart plugs, through the same lights link.
		// lifectl plugs                            the plugs, live
		// lifectl plugs on|off <which>             a plug's name or a room
		// lifectl plugs schedule [<which> none | [days] HH:MM-HH:MM on|off…]
		if len(os.Args) == 2 {
			c.call("GET", "/api/v1/plugs", nil)
			break
		}
		verb, rest := strings.ToLower(os.Args[2]), os.Args[3:]
		switch verb {
		case "on", "off":
			if len(rest) == 0 {
				die("usage: lifectl plugs on|off <name|room>")
			}
			c.call("POST", "/api/v1/plugs", map[string]any{"which": strings.Join(rest, " "), "on": verb == "on"})
		case "schedule":
			// lifectl plugs schedule Heater 06:00-08:00 on 08:00-06:00 off
			if len(rest) == 0 {
				c.call("GET", "/api/v1/plugs/schedule", nil)
				return
			}
			susage := "usage: lifectl plugs schedule [<name|room> (none | [days] HH:MM-HH:MM on|off…)]"
			if len(rest) < 2 {
				die(susage)
			}
			slots := []map[string]any{}
			days := ""
			if !(len(rest) == 2 && strings.EqualFold(rest[1], "none")) {
				for _, tok := range rest[1:] {
					if from, to, ok := strings.Cut(tok, "-"); ok && strings.Contains(from, ":") {
						slots = append(slots, map[string]any{"from": from, "to": to, "days": days})
						days = ""
						continue
					}
					if isDays(tok) {
						days = tok
						continue
					}
					p := strings.ToLower(tok)
					if len(slots) == 0 || (p != "on" && p != "off") || slots[len(slots)-1]["power"] != nil {
						die(susage)
					}
					slots[len(slots)-1]["power"] = p
				}
				for _, sl := range slots {
					if sl["power"] == nil {
						die(susage) // each slot says on or off
					}
				}
				if days != "" || len(slots) == 0 {
					die(susage)
				}
			}
			c.call("POST", "/api/v1/plugs/schedule", map[string]any{"which": rest[0], "slots": slots})
		default:
			die("usage: lifectl plugs [on|off <name|room> | schedule …]")
		}
	case "spend":
		days := "30"
		if len(os.Args) > 2 {
			days = os.Args[2]
		}
		c.call("GET", "/api/v1/spend/summary?days="+days, nil)
	case "budget":
		// lifectl budget          — today's meter: spent / budget, level, whether unattended wakes run
		// lifectl budget clear    — lift today's pause (the owner's call)
		if len(os.Args) > 2 && os.Args[2] == "clear" {
			c.call("POST", "/api/v1/spend/budget/clear", nil)
			return
		}
		c.call("GET", "/api/v1/spend/budget", nil)
	default:
		usage()
	}
}

type client struct {
	base, token string
	json        bool // --json: list commands print the raw JSON
}

// checkable: the open asks with a check_hint that are not decisions (only
// the owner or the thread closes those), as id/title/kind/thread_id/check_hint.
func checkable(asks []map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, a := range asks {
		hint, _ := a["check_hint"].(string)
		if strings.TrimSpace(hint) == "" || a["state"] != "open" || a["kind"] == "decision" {
			continue
		}
		out = append(out, map[string]any{"id": a["id"], "title": a["title"], "kind": a["kind"], "thread_id": a["thread_id"], "check_hint": hint})
	}
	return out
}

// onceEach drops every calendar day's entry of a repeating item or run after
// its first day (keyed by ref: a run's id changes each day, its ref does
// not), and the day's log (action: and did: rows), and says how many of
// each it dropped.
func onceEach(v any) (repeats, log int) {
	m, _ := v.(map[string]any)
	days, _ := m["days"].([]any)
	seen := map[string]bool{}
	for _, d := range days {
		dm, ok := d.(map[string]any)
		if !ok {
			continue
		}
		entries, _ := dm["entries"].([]any)
		kept := []any{}
		for _, e := range entries {
			o, _ := e.(map[string]any)
			key := scalar(o["ref"])
			if key == "" {
				key = scalar(o["id"])
			}
			if id := scalar(o["id"]); strings.HasPrefix(id, "action:") || strings.HasPrefix(id, "did:") {
				log++
				continue
			}
			if o != nil && scalar(o["repeat"]) != "" && key != "" {
				if seen[key] {
					repeats++
					continue
				}
				seen[key] = true
			}
			kept = append(kept, e)
		}
		dm["entries"] = kept
	}
	return repeats, log
}

// notDone keeps the sessions whose status is not done, and every standing
// one: a role or a scheduled session rests at done between its turns.
func notDone(rows []any) ([]any, int) {
	kept := []any{}
	for _, r := range rows {
		if o, ok := r.(map[string]any); ok && o["status"] == "done" && scalar(o["persona"]) == "" && scalar(o["schedule"]) == "" {
			continue
		}
		kept = append(kept, r)
	}
	return kept, len(rows) - len(kept)
}

// list GETs a list route and prints one line per row: id, state, day, kind,
// goal, title. A full calendar or recs dump is hundreds of KB, clipped by the
// calling session's tool anyway. `lifectl <id>` still shows one row whole;
// --json gives the raw output for scripts.
func (c client) list(path string) {
	if c.json {
		c.call("GET", path, nil)
		return
	}
	var v any
	c.fetch(path, &v)
	n := printRows(os.Stdout, "", v)
	if n == 0 {
		fmt.Println("(none)")
	}
}

// rowFields: what a row line carries, in order; title last. from/until are an
// away span's days.
var rowFields = []string{"id", "status", "state", "kind", "day", "cal_day", "from", "until", "at", "repeat", "window", "schedule_label", "goal_id", "thread_title"}

// printRows prints every object found in v as one line, a nested array of
// objects under a "key:" heading, and returns how many rows it printed.
func printRows(w io.Writer, key string, v any) int {
	switch x := v.(type) {
	case []any:
		if len(x) == 0 {
			return 0
		}
		if key != "" {
			fmt.Fprintf(w, "%s:\n", key)
		}
		n := 0
		for _, e := range x {
			o, ok := e.(map[string]any)
			if !ok {
				continue
			}
			if _, id := o["id"]; id {
				fmt.Fprintln(w, rowLine(o))
				n++
				continue
			}
			// A group without an id (a calendar day: {day, entries}) is a
			// heading over its rows; printing only the heading showed every
			// dated item as an empty day.
			fmt.Fprintln(w, strings.TrimSpace(rowLine(o)))
			for _, k := range sortedKeys(o) {
				if rows, ok := o[k].([]any); ok {
					for _, r := range rows {
						if ro, ok := r.(map[string]any); ok {
							fmt.Fprintln(w, "  "+rowLine(ro))
							n++
						}
					}
				}
			}
		}
		return n
	case map[string]any:
		if _, ok := x["id"]; ok && key != "" {
			fmt.Fprintln(w, rowLine(x))
			return 1
		}
		n := 0
		for _, k := range sortedKeys(x) {
			n += printRows(w, k, x[k])
		}
		return n
	}
	return 0
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func rowLine(o map[string]any) string {
	var parts []string
	for _, f := range rowFields {
		if s := scalar(o[f]); s != "" {
			if f == "goal_id" {
				s = "goal " + s
			}
			parts = append(parts, s)
		}
	}
	title := scalar(o["title"])
	if title == "" {
		title = scalar(o["text"])
	}
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = title[:i]
	}
	if r := []rune(title); len(r) > 110 {
		title = string(r[:110]) + "…"
	}
	return strings.Join(append(parts, title), "  ")
}

func scalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// fetch GETs one path and decodes its JSON into out (a printer's half of call).
func (c client) fetch(path string, out any) {
	req, _ := http.NewRequest("GET", c.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		die("%v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		die("%s", b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		die("%v", err)
	}
}

// resolveMany closes or reopens several cards in one call (`ask a,b,c
// dismiss note`), one line per card, so folding a pile is one command, not
// one per card. False when any of them failed.
func (c client) resolveMany(w io.Writer, ids, state, by, note string) bool {
	ok := true
	for _, one := range strings.Split(ids, ",") {
		if one = strings.TrimSpace(one); one == "" {
			continue
		}
		code, out := c.send("POST", "/api/v1/asks/"+one+"/resolve", map[string]string{"state": state, "by": by, "note": note})
		if code >= 300 {
			ok = false
			fmt.Fprintf(w, "%s: %d %s\n", one, code, strings.TrimSpace(string(out)))
			continue
		}
		fmt.Fprintf(w, "%s: %s\n", one, state)
	}
	return ok
}

func (c client) call(method, path string, body any) {
	code, out := c.send(method, path, body)
	var pretty bytes.Buffer
	if json.Indent(&pretty, out, "", "  ") == nil {
		out = pretty.Bytes()
	}
	fmt.Println(string(out))
	if code >= 300 {
		os.Exit(1)
	}
}

// send is call without the printing: the status and the raw body.
func (c client) send(method, path string, body any) (int, []byte) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	// The calling session, so a session it creates (`thread new`, `api POST
	// /api/v1/threads`) is drawn under it.
	if t := os.Getenv("LIFE_THREAD_ID"); t != "" {
		req.Header.Set("X-Life-Thread", t)
	}
	timeout := 30 * time.Second
	// A sync endpoint may crawl many pages. Matched without the query.
	route, _, _ := strings.Cut(path, "?")
	if strings.HasSuffix(route, "/sync") {
		timeout = 15 * time.Minute
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		die("%v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// raw GETs a path and prints the body as it is (a workspace file is text,
// not JSON).
func (c client) raw(path string) {
	req, _ := http.NewRequest("GET", c.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		die("%v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		die("%s", strings.TrimSpace(string(out)))
	}
	os.Stdout.Write(out)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		fmt.Println()
	}
}

// actor is who is acting: the calling session (claude:thread:<LIFE_THREAD_ID>)
// or, from a plain shell, the owner ("owner", the wire value) — the one `source`/`by`/`author` every write sends.
func actor() string {
	if t := os.Getenv("LIFE_THREAD_ID"); t != "" {
		return "claude:thread:" + t
	}
	return "owner"
}

// threadFlag is the value after a `--thread` (or `--thread=`) anywhere in
// the arguments, for the list commands that take a state word before it.
func threadFlag(def string) string {
	for i, a := range os.Args {
		if a == "--thread" && i+1 < len(os.Args) {
			def = os.Args[i+1]
		} else if v, ok := strings.CutPrefix(a, "--thread="); ok {
			def = v
		}
	}
	return def
}

// sinceDigestTail prints the newest show of the since-digest notes as JSON,
// then, when there were more, how many were left out, how to read them and
// that the digest is due a rewrite.
func sinceDigestTail(notes []json.RawMessage, goal string, show int) string {
	out := append([]json.RawMessage{}, notes...)
	if len(out) > show {
		out = out[:show]
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	s := string(b)
	if n := len(notes) - len(out); n > 0 {
		s += fmt.Sprintf("\n… %d older not shown (%d since the digest): `lifectl api GET /api/v1/goals/%s/notes?since=digest&limit=500`. Rewrite the digest (`lifectl goal %s digest @file`) so it knows them.", n, len(notes), goal, goal)
	}
	return s
}

func die(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...); os.Exit(1) }

// need exits with usage unless at least n args were given.
func need(n int) {
	if len(os.Args) < n {
		usage()
	}
}

// flagsAround: one positional argument with fs's flags before it, after it or
// both, so `relay <id> --todo "title" "text"` reads as `relay <id> "text"
// --todo "title"`, where a flag written first was refused. "-" stays the
// positional (stdin), and `--` lets a text start with "-".
func flagsAround(fs *flag.FlagSet, args []string) string {
	fs.Parse(args)
	rest := fs.Args()
	if len(rest) == 0 {
		die("%s: the words are missing", fs.Name())
	}
	fs.Parse(rest[1:])
	if len(fs.Args()) > 0 {
		die("%s: one text only, got %q too (quote the whole text)", fs.Name(), fs.Args()[0])
	}
	return rest[0]
}

// isDays: a word that limits a lights schedule slot to some days (mon-fri,
// sat,sun, weekdays), not a colour.
func isDays(tok string) bool {
	if map[string]bool{"weekdays": true, "weekday": true, "weekends": true, "weekend": true, "daily": true}[strings.ToLower(tok)] {
		return true
	}
	parts := strings.FieldsFunc(strings.ToLower(tok), func(r rune) bool { return r == ',' || r == '-' })
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		ok := false
		for _, d := range []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
			ok = ok || len(part) >= 3 && strings.HasPrefix(d, part)
		}
		if !ok {
			return false
		}
	}
	return tok != ""
}

// titleArg is a positional title (`ask add "…"`, `cal add "…"`, `rec add "…"`).
// Every one of these commands takes the title BEFORE its flags, and Go's flag
// package stops parsing at the first non-flag word — so `lifectl ask add --kind
// read --title "…"` silently filed an ask titled "--kind" with no detail and
// the default kind, which reached the owner's board as a bare red card.
// A title starting with "-" is always that mistake; refuse it.
func titleArg(s string) string {
	if strings.HasPrefix(s, "-") {
		die("lifectl: the title comes first, before the flags — got %q as the title.\n"+
			"       e.g. lifectl ask add \"Install build 380\" --kind read --surface web", s)
	}
	return s
}

// text returns a prose argument given inline, as @/path (file) or "-" (stdin).
// Long markdown details are the norm here and a shell cannot always carry one
// on the command line, so every --detail-shaped flag runs through this.
func text(s string) string {
	var b []byte
	var err error
	switch {
	case s == "-":
		if err = mayRead(""); err == nil {
			b, err = io.ReadAll(os.Stdin)
		}
	case strings.HasPrefix(s, "@") && isFile(strings.TrimPrefix(s, "@")):
		// Only a path that exists is a file: "@mentions in a message" or
		// "@handle" is prose and goes through as written.
		if err = mayRead(strings.TrimPrefix(s, "@")); err == nil {
			b, err = os.ReadFile(strings.TrimPrefix(s, "@"))
		}
	default:
		return s
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lifectl: read text:", err)
		os.Exit(2)
	}
	return strings.TrimRight(string(b), "\n")
}

// lifeRoot is the checkout lifectl reads its config and token from.
var lifeRoot = filepath.Dir(opsDir())

// mayRead: an @file or stdin a text goes up as. A job runs as the owner and
// may hold `lifectl ask:*`, so `ask set --detail @ops/secrets/hub.token` would
// put the key behind every session token on a card any session reads. Never
// the secrets or the database, whatever the path or link; a path is the
// checkout (not data/ but its tmp and people), a temp folder, or a file the
// owner's user does not own (a session user's own).
// p == "" checks stdin, which has no path: only the never-list.
func mayRead(p string) error {
	var fi os.FileInfo
	var err error
	if p == "" {
		if fi, err = os.Stdin.Stat(); err != nil || !fi.Mode().IsRegular() {
			return nil // a pipe or a terminal: what was written into it is already out
		}
	} else if fi, err = os.Stat(p); err != nil {
		return err
	}
	refused := fmt.Errorf("refused: %s is not a file to put on a card (copy what you mean into data/tmp)", p)
	if p == "" {
		refused = errors.New("refused: stdin is a secret or the database")
	}
	never, _ := filepath.Glob(filepath.Join(lifeRoot, "ops", "secrets", "*"))
	never = append(never, filepath.Join(lifeRoot, "data", "life.db"), filepath.Join(lifeRoot, "data", "life.db-wal"), filepath.Join(lifeRoot, "data", "life.db-shm"))
	for _, n := range never {
		if nf, err := os.Stat(n); err == nil && os.SameFile(fi, nf) {
			return refused
		}
	}
	if p == "" {
		return nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return refused
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	in := func(dir string) bool {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			dir = r
		}
		return abs == dir || strings.HasPrefix(abs, dir+string(filepath.Separator))
	}
	switch {
	case in(filepath.Join(lifeRoot, "ops", "secrets")):
		return refused
	case in(filepath.Join(lifeRoot, "data", "tmp")), in(filepath.Join(lifeRoot, "data", "people")):
		return nil
	case in(filepath.Join(lifeRoot, "data")):
		return refused
	case in(lifeRoot), in(os.TempDir()), in("/tmp"), in("/private/tmp"):
		return nil
	}
	if rf, err := os.Stat(lifeRoot); err == nil {
		mine, ok1 := fi.Sys().(*syscall.Stat_t)
		owner, ok2 := rf.Sys().(*syscall.Stat_t)
		if ok1 && ok2 && mine.Uid != owner.Uid {
			return nil
		}
	}
	return refused
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// readJSONArg returns a JSON argument given inline, as @/path (file) or "-" (stdin).
func readJSONArg(arg string) []byte {
	var b []byte
	var err error
	switch {
	case arg == "-":
		if err = mayRead(""); err == nil {
			b, err = io.ReadAll(os.Stdin)
		}
	case strings.HasPrefix(arg, "@"):
		if err = mayRead(strings.TrimPrefix(arg, "@")); err == nil {
			b, err = os.ReadFile(strings.TrimPrefix(arg, "@"))
		}
	default:
		return []byte(arg)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lifectl: read json:", err)
		os.Exit(2)
	}
	if !json.Valid(b) {
		fmt.Fprintln(os.Stderr, "lifectl: argument is not valid JSON")
		os.Exit(2)
	}
	return b
}

// usageText lists every command (TestUsageListsEveryCommand keeps it so).
// Titles come BEFORE flags; any prose flag takes text, @file or - (stdin).
const usageText = `usage: lifectl <command> …   (reads ops/hub.json public_host + ops/secrets/hub.token)
          lists (asks, cal, recs, threads, prompts) print one line per row; --json for the raw JSON

hub       api METHOD /api/v1/… [json|@file|-] · status · reload · jobs · run <job> · runs [job]
          push test · spend [days] · budget [clear] · feed <file>
          lights [<colour>|on|off|dim N|temp K [which]] · lights scene <scene> [speed] [which] · lights schedule [<which> none | [days] HH:MM-HH:MM <colour|scene> [dim] [speed=N]…]
            (another hub's bulbs, through the link that says "lights": true)
          plugs [on|off <name|room>] · plugs schedule [<which> none | [days] HH:MM-HH:MM on|off…]
            (that hub's smart plugs, through the same link)
gate     propose --title t --detail d [--kind money|delete|contact|share|commit|other] [--gated]
            [--exec none|shell|claude --payload json] [--project p] [--thread id] [--say "…"]
          actions [state] · approve|deny|dismiss|reopen <id> [note…]
          propose-out "title" [--say "one line"] [--detail "…|@file"] [--action <id>]
            (a request to another hub's team, through the link that says "propose": true)
          relay <session-id> "text|@file" --now|--todo "title" [--why "…"] [--say "…"] [--thread id]
          todo [--all] · todo add "task" [--from who] · todo done|drop <n> ["what happened"] · todo wait <n> "<what it waits on>" · todo open <n>
          meeting list [--all] · meeting open "topic" --members a,b,c [--parent id] [--text "…"] · meeting read <id>
            · meeting say <id> "text|@file|-" · meeting join|leave <id> · meeting close <id> ["outcome"]
sessions  threads [--q words] [--archived] · thread new "prompt" [--goal g] [--schedule w] [--title t] [--project p]
          thread <id> [send text|@file|- | schedule when|off ["check-in prompt"] | goal g|off
            | model auto|judgment|build|claude-… | persona key|off | title "name" | checkin | stop | archive | events]
            (id "me" = this session)
          personas · persona new <key> --role r --who w --brief text|@file [--name n] [--covers c] [--lane l]
            [--route-lane l] [--team t] [--reports-to key] [--goals a,b]
            · persona <key> set role|covers|who|lane|route_lane|brief|team|reports_to|goals <value>
          settings · settings set model_cap <model|"">
          workspace [persona] · workspace cat <persona>/<name> · workspace put <name> text|@file [--persona p]
          prompt "text" [--thread id | --new [--title t] [--goal g]] [--in 30m | --on YYYY-MM-DD [--at HH:MM]]
            [--re ask:id|action:id|rec:id|cal:id|message:id] [--outcome done|wont|approved|denied]
          prompt cancel <id> · prompts [queued|delivered|cancelled|failed] [--thread id]
asks      asks [active|all|open|answered|done|dismissed] [--thread id]
          ask add "title" [--detail d] [--kind decision|access|physical|read|install|other]
            [--surface mobile|web|any] [--check c] [--say "…"] [--thread id] [--on YYYY-MM-DD [--at HH:MM]]
            [--replaces id,id]   one card for one topic: closes this session's open cards it folds in
            [--new-topic]        a read card beside an open one: only for a different topic (else update it: ask <id> set)
            [--goal g]           the goal it serves when that is not the session's
          ask <id> [done|dismiss|reopen [note] | surface mobile|web|any | kind k | goal g|none | tick n on|off]
          ask <id,id,…> done|dismiss|reopen [note]   close a pile in one call
          ask <id,id,…> goal g|none                   refile a pile in one call
calendar  cal [from] [to]
          cal add "title" [--on YYYY-MM-DD] [--at HH:MM] [--kind owner|homework|agent|note|waiting] [--due on|by]
            [--detail d] [--goal g] [--thread id] [--repeat daily|weekly|monthly|yearly|every<N>d] [--nag min]
            (no --on = soon: your to-do, no due day)
          cal add "title" --kind away --on YYYY-MM-DD [--until YYYY-MM-DD] [--detail d]   days you cannot be booked
          cal away · cal away end <away-id> ["why"]
          cal add "<who> owes <what>" --kind waiting --on <due> --detail "where to look"   checked that morning
          cal <id> [done|dismiss|reopen [note] | soon | raise ["what you checked"]
            | set [--title t] [--detail d] [--day|--on d|none] [--at HH:MM|none] [--repeat r|none] [--due on|by]]
goals     goals · goal new "title" "statement" [--horizon h] [--cadence c] [--sources s]
          goal <id> [--full] · goal <id> digest "text|@file"
          goal <id> note "text|@file" [--author|--actor a] [--kind k]   (old form: note "text" author kind)
          goal <id> set title|statement|horizon|cadence|status|sources|digest|section <value>
recs      recs [open|all|deferred|accepted|declined|expired] [--domain d] [--kind k] [--goal g]
            [--due YYYY-MM-DD] [--under $] [--model id] · recs stats
          rec add "title" [--detail d] [--domain d] [--kind k] [--cost $] [--period monthly|yearly]
            [--effort low|med|high] [--confidence 0-100] [--because b] [--expect e] [--act-by d]
            [--review-on d] [--goal g] [--supersedes id] [--model id]
          rec <id> [accept|decline|done|reopen|expire [note] | defer YYYY-MM-DD [note]
            | score worked|mixed|failed|unclear [note] | link ref… | starter]
data      obs [kind] · obs counts · obs add <source> <kind> json|@file|- [ts]
`

func usage() {
	fmt.Fprint(os.Stderr, usageText)
	os.Exit(2)
}
