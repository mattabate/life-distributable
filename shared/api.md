# Hub API contract (v1)

Single source of truth for hub routes. `hub/internal/server` has a test that
fails if this list and the registered routes drift. The response shapes
are pinned by real hub output: `TestFixtures` writes every GET the app
decodes to `shared/fixtures/` (`make generate` rewrites them) and the app's
`FixtureDecodeTests` fail on a key no Swift type reads.

Base: `https://<public_host>` (ops/hub.json, e.g. `my-mac.example.ts.net:8443`)
Auth: `Authorization: Bearer <ops/secrets/hub.token>` on everything except
`/healthz` and `/`. The dashboard sets a `life_token` cookie from `/?code=` (a login code): a browser token `b1.<expiry>.<session or empty>.<mac>`, never the hub token. It lasts 30 days, each `GET /` renews it, and raising `browser_gen` in hub.json signs every browser out at the next `ops/hub.sh restart`. A cookie holding a raw token opens nothing (till 2026-12-24 `GET /` swaps an old one for a browser token).
Session tokens (on unless ops/hub.json has `"session_tokens": false`): every
session the hub runs gets its own bearer token in `LIFE_SESSION_TOKEN`, and
every scheduled job one for `job-<name>`; lifectl and `ops/hublib.py` send it
in place of the hub token. It is `s1.<id>.<hex HMAC-SHA256 of the id under
the hub token>`, so nothing is stored. With it the hub sets `X-Life-Thread`
to that session whatever the caller sent, and writes the session as `by` and
`author` into every JSON object body. It is refused (403) on the owner-only
routes: the approve/deny/reopen of an action (a session may dismiss only
its own open proposal; another session's answers 403), `POST
/api/v1/spend/budget/clear`, `PUT /api/v1/spend/model`, `PATCH
/api/v1/settings`, `PUT /api/v1/usage`, `POST /api/v1/threads/{id}/messages`,
`POST /api/v1/devices`, `POST /api/v1/app/install`, `POST /api/v1/app/mac`,
`POST /api/v1/recs/{id}/reply`, `POST` and `GET /api/v1/mic`, `POST
/api/v1/voice` and `POST /api/v1/voice/hush`; on observations with source `app`, `health` or
`phone`; and on `POST /api/v1/threads` from a job (a session's own new one is
its sub-session). The hub token is the owner's and passes all of them.
Errors: `{"error": "..."}` with a 4xx/5xx status.
**Caching (speed phase, 2026-08-26):** every 200 JSON GET carries an `ETag` (a hash of the body); send it back as `If-None-Match` and an unchanged answer is a bodiless 304. Pair with `GET /api/v1/changes` to learn *when* to re-fetch. Responses over ~1.4 KB are gzipped for a client that accepts it.

### GET /healthz
→ `{"ok": true, "time": RFC3339}`. Unauthenticated (used by launchd/uptime checks).

### GET /
Spend + sessions dashboard (HTML). First visit: `/?code=<login code>` sets the cookie to a browser token for whoever minted the code, then 303s to `/` (a spent, unknown or expired code 303s too, setting nothing). `&next=/api/v1/blobs/<ref>` then lands on that blob instead of `/` (the phone app's "Open in browser" on an .html card file); any other `next` is ignored. The token itself never goes in a URL (#161). Every answer carries `Content-Security-Policy: frame-ancestors 'none'; object-src 'none'; base-uri 'none'`, `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer` (#158).

### POST /api/v1/login-codes
→ 201 `{code, expires_in: 60}`. A code for the token this request carries (the hub token or a session's), good for one `/?code=` visit inside a minute. `ops/hub.sh url` and the phone's "Open in browser" use it.

### GET /api/v1/projects
→ `[{"name", "dir"}]` — ops/hub.json projects ∪ subdirs of projects_root.

### GET /api/v1/spend/summary
Query: `days` (default 30, max 3650), or `hours` (wins over `days`; lines up with the
`five_hour` plan meter). Both surfaces' Spend page asks `days=30` and draws only `history`
and `unknown_models` — the range picker and its tiles went on 2026-09-25.
→ `{generated_at, days, window_hours, total_usd, today_usd, messages, unknown_models[],
   by_day[Bucket], history[Bucket], by_project[Bucket], by_model[Bucket], by_trigger[Bucket],
   jobs[Bucket], palette[], sessions[Session]}`
`by_day` and `history` buckets carry `models[Bucket]` — that day's dollars split by model,
dearest first (2026-09-17: the day chart is a stacked bar, the split is its tooltip).
`history` is every day since the first transcript, oldest first, whatever the window
(2026-09-22: the day chart is all-time). `palette` is the
colour-slot order for that stack: `palette[i]` is the model key drawn in series colour i
(console `--s1…--s8`, phone `MixSeries`), `""` for an unused slot; a slot belongs to the
MODEL (spend/summary.go `palette`), never to its rank, so changing the range never repaints
a bar; it covers every model in `history`. A model the hub's list does not name, or
one that lost its family's slot to an older generation, takes an empty slot
(by name, so that slot can move when the set of models in `history` changes);
a dated or `[1m]` variant beside its plain id, and models past the eight, draw grey.
`by_trigger` / `jobs` (2026-08-26) are the hub's own split of the same window, from what its
runs reported: thread turns keyed by what woke them (`message` = the owner, `checkin` = schedule,
`decision` = an approval; `messages` = turns, in-flight turns counted at their live estimate)
and scheduled-job runs keyed by job name (`messages` = runs). Both are subsets of `total_usd`
— "what do the check-ins cost?" as a number.
`days` is 0 for an `hours` window; `window_hours` always states the window, and
`by_day` holds at most one bucket inside a sub-day window.
Bucket: `{key, usd, messages, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, models[Bucket]?}`
Session: `{session_id, project, cwd, start, end, usd, messages, models[]}`
USD is API-equivalent cost computed from local transcripts (hub/internal/spend/pricing.go).

### GET /api/v1/spend/quota
Plan-limit meter: what `/usage` in the Claude Code CLI shows, joined with local usage.
Hub reads the OAuth token from the Keychain item "Claude Code-credentials" (never stored) and
calls Anthropic's `GET /api/oauth/usage`; cached 60s.
→ `{generated_at, fetched_at, available, error?, billing?, windows[Window], extra?}`
`billing: "api"` (#262): Claude Code is signed in with no claude.ai plan (an organization's
managed key or an API key), so there are no windows; `available` is false and `error` empty,
and the surfaces say "Billed by the API, no plan windows" in grey.
Window: `{key, label, note, utilization (percent), resets_at, starts_at, spent_usd, messages,
   headroom_usd, by_model[Bucket], scope_model?, burn_pct_per_hour, full_at}` — `label` names the
   scope and the length (`All models · 7 days`, `Fable · 7 days`) and `note` says whose spend
   fills it, so two same-length bars are not read as one inside the other; spent/by_model
   are local list-price $ inside [starts_at, now]; headroom_usd = spent*(100-util)/util
   (0 if unknown). Keys: `five_hour`, `seven_day`, plus one per model-scoped limit, whether
   Anthropic reports it as a top-level bucket (`seven_day_opus`) or inside `limits[]`
   (`kind:weekly_scoped`) — those get `scope_model` (family, e.g. `fable`) and count only that
   family's local spend. `burn_pct_per_hour` = fill rate from the last 45 min of local spend
   (falls back to the window average); `full_at` = projected 100% at that rate, **null** when the
   meter is full, idle, or more than a month out.
   Every time field here (`resets_at`, `starts_at`, `full_at`, `full_at_typical`) is **null when
   unknown**, never Go's year-1 zero: Anthropic sends `resets_at:null` for a scoped bucket it is
   not currently metering, and the console rendered that zero in Eastern time as "resets Dec 31
   7:03 PM" — a limit that appeared to reset four months out. With no
   `resets_at` there is no window start either, so `spent_usd`/`by_model` fall back to a trailing
   window of the bucket's own length and both surfaces say the reset is unknown.
   Three paces, in decreasing order of how much they are guessing:
   `measured_delta_pct` / `measured_span_hours` / `measured_pct_per_hour` — Anthropic's own
   percentage now minus its own percentage up to 8h ago, from readings the hub stores every
   10 min (obs `spend`/`quota`); all zero until ≥20 min of history exists for this generation
   of the window. `typical_pct_per_hour` + `full_at_typical` — the same $→% rate as
   `burn_pct_per_hour` but over the trailing 24h, so a lull does not forecast "never fills";
   both zero for a locked or idle meter. Locked families are excluded from every shared-meter
   pace: they cannot spend again until they reset.
   `tone` / `outlook` / `foot` — the words and colour both surfaces print verbatim (2026-09-14):
   `tone` `bad` (≥100%) | `warn` (≥85% or over by reset) | `""`; `outlook` `locked` |
   `over by reset` (meter ahead of `elapsed_pct`, 2026-09-27) | `≈N% by reset` (the window's
   average pace to the reset) | `idle`; `foot` is the clock only
   (2026-09-25): `4 d 2 h left · 41% of the week gone · resets Sep 30 12:00 AM` (Eastern), or
   `reset time unknown`. `elapsed_pct` — share of the window's clock that has run, 0..100 (0
   when the reset is unknown); both surfaces draw it as a tick on the bar, so the bar's fill
   against the tick is "35% of the budget, 65% of the week". Dollars and the measured delta
   no longer print under the bar; they stay in the JSON for the chat facts.
`available=false` + `error` when the Keychain/token/endpoint is unreachable — app shows the reason.
With no Keychain or credentials file the token is `CLAUDE_CODE_OAUTH_TOKEN` from the hub's environment (a daemon-mode hub).
While usage cannot be read (an API login aside), new sessions start one rung below where they would have, and
`next_reason` says so; the 10-minute `quota` tick returns the error, so it is in the hub's log and on the `quota` row of `/status`'s clock (`last_error`).
`plan` (the Configuration page's "Powered by" block): `{name, via, usd?, period?, charged_on?, month_usd, brand:{mark, color, ink, logo?}}`
— `name` `Claude`, `via` `Claude Code`, `month_usd` list-price $ of every transcript since the 1st
(local time), `brand` the provider's tile (internal/brand). `usd`/`period`/`charged_on` are the
subscription's price and newest charge, absent until an owner's agent wires a source that knows
them (the hub has no billing API). Always present.
`next_model` / `next_reason`: the rung a new session would start on and why it is not the top one.
The fable day cap (see `/spend/budget`) outranks the plan meters here: past it `next_model` is the
rung below fable and the reason is "fable $N of $250 today — back at midnight EST" (the hub's time_zone abbreviation, or plain "midnight" for a zone with none).

### GET /api/v1/spend/model
The model ladder at the top of the Spend page.
→ `{default_model, explicit, starts_on, reason, options[], rungs[]}` — `default_model` is what a NEW
session is pinned to, `options` is the whole ladder top first (fable, opus, sonnet), and `rungs` is
`[{model, open, why}]` in the same order: `open:false` when a session could not start there now,
`why` the one bucket that shuts it ("Fable · 7 days at 92% (cutoff 82%), resets in 2d") or the fable
day cap. The surfaces strike a closed rung through and only let you pin an open one.
`starts_on`/`reason` are what the picker would actually hand a session right now, walked from the
PINNED rung (`default_model`) rather than from the top of the ladder — the ladder only ever steps
down from what the owner pinned, so `starts_on != default_model` means a bucket really did override
their choice, and `reason` is empty otherwise. (`/spend/quota`'s `next_model`/`next_reason` answer the
different question of what an unpinned session would get, so the surfaces must not show them under
a set toggle — that read as "the ladder is handing them fable 5 instead".)
Never set (`explicit:false`) → `default_model` mirrors `starts_on` and nothing is written until
the owner taps.

### PUT /api/v1/spend/model
`{default_model}` — one of `options`, or `""` to hand the choice back to `model_policy`.
Same body back. The value is stamped into `threads.model_class` at CREATE and never re-read for
that thread: a conversation keeps its model for life, so the prompt cache survives (no switching in the
middle of a chat). Flipping it
steers the next new session only; running and existing sessions are untouched.
400 on a model above `model_cap` (`PATCH /api/v1/settings`); on GET those rungs read `open: false`,
`why: "above the model cap (<family>)"`.

### GET /api/v1/spend/budget
The day's spend guards (2026-08-26, `ops/hub.json model_policy`; both numbers are the owner's knobs).
The hub's own spend for the current day in the hub's time_zone — finished thread turns, in-flight turns at their
live estimate, scheduled-job runs.
→ `{day, budget_usd, spent_usd, percent, level, unattended, thread_cap_usd, fable_cap_usd,
fable_spent_usd, fable_floor, locked_at, cleared_at, note}`
**The fable day cap** (`fable_daily_usd`, $250) is the guard in force: `fable_spent_usd` is what
fable earned today (from `thread_runs.model`), and once it passes the cap `fable_floor` names the
rung every new process starts on instead (`claude-opus-5-5`, read off the ladder) until midnight in the hub's time_zone,
when fable is available again. Nothing pauses: the day stays usable, just on the cheaper rung.
**The points ladder below is off** (`daily_budget_usd: 0` → `level: off`, `unattended: true`); it
is one number away from being back.
`level`: `off` (no budget) · `ok` · `warn` (≥80%, one FYI) · `refuse` (≥100%: unattended wakes —
check-ins, jobs, calendar agent items — are skipped/held until midnight in the hub's time_zone; the owner's messages and
approvals always run) · `locked` (≥120%: the same pause, one more FYI — the day blew through) · `cleared`
(the owner lifted today's pause). `unattended` is the one bit the wakers read. `thread_cap_usd`: a
single thread's check-ins stop for the day once it has spent this much (the owner's messages to it
still run). `note` explains the current level in a sentence.

### POST /api/v1/spend/budget/clear
Lift today's pause (and a lock): `level=cleared` for the rest of the day (the hub's time_zone) whenever spend
is past the budget; the meter keeps counting. Under budget nothing is paused, so the level stays
`ok`/`warn` and only `cleared_at` records the call. → State (as GET). 409 when no budget guard
is configured.

### GET /api/v1/usage
The opt-in weekly heartbeat (hub/internal/usage). → `{on, last_sent, install_id, host, payload}` —
`payload` is exactly what a send carries: `{version, active_days, sessions_started, goals, pages,
token_bucket}`, counts only. `host` is where it goes: `usage_host` in ops/hub.json, else the
project's PostHog (`https://us.i.posthog.com`). Off unless the owner said yes at setup (`usage_opt_in`).

### PUT /api/v1/usage
Body `{"on": true|false}` — the Settings switch. → State (as GET). 400 without `on`.

## Actions — the approval queue

Action: `{id, created_at, updated_at, project, kind, title, detail, gated, exec_type, exec_payload, state, decided_at?, decided_via?, result?, error?, thread_id?, note?}`
`thread_id` = the session that proposed it (lifectl fills it from `$LIFE_THREAD_ID`, which every thread run exports). When the owner decides, the hub posts the decision into that thread as an `owner` message of kind `decision` ("Approved: <title>" + the owner's `note`), which resumes the agent — so approving is how a proposing session gets told to go ahead, and the owner can keep replying in the thread.
kind ∈ `money|delete|contact|share|commit|other` — the first five are ALWAYS gated.
exec_type ∈ `none|shell{cmd,dir?}|claude{project,prompt}` (nothing here can contact anyone; contacting other people is kind=contact via a future connector).
A `claude` run is always gated, and so is a `shell` run whatever its kind, unless `cmd` is one plain line (no `; & | < > $ ( ) { }`, backtick, backslash or newline; no `* ? [` outside quotes and no unclosed quote) starting with an entry on the hub's free list (`Queue.FreeShell`, set in `cmd/hub/main.go`; `ls` by default). The kind is the proposer's word; the command is what runs.
state: `proposed → approved|denied → running → done|failed|uncertain`. Ungated actions are auto-approved and run at once. `uncertain` = the run was cut off from outside (the hub restarted under it, the 30-minute timeout, a signal), so it may have done all, part or none of its work; `failed` is a clean non-zero exit. The card's record word is "Unknown - check before retrying", and the proposing session is told once, through `deliver`, to verify before re-proposing. A proposal whose kind, exec_type and exec_payload match a `done` or `uncertain` action from the last 7 days is held for the owner whatever its kind, its detail ending "Same command as <id> (<state> <day>)". A `relay` is held only on an `uncertain` one from the same sender with the same payload (a relay repeated after a `done` one stays free), and the free-relay allowance never releases it.
A gated proposal sends the owner one NEEDS YOU push; approval and completion are events on the action, never a second ping. The push SPEAKS a sentence, as a card's does (`notify/voice.go`): the proposer's `say`, or — when it wrote none — `Hey, I need your approval. <title>.` (`actions.spokenApproval`; "Please approve: <title>" stays as the written alert and as the fallback for a notifier with no card lane). What was spoken is stored on the row and returned as **`said`**, drawn under the detail on both surfaces exactly as an ask's is. `said` means SPOKEN: it is written on the push path only, so an ungated action (no push) is empty.

### GET /api/v1/actions
Query: `state` (`open` = proposed|approved|running, or an exact state), `thread` (optional: only that session's proposals — a chat reads its own cards instead of filtering the whole queue), `limit` (≤500). Newest first.

### POST /api/v1/actions
Body: `{project?, kind, title, detail?, gated?, exec_type?, exec_payload?, thread_id?, run_id?, message_id?, source?, say?}` → 201 Action. `say` is the one sentence the push speaks (`lifectl propose --say`, `lifectl relay --say`), ≤400 characters after cleaning, and comes back as `said` once it has been spoken. `gated:false` cannot un-gate a gated kind. `run_id`/`message_id` are the backlink to the run and reply that proposed it (as on an ask; `lifectl propose` fills `run_id` from `$LIFE_RUN_ID`; a scheduled job fills it with its `GET /runs/{id}` id); `source` is who proposed — `claude:thread:<id>` | `claude:job:<name>` | `lifectl` | `app` — and defaults to `claude:thread:<thread_id>` when a thread is given. A request from a session (`X-Life-Thread`, as lifectl sends it) proposes as that session: `thread_id` and `source` are set to it, and a body naming another session is a 403 (#76: approved, a proposal is carried out by the session it names, with that session's grants) — handing another session a task is `relay`.

`exec_type`: `none` (the proposing session carries it out on approval; a job's approved `none` starts a session to do it; 400 for a gated one whose title or detail names an `ops/` script outside the sessions' `prompt_tools`, since its Approve could run nothing: put the command in a `shell` payload) | `shell` `{cmd, dir?}` | `claude` `{project, prompt}` | `relay` `{to, text, now?, todo?}`. Every type but `none` is run by the hub itself on approval, so the proposing session's decision message says so — do not run it or propose it again, check it with `GET /api/v1/actions/{id}` — and a job's approved one starts no session unless the owner wrote a note (life-distributable#86). A Deny reaches the session as before. `relay` — one session handing another a task or a fact (`lifectl relay <session-id> "text" --now|--todo "title"`). A relay needs `thread_id` (the sender), a `to` that is another live session (400 for itself, an unknown or archived one, empty text, or text over 4000 characters), and says which it is, exactly one: `now: true` (a steer, read at once) or `todo: "<title>"` (an open to-do on the receiver's list, one line, 80 characters at most); neither or both is a 400 naming `--now` and `--todo`. A `todo` relay's `title` is `Put on the to-do list of “<target title>”: <todo>`; once let through the hub files the item on the receiver's list (`asked_by` = the sender's title, as `POST /threads/{id}/todos` would) and queues one hub prompt carrying the words, held while the receiver's turn runs and delivered at once if it is idle, never a steer, and stored as a `relay` message so the receiver wakes with its full memory, not as a lean check-in; `result` starts `Filed as to-do <n>`. Whatever `kind` and `gated` say, the free allowance decides (#268): fewer than 50 free relays between the two sessions (either direction) and fewer than 800 across the hub in the last 24 hours, and it is filed approved (`decided_via: auto`, no card) and delivered at once; past either limit it is gated, with `Asked because <the limit>.` added to its detail, and a held one is sent by itself (every 5 minutes) once the allowance has room again. Its record is written by the hub, not the proposer: `title` = `Send to the session “<target title>”`, `detail` = the exact words, then `Why: <the proposer's detail>`. Once let through, a `now` relay is delivered into `to` as a `relay` message (role `system`, author `claude:thread:<sender>`, under a frame saying they are that agent's words passed on, directly or with the owner's approval, not the owner's own) — steering it if it is working, waking it with full memory if not — and records a `prompts` row; `result` names both. A bare Approve does not wake the sender (it has nothing to do); a note or a Deny does. This is the only way an agent's words reach another session: `POST /prompts` from `claude:thread:<id>` to another session is still a 400. Every turn also opens with an `[Other sessions live right now …]` block — id, working | waiting on you, title, newest first, at most 12 — so sessions know what is in hand elsewhere without anyone being woken.

### GET /api/v1/actions/{id}
→ Action + `events: [{id, action_id, ts, event, actor?, note?}]`, oldest first — the audit trail: `proposed` (actor = source), `approved`/`denied` (actor = `decided_via`, note = the owner's note; `auto` for an ungated kind), `ran`/`failed` (actor `hub`, note = result or error). Only this read carries it; the list and the board return the bare Action.

**Header `X-Life-Decider` (approve/deny only).** The second credential. The hub token is on the hub host's disk where every session reads it, so on its own it must not decide anything. The phone keeps the code in the Keychain and sends it on every request; the console keeps it in `localStorage`. The hub stores only its SHA-256 (`ops/secrets/decider.hash`, armed by the tty-only `ops/decider-set.sh`) — while no hash exists the header is not required. A missing or wrong code is a **403** and an audit event (`refused`), never a silent no-op.

### POST /api/v1/actions/{id}/approve
Query `via` (default `app`). Optional body `{message?}` = the owner's note to the proposing session. Needs `X-Life-Decider` when armed. → 200 Action (now approved/running). 403 without a valid code. 409 if not in `proposed`. The hub relays the decision into the proposing session as a prompt. Since 2026-09-17 both surfaces decide the other way round — an `action:<id>` reply on `POST /prompts` with outcome `approved|denied`, the note being the message — and this route serves a proposal with no session (a scheduled job's) and `lifectl`.

### POST /api/v1/actions/{id}/deny
Optional body `{message?}` as above, same 403. → 200 Action (denied). 409 if not in `proposed`.

### POST /api/v1/actions/{id}/dismiss
The silent close every card has. Query `via` (default `app`). The proposal leaves the board, nothing runs, the session is not told — so no `X-Life-Decider`; the trail records `dismissed`. → 200 Action (`dismissed`). 409 if not in `proposed`. Both chats fold it to one grey line with Reopen, like a dismissed ask. A session may dismiss only its own proposal (`lifectl dismiss <id>`, e.g. after rewording it as a new one): `via` becomes `claude:thread:<id>` whatever it sent, and another session's proposal is 403.

### POST /api/v1/actions/{id}/reopen
Undoes a dismiss: → 200 Action (`proposed` again, trail `reopened`). 409 if not `dismissed`. The owner's only: a session gets 403.

Every Action carries `outcomes: [{value, label, hint?}]` — the buttons on its card, worded once in `store/close.go` like an ask's: `approved` Approve, `denied` Deny, and for a session's proposal `""` Reply (a job's has no session to talk to). A Rec carries the same shape (`accepted` Accept, `declined` Decline, `""` Reply). `hint` (2026-09-26) is what the pick does in a few words — the console's button tooltip and the chat bar's line under the chips — so neither client keeps its own table.

Every Ask, Action and Rec row also carries where it stands with the owner (`store/close.go` AskStanding / ActionStanding / RecStanding — review-primitives step 7; the clients' own state lists are deleted):
- `open` bool — the owner's move: their buttons show (an ask `open`; a proposal `proposed`; a rec `proposed`).
- `closed` bool — finished: ✓/✕, no buttons. An `answered` ask is neither open nor closed (the owner's words went in, the card waits on its session), and so is a `deferred` rec (parked: it keeps its buttons, off the open list).
- `folded` string, omitted when empty — a silent close drawn as one grey line with Reopen: `dismissed` (a dismissed ask or proposal; a rec `expired` with the note `dismissed`), or `read` (a read ask closed on Read with no words, resolution "Read", or an older "Read it" / "Watched it"; a read ask whose detail links a video blob carries verb `watch`).
- `lane` string — whose colour: `mine` | `chores` (a step of a dated item no session is behind that is owed `on` its day or repeats, 2026-09-27; a sessionless one-off `by` step is `mine`, 2026-10-19) | `homework` (a practice ask) | `recs` (every rec) | `agents` (a closed row an agent, the hub or the gate closed).
- `window` string (2026-09-27, the `items` table) — when it is owed: `now` (an ask, a proposal) | `on` (its day only) | `by` (owed until its day, overdue after) | `soon` (no day: an undated to-do, every rec). A calendar item carries it too, and so does every agenda entry that is an item (omitted on a run or a job).
- `reopen` bool, omitted when false — a closed card that carries Reopen: every closed ask but an `install` or `superseded` one (an ask → `open`), every closed rec but a `superseded` one (→ `proposed`), and a `dismissed` proposal (a decided one already ran or was refused).

**One items table** (2026-09-27, inner design step 9): asks, calendar items, recs and action proposals are rows of ONE `items` table + `item_events` (src `ask`|`cal`|`rec`|`action`, the object's own id). Every route above and below answers as before; a rec's scoring ledger stays in `recs` and an action's run record in `actions`, keyed by the same id. A fired calendar step IS its card — no second ask is minted (`ask_id` is the item's own id). Recs are pull-only: the recs package cannot push or raise a card (`TestRecsCannotPush`).

### GET /api/v1/decider
Is the code this surface holds the right one? Reads `X-Life-Decider` like approve does but decides nothing. → 200 `{armed, sent, ok, set_at?}`; `ok` is true when the code verifies **or** no code is armed; `set_at` (RFC 3339, only when armed) is when the hub's current code was made, so a refused code can be dated against it. Lets a surface check itself before an approval fails on it.

### POST /api/v1/land
A session's commits on their way to main, when sessions run as their own user (`session_user`; `ops/land.sh` sends it from the session's clone). `{branch, bundle_b64, say?}`, with a session token (or `X-Life-Thread`) naming the session. Fetches the bundle to `refs/incoming/<session>` and proposes a commit action that runs `git merge --ff-only <sha>` in the main checkout (plus `make build` and a hub restart when `hub/` changed). A local commit is not gated, so the hub decides it at once (`decided_via: standing`) and it runs with no card; `ops/land.sh` waits for the result. A landing that changes the gate's own files (`gatePaths` in `server/land.go`: the actions package, the decider check, this lane, the owner-only routes, the tool list and its check, the Makefile, the scripts the hub runs as the owner on a landing or build) is the owner's card instead, titled "Change the approval gate" and approved with the decider code, and `say` (one line, at most 700 characters; `ops/land.sh --say "..."`) is required: it is the card, the what and why in plain words. Any land card's detail is the commits' own words, one paragraph each, with no shas, file list or diff stat. → 201 the action; 400 bad bundle, or a gate landing with no `say`; 403 no session; 409 the lane is off (no `session_user`), main has moved, or nothing to land.

## Scheduler (ops/schedule.json)

JobSpec: `{name, project, when, prompt, timeout?, enabled?}`; `when` ∈ `daily@HH:MM | weekly@Mon HH:MM | every@6h | manual`.
Jobs run headless Claude in the project dir; the wrapped prompt forces a JSON result `{summary, findings[], needs_you[]}`.
**One clock (2026-08-28):** the scheduler has no ticker. A job's cadence is a standing prompt row (`author: hub`, `target: job:<name>`, `repeat: <when>`) that the hub reconciles from the table at boot and on reload — one queued row per enabled clock job, none for `manual`/disabled/removed ones; an unchanged cadence keeps its `not_before`, a changed one counts from the job's last run. The threads clock (`DuePrompts`, once a minute) fires it like any other prompt: a child row (`parent` = the standing row's id) is written and the job runs with that child's id on its run row (`prompt_id`); a gated job (`gate` shut) or one still running is **held** — nothing written, asked again next tick; a budget-refused one records a skipped run and a `failed` child; the standing row then advances to its next occurrence. `POST /schedule/{job}/run` still runs a job at once, ungated, with no `prompt_id`.
Routing: findings → `POST /actions` (gate applies); needs_you → an ask (kind `other`) on the idle `hub` thread, so it lands on Your turn; summary → the run record only (`GET /runs`). A failed run is a run row with `ok:false` + `error`; nothing pings.

### GET /api/v1/schedule
→ Table `{jobs[], default_tools[], prompt_tools[]}`.

### POST /api/v1/schedule/reload
Re-reads ops/schedule.json → Table. 400 on a bad table (old one stays).

### POST /api/v1/schedule/{job}/run
Fires the job now → 202 `{job, status:"started"}`. 404 unknown job.

### GET /api/v1/runs
Query `job`, `limit`. → `[{id, job, started_at, finished_at?, ok?, summary?, output?, error?, cost_usd, session_id?, prompt_id?}]` newest first. `prompt_id` names the wake (child prompt row) a scheduled run answered; absent for `lifectl run <job>` and runs before 2026-08-28.

### GET /api/v1/runs/{id}
→ the Run above + `text` (the prose the model wrote before its JSON envelope, if any), `findings: [{kind, title, detail, exec_type, exec_payload}]`, `needs_you: [string]` (both `[]` when the output did not parse). A proposal from a scheduled job has no session; its `run_id` is this id, and both surfaces open the card on this read. 404 for an unknown id.

## Status & goals

### GET /api/v1/status
→ `{ok, time, uptime_s, pending_actions, jobs, time_zone?, app_installed?, app_profile_expires?, app_profile_days_left?, clock: [ClockTask]}`

`time_zone` is the IANA name of the hub's clock: hub.json `time_zone`, or this
Mac's own zone when that is empty. Clients format "today" and clock times in
it; absent (an older hub, or a Mac whose zone has no findable name) they use
the device's own zone.

ClockTask: `{name, every, next_due, last_start?, last_end?, running, last_error?, runs, errors, syncer?}` —
`syncer` marks a task registered with `clock.Sync` (it pulls from outside; each run lands in `sync_runs`; none ships, a source an agent builds registers one) —
one row per housekeeping loop on the hub's one ticker (`internal/clock`, 2026-08-28):
`quota` (10m), `prompts` (the wake, 1m), `calendar` (asks + nags, 1m), `recs`
(6h), `usage` (the opt-in heartbeat, 7d), `cert` (24h), `backup-age` (6h), and,
only with APNs configured, `badge` (1m) and `install` (1m). `every` is human ("1m", "6h"); `last_error` is the last run's error and
is cleared by the next success; `errors` counts failed runs since boot. A task
never overlaps itself: still running when due → skipped, due again on the
first tick after it finishes. Both Settings screens print the table.

Goal: `{id (slug of title), created_at, updated_at, title, statement, horizon: month|quarter|year|ongoing, cadence: daily|weekly|monthly, status: active|paused|done, sources, last_reviewed_at?, note_count, digest?, digest_at?, section? (the group the owner files it under, "" = none), emblem: {symbol: health|money|agent|market|audience|learn|art|goal, hue: 0..359}}`

`emblem` is the goal's face on a page (so a card is never blank): derived from the goal's name on every
read (`goals.EmblemFor`), never stored or editable. Both surfaces draw the same
symbol (console: inline SVG; phone: the matching SF Symbol) in the same hue, a
whole degree; `goal` is the fallback target with a hue hashed from the id.
Note: `{id, goal_id, created_at, author: owner|claude:<job>, kind: note|review|suggestion|metric, text, by (the author in printable words: the session's title, "You", else the author without `claude:`), thread_id? (the writing session, while it exists)}` — append-only.

`digest` is the goal's CURRENT STATE in flat prose (what is true, what is open,
next checkpoint) — what a session reads instead of the note history. It is
rewritten in place, not appended; `digest_at` dates the summary, not the goal,
so a stale digest reads as stale. Notes remain the append-only history.

### GET /api/v1/goals
Query `status`. → `[Goal]`, active first. `digest` is omitted from the list
(it is the first call of every session and must stay small); read one goal for it.

### POST /api/v1/goals
Body Goal fields (title required) → 201 Goal. 400 on duplicate slug.

### GET /api/v1/goals/{id}
→ Goal.

### PATCH /api/v1/goals/{id}
Body `{field: value}` for title|statement|horizon|cadence|status|sources|digest|section → Goal.
Setting `digest` stamps `digest_at`. `section` names the group a page lists the goal under
(`lifectl goal <id> set section "Health"`; `""` ungroups it); goals sharing a section are one group.

### GET /api/v1/goals/{id}/notes
Query `limit`, `since=digest` (only decision/context/intent notes newer than the goal's `digest_at` — what the digest does not know yet). → `[Note]` newest first. Note = `{id, goal_id, created_at, author, kind, text, by, thread_id?}`: `by` is who wrote it in words — the session's title for a `claude:thread:<id>` author (`thread_id` set when that session still exists, so a page links it), "You" for `owner`, else the author minus its `claude:` prefix. Both surfaces print `by` and the date and never `author` or `kind` (the kind is a session's filing word, not the reader's).

### POST /api/v1/goals/{id}/notes
Body `{author?, kind?, text}` → 201 Note. kind=review stamps `last_reviewed_at`.

## Observations (append-only) & blobs

Observation: `{id, source, kind, ts, tz, payload (JSON), blob_ref?, ingested_at, schema_version, uniq_key?}`. Never updated or deleted.

### GET /api/v1/observations
Query `source`, `kind`, `account` (exact `payload.account` — one finance account's rows, e.g. `?source=simplefin&kind=transaction&account=CHECKING (1234)`; the account page's Transactions list on both surfaces), `since`, `until` (RFC3339; anything else is a 400), `limit` (≤1000). Newest first. `after_id` (2026-09-26) pages forward instead: only rows with a larger `id`, oldest first (`after_id=0` starts at the beginning of the window) — keep the last `id` you saw and ask again; nothing is missed or read twice, which paging by `ts` could not promise. `q`: the payload contains this text, any case, inside the other filters (a plain scan, no index; narrow it with `source`/`kind`/`since`). From a shell: `lifectl obs [kind] --source S --account A --since T --until T --after-id N --limit N --q TEXT` passes each through (a `YYYY-MM-DD` there is that day's local midnight).

Every write — these POSTs, the mic, the syncers — goes through one `obs.Ingest` (`internal/obs/ingest.go`): one transaction per call, `tz` stored as an IANA name (abbreviations, `UTC` and empty become `America/New_York`; a region name like `Europe/Paris` is kept), a `blob_ref` must name a stored blob (store it first: multipart below, or `POST /blobs`), and what a kind registers (revisable, hooks such as the workouts rebuild) happens on every path. A future writer keys its rows `<device>:<seq>` under its own source.

### POST /api/v1/observations
JSON body `{source, kind, ts?, tz?, payload?}` → 201, or `multipart/form-data` with those fields plus `file` (photo) → blob stored content-addressed at `sha256/xx/<hash>.<ext>`, `blob_bytes` and `filename` merged into payload. A `kind=upload` file (a document sent to a session) is also saved under its own name in `data/imports/intake/` — the base name made one safe path component, the same bytes under the same name reused, a different file under a taken name `name-2`, never overwritten — and `intake_path` (absolute) is merged into the payload.

### POST /api/v1/observations/batch
JSON body `{source?, items:[{source?, kind, ts?, tz?, payload?, uniq_key?}]}` (≤2000 items; `source` at the top level is the default for items that omit it) → 201 `{inserted, skipped}`. `uniq_key` is the row's identity inside `(source, kind)` — e.g. `steps:2026-08-20`, a HealthKit sample UUID: re-sending a key the store already has is skipped, never duplicated, so a connector can re-read a window for late-arriving data. Rows without a key are always inserted (the table stays append-only either way). One invalid item fails the whole batch.

### POST /api/v1/voice
JSON body `{thread_id?, secs}` → `{speaking:[key…]}`. The phone's Play button (`Speaker.toggle`) says its line is being heard for `secs` (≤300) and posts `secs: 0` when it stops or is cut off. The session (`thread_id`; none = a card outside a session) is marked in `threads.Voice`, so its Sessions row leads with the "speaking" pill, and every push waits while anything is heard: one voice at a time. A push held past 45 minutes goes out anyway. Owner-only, like `/voice/hush` and `GET`/`POST /mic`: a session token gets 403 (#168).

### POST /api/v1/voice/hush
`{card}` → 204. Drops that card's queued spoken line and leaves the card open: dismissing the audio is not dismissing the card. An ask whose line is queued carries `waiting_to_speak: true`; its Play button reads "Waiting to speak", and a double tap sends this.

### GET /api/v1/voice/ear
Query `device, route (headphones|speakers|none), output?, idle?, by?` → `{ears, line?: {id, card, thread_id, text, at}, voice}` — a Mac's ear (`notify/ear.go`). The hub's Mac runs `ops/bin/ear` (`ops/ear.swift`, `by=ear`, every 2 s); the desktop app polls the same way while it is open, and on the Mac whose helper polls, the helper's word wins. `route` is where that Mac's sound goes now, `output` the device's name ("AirPods Pro"), `idle` the seconds since its last keyboard or mouse input (absent or negative = unknown). A card's spoken line goes to the first of: a Mac with its Audio switch on and headphones in; the phone, when its last word was headphones; a Mac with Audio on, on its speakers, used in the last 5 minutes; else the phone's push as before. The chosen Mac is handed the `line` to say with the system voice `voice`, once; `ears` = this Mac may say a line now (an output and its Audio switch on). A Mac that stops polling for 10 s is not picked.

### POST /api/v1/voice/ear
`{device, id, outcome: playing|spoke|silent, why?}` → the GET shape. `why` (optional): a silent line's reason, written to the hub's log. The ear's word on the line it was handed: `playing` = started (the session's row shows "speaking"; the card is marked heard), `spoke` = said to the end (the phone gets a quiet banner), `silent` = it could not (the phone's push says it instead; for a begun line, only when its headphones left, else a banner). A line no Mac starts within 15 s goes to the phone. `device` on both routes is the Mac's host name, first label, lower case: up to 40 of a-z, 0-9 and `-`, never `phone`, else 400.

### POST /api/v1/voice/stop
Body `{id}`: the line the tile shows (`devices[].line` on `GET /api/v1/settings`) → `{stopped}`. The Devices card's Stop: if a Mac is still saying line `id`, it stops within a poll, its card stays open, and it is not said again. `stopped` false = that line has already ended (the next card's line is never stopped by it). 400 with no `id`. Owner only (403 to a session token), as are both `/voice/ear` routes.

### GET /api/v1/mic
→ `{on, warm, since?, device?, thread_id?, box?, origin_ms?, text, volatile, segments, seq, status?, stopping?, error?}` — the console's microphone (`server/mic.go`). `text` is the finals of the current take joined, `volatile` the tail still changing (memory only, never stored), `seq` bumps on every change so the console can redraw its box only when something moved; `status` says what the helper is doing (loading the model, permission, listening, stopping); `stopping` = off but the take is still finalizing (a tap right after a phrase: the last final lands within the second, and the console keeps following its box until this is false). `warm` = a helper is standing by with the speech model loaded and the input CLOSED, so the next switch-on is instant; the hub keeps one warm from boot and after every take. A take that hears nothing for 5 minutes switches itself off and says so in `error`.

### POST /api/v1/mic
JSON body `{on, thread_id?, box?, origin_ms?, send?: {page}}` → the same view (+ `sent`, the new session's id, when an off started one) (503 with `error` when the helper cannot start). `on: true` runs `ops/bin/mic` (`ops/mic.swift`, Apple's on-device SpeechAnalyzer, nothing leaves the Mac) and every FINAL phrase lands as a `console/speech` observation — payload `{text, started, ended, words:[[t0_ms, t1_ms, word]…], device, thread_id?, box?}`, `ts` = the phrase's start, `uniq_key speech:<start ms>` (`lifectl obs speech --source console` reads them). `on: false` closes the helper's stdin; it keeps hearing 0.6 s for the word in flight, finalizes (the tail lands as a last phrase; a tail it could not finalize is kept as text too) and exits, and the response is the whole take. Only the owner switches it on (the Mic button on the console's bar, a box's own Mic button, or a lone tap of the Option key while the console has focus); the hub never does on its own — the warm helper opens no input until the owner's "go" — except to put the switch back after a restart: `data/mic.on` holds the thread while the mic is on and goes at off, and a hub that boots and finds it switches on again. Already on + `on: true` = the same take continues, and a different `thread_id` moves it: the rows from then on carry that session (the console sends it as the caret moves between boxes; empty = no box, rows only). `box` = the console composer the words go to (rows carry it; empty = none); `origin_ms` = the tap on, kept in `data/mic.on` and in the view so a restart never moves it. `on: false` with `send: {page}` (the console adds it on a tap off on a page other than Sessions) starts ONE new session with the take's phrases that went into no box (no `thread_id`, no `box`) and the page; nothing to send = no session; a second off finds nothing past the last send. Only that POST sends — a restart, the idle switch-off or a dying helper never do. `ops/hub.json` `mic_input`: `default` (the macOS default input) or `builtin` (the Mac's own microphone).

### GET /api/v1/observations/counts
→ `[{source, kind, n, first, last}]` — what data the hub has.

### GET /api/v1/sources
→ `{groups:[{id, title, blurb, note?, sources:[{id, title, from, storage, status: connected|failing|live|manual, last?, error?, last_ok?, failing_since?, fails?, total, summary?, kinds:[{kind, n, first, last, note?}], accounts:[{label, via?, detail?, url?, n?, last?}], brand:{mark, color, ink, logo?}}], tag, color}]}` — the data-source inventory behind the Configuration page's "Data sources" cards and the source page under each: "what am I connected to right now". `brand` is the card's tile (`brand.ForSource`: the source's own mark, else initials on slate; `logo`, when set, is one SVG path in a 24×24 box drawn in `ink` in place of `mark`, embedded in the hub from Simple Icons, never fetched) and each group is a one-word `tag` drawn in its `color` (`sourceTags`; the group's title on slate when it has no row). A static catalog (`health` — Apple Health from the phone; `phone` — the Life app itself) joined with live obs counts; any source with rows that the catalog does not name is listed under `other` (the hub's own `spend` rows are hidden). A source whose clock syncer records runs in `sync_runs` (one row per run, written by one hook in main.go) is `connected` or `failing` by its newest run, and a failing one carries `error` (what the upstream said), `last_ok` (the last run that worked) and `failing_since`/`fails` (the current streak — how old the numbers under it are). A run skipped for want of a credential is not recorded. Ordering: groups keep menu order, `sources` are alphabetical by title, and `accounts` are alphabetical by label UNLESS one of them carries `n` — where a count is shown the order is biggest-first, which is a real order. `n` counts rows, not things: a kind's `note` says what one row is (a snapshot of everything vs. one row per item), because a snapshot count reads as an item count otherwise. `summary` is the folded row's few words for `accounts` (every source starts collapsed to one row): the one line's label when there is one, else "<first label> + N more"; absent when `accounts` is empty. Clients fold every row by default, sort each section by title, and pull every `failing` source out of its section into one "Not syncing" section at the bottom.

### GET /api/v1/blobs/{ref...}
Serves a stored blob (immutable, cacheable).

### POST /api/v1/blobs
Query `ext` (letters/digits, ≤8: `png`, `jpg`, `m4a`); raw body (≤64 MB) → 201 `{ref, bytes}`. Blob first, then refs: store the file, then send the rows that name it as `blob_ref`. Content-addressed, so the same bytes twice are one blob.

## Threads — the app's main object

Thread: `{id, created_at, updated_at, title, project, goal_id?, model_class ("" = auto by goal/policy | judgment | build | a model id: the rung its wakes start on), parent_id? (the session that started this one with `prompt --new`/`thread new`; absent when the owner or the hub did, and always on a standing role; a sub-session draws under its parent), activity? (first line of what a running session is doing now), turn_tools?, turn_cost_usd?, turn_at? (running only: the turn in flight's tool calls, dollars so far and the time of its NEWEST tool call, the turn's start until the first, so the clock on the row moves exactly when the count does, never on thinking or text alone; both surfaces print "N tool calls · today 10:09 PM · $1.12" on the chat's working line and the session card, as a finished turn prints its end line), turn_tasks? (running only: the background tasks the turn waits on, `[{id, type (local_agent = an Agent helper | local_bash ...), subagent_type?, description?, started_at? (when the hub first saw it listed), doing? (its newest log line, or a helper's newest tool call, read live), done?, total? (a "45/100", "45 of 100" or "45%" in its last 20 log lines; total 100 for a percent)}]`, the CLI's last background_tasks_changed list; an async helper's end is no event, so "N subagents running" reads this), running_actions? (any status: the approved actions this session proposed that the hub is executing now, the same row shape with type `action`: id = the action's, description = its title, started_at = when it was decided, doing?/done?/total? = its newest output line, or a count its executor reports; no log route), status: idle|running|needs_you|done|archived, claude_session_id?, schedule, schedule_prompt, last_run_at?, next_run_at? (derived: next scheduled wake; absent if unscheduled/archived), unread, cost_usd, cost_by_model? (GET one thread only), tokens, tokens_in, tokens_out, tokens_cache_read, tokens_cache_write, last_message?, last_message_at?, last_message_kind? (kind of that message; `error` = the turn died, so a list must not print it as the session's answer), needs_you, speaking? (true while this session's card is being spoken into the owner's headphones — the board's "speaking" pill), waiting_to_speak? (true while its card's line is queued and not heard yet — behind a replay or another card; the board's "waiting to speak" pill), model? (GET list and one thread only: the model id the session is running on — its live run's `--model`, else the newest run that named one; absent when it never ran with an explicit model. Both surfaces print it short on the session card, "fable 5"), model_label? (that id as both surfaces print it: "fable 5.1"), schedule_label? ("weekly Sun 17:30"), pill ({word, tone}: the status capsule — "running"/running, "your turn"/needs, "done"/done, "idle"/idle — drawn when the board has no `pills` for the session)}` — the labels and `pill` ride GET list and one thread only (2026-09-14, `threads/labels.go`), so the console and the phone print the same words.`
Message: `{id, thread_id, ts, role: owner|claude|system, kind: message|update|needs_you|error|checkin|decision, text, cost_usd, tokens, tokens_in, tokens_out, tokens_cache_read, tokens_cache_write, attachments: [blob_ref], run_id?, queued, steered, in_reply_to?, outcome?, replies?: [{ref, outcome?, label}]}` — `replies` (2026-09-17) lists every card the message answered (see POST /prompts), first = `in_reply_to`/`outcome`, absent on a plain message; each reply's `label` (2026-09-26) is the verdict word the "↩ <label> · <card>" line prints, from the hub's one table (`store/close.go` `ReplyLabel`: an ask's own button word, a rec's Accepted/Declined/Later/Replied, a calendar step's Did it/Won't do/About, else Done/Won't do/Approved/Denied/Replied) — never posted; `in_reply_to`/`outcome` (2026-08-28) are copied from the prompt that delivered an owner message (see Prompts), so a surface can show the pick under the owner's words (console: "↩ Read · <card>", the card's own label) — otherwise nothing on screen says the pick went into the prompt.
**Cost** (dollars are the headline, not tokens): `cost_usd` is dollars, and it moves while a session works — settled turns carry the CLI's own `total_cost_usd` (already priced at whichever model ran the turn), and the turn **in flight** is estimated by pricing each streamed message's usage at the model named on that message (`internal/spend` rates), so a chat that switched models mid-run is billed at both rates rather than one blended one. The estimate is replaced, never added to, when the turn settles. `cost_by_model` — `[{model, cost_usd}]`, dearest first, empty models meaning the run took the CLI default — is returned by `GET /api/v1/threads/{id}` only; it comes from `thread_runs`, so it is exact for settled work.

**Tokens**: `tokens` is the sum of all four buckets — on a resumed chat cache reads are ~99% of it, so a total without them reads an order of magnitude low. Settled per turn from that turn's `usage` on the result line (the Message figures); a thread's total also carries the turn **in flight**, summed live off the streamed assistant messages, so a running session's number climbs while it works. The live share slightly under-counts output tokens until the turn settles. Chats that predate the counters were back-filled once from the run logs on disk, thread totals only — their old messages read 0.
Event: `{id, thread_id, run_id, ts, kind: thinking|text|tool_use|tool_result, title, body, summary}` — one streamed step of a turn (claude runs with `--output-format stream-json`; the hub tails the output every poll). `title` is a scannable one-liner for tool calls ("Bash · lifectl goals"), `summary` the same call in plain English ("List goals", "Read hub/internal/server/server.go", "Search for \"steer\" in hub/") — from the tool's own description when it has one (Bash), a template otherwise, and a Haiku one-liner filled in a few seconds later for a shell command without a description (re-fetch such events with `ids`); `body` the input / result text (≤4000 chars). The final reply is stored as a Message, not duplicated as a text event. `run_id` on Messages and Events is really a *turn* id: it links the message that started a turn (owner/checkin/decision) and the reply it produced to the events between them.
**Runner (2026-08-21):** one claude process per thread (tmux, `--input-format stream-json`, stdin fed from a file the hub appends to via `lifectl feed`), kept alive ~15 min after its last turn. **Messaging a working session:** `POST …/messages` always succeeds — the message is written to claude's stdin at once. While a turn is in flight claude picks it up at its next tool boundary (*mid-turn steering*; the message is stored with `steered=true` and prefixed so the agent knows it arrived mid-work); between turns it starts the next turn in the same process; with no live process a new one starts with `--resume`. `queued=true` only appears while a pre-runner one-shot run is still in flight. Turn ids of one process are `<run>`, `<run>-t2`, …
Attachments are photos the owner sent with a message: the app first uploads each as an `app/photo` observation (multipart `POST /observations`, payload `{via:"session", thread_id?}`), then passes the returned `blob_ref`s. The hub appends the blob file paths to the prompt so Claude reads the images natively; the app renders them via `GET /blobs/{ref}`. A document (PDF, CSV…) is an `app/upload` observation instead; its prompt line also names the copy the hub saved under its own name in `data/imports/intake/` (`intake_path`, above) — "N. <blob path> — saved as <intake path>".
Each owner message or scheduled check-in resumes the same Claude Code conversation (`--resume`). **Board rule:** a session surfaces to the owner only when it elects to, by raising an **ask** (below). `status=needs_you` is derived: a non-running thread has it iff it has active asks; `needs_you` on the Thread is that count. A run that raised asks (or failed — that raises an `error` ask, after the hub has retried a transient API failure twice on its own) stores its reply with kind `needs_you`, bumps `unread` and notifies the owner. Any other reply finishes quietly: status=done (or idle if scheduled), no unread, no notification. Fallback: `NEEDS YOU:` lines in a reply whose run raised no asks are turned into asks so nothing is lost. The app's Sessions board lists asks + proposed actions; sessions live under "All sessions".

### GET /api/v1/threads
Query `archived=1` to include archived; `q=<words>` keeps only the sessions whose title, goal, standing prompt, last message or cards (any ask the session ever raised) carry every word (case-insensitive) — `lifectl threads --q <word>`, how an agent finds the session with experience in a task before `lifectl relay`. Newest **message** first — the `ts` of the last message on the thread, whoever wrote it (the owner, the agent, a calendar item, the hub), so the list reads as the order things were said; `updated_at` is NOT the sort key (ask closures, status flips and cost settlements bump it too), and only a thread with no message yet falls back to it. Both surfaces keep this order as given. `last_message` is a preview here (a few lines, "…"-ended); `GET /threads/{id}` carries the whole text.
Query `persona=1`: only the sessions that play a role, in role order, each carrying `persona` (the role's key), `role` (its words, "Chief of staff"), `reports_to` (the role key it reports to on Configuration's org chart; omitted when it reports to the owner) and `owns_goals` (the ids of the goals the role owns, a string array; omitted when none). Any thread on any list or GET that plays a role carries the same three. Both surfaces draw them as the people grid at the foot of the Sessions list.

### POST /api/v1/threads
Body `{prompt, title?, project?=life, goal_id?, schedule?, schedule_prompt?, attachments?: [blob_ref], via?}` → 201 Thread (status running). `prompt` may be empty if `attachments` is not (title becomes "Photo <date>"). 400 on an unknown blob ref. `via: "console"` (the web console sends it) makes the session's copy of the message end with a one-line stamp — the time and the `ops/py.sh trail.py at HH:MM` / `motion --at HH:MM` commands that read the console's own log (`console/trail`, `console/motion` observations) for that minute; the log itself is never put in the prompt. `via: "app"` is the phone and the desktop app. Any other value is stored as "".
**Routing:** a plain message from a surface (`via` set, no `title`, `goal_id` or `schedule`, project `life`) goes past the router first: a local model (Ollama, `qwen3:8b`) or the cloud's small model reads the roles and the live sessions and may hand the message to the session that owns that work, which then answers in its own chat. The reply is that session, with `routed: true`. A message no other role owns goes to the chief of staff (`staff`, else an older install's `assistant`), also `routed: true`; only where neither role has a session does it start a plain new session (`routed: false`). lifectl's `thread new` and scheduled sessions are never routed.

### POST /api/v1/route
Body `{prompt, model?}` → `{thread_id, why}`: where the router would send this message, without sending it (`thread_id` "" = a new session). `model` tries another Ollama model.

### GET /api/v1/settings
→ `{model_cap, models, owner_name, devices}`: the owner's model cap kept in `ops/hub.json`, and the devices the voice reaches. `devices` = `[{device, kind: mac|phone, hub?, audio, ears, output?, here?, saying?, at?}]`, the hub's Mac first, then every Mac whose ear has polled, then the phone when one is registered: `audio` = its Audio switch (default on), `ears` = its output now, `headphones|speakers|none`, or `""` when its ear has not polled in 10 s (not running, or asleep), `output` = that output's name, `here` = used in the last 5 minutes, `saying` = a line is being said there now, `line` = that line's id (the Stop sends it), `at` = its last poll (the phone: its last route report, else its registration). Configuration's Devices card draws one tile each. The team is not a setting (#259): sessions always take standing roles and the router hands each new message to one. `model_cap` (`""` = none): the best model the ladder may start a session on, one of `models` (the ladder, best first); the picker never starts above it. `owner_name` is hub.json's `owner_name`, read only (not a PATCH key): what the apps call the person the hub serves, the org chart's top node and their messages' author; `""` = none, and the apps say "You".

### PATCH /api/v1/settings
Body: any of `{model_cap: string, audio_by: {device: bool}}`; any other key is a 400 (`team_mode` and `plain_sessions` too, since #259), as is a `model_cap` off the ladder. Writes `model_cap` into `ops/hub.json` (every other key kept in place) and applies it at once, no restart. `audio_by` sets Macs' Audio switches (kept in the hub's `settings` table, `voice:audio:<device>`); off cuts the line that Mac is saying and it is not picked again until on. → the GET shape. Owner only: 403 to a session token.

### GET /api/v1/personas
→ `[Persona]` in role order, Persona = `{key, role, covers, who, lane, route_lane, brief, team, reports_to, goals, builtin, session}`: the built-in roles (`staff`, the chief of staff; `assistant` where an older install has it) and every role added since, each at its newest words; `session` is the id of the session playing it ("" = none yet), `team` the group the owner lists it under, `reports_to` the role key it reports to on Configuration's org chart ("" = the owner), `goals` the ids of the goals it owns (a string array, `[]` for none).

### POST /api/v1/personas
Body `{key, role, who, brief, name?, covers?, lane?, route_lane?, team?, reports_to?, goals?: [string]}` → 201 Persona, with its session made (title `name`, else `role`). `key`: 2-24 lowercase letters, digits or `-`, not taken. The owner asks the chief of staff for a role, and the chief of staff runs `lifectl persona new`: only the owner's token or the chief of staff's session may call this (403 to any other session). Append-only: a role is a `persona_defs` row.

### PATCH /api/v1/personas/{key}
Body `{field: value}` for role|covers|who|lane|route_lane|brief|team|reports_to|goals → Persona; a built-in role may be rewritten too. Written as a new `persona_defs` row, so the old words stay. Same callers as POST; 400 on an unknown key or field, or on emptying role, who or brief. `goals` is the ids comma-separated here (`"a,b"`, "" clears them). `reports_to` ("" = the owner) must name another role and not one that reports to this one at any depth: 400 otherwise, on POST too.

### GET /api/v1/threads/{id}
### PATCH /api/v1/threads/{id}
Body `{title|schedule|schedule_prompt|goal_id|model_class|persona|status(idle|done|archived)}`. `persona`: the role this session plays — a key from the roles table (`assistant`) or `off`; 400 on an unknown key. Renaming a session with a role records the old title, so its brief can say what it used to be called. `model_class` (2026-08-26): which rung this thread's wakes start on — `auto` (= "", the goal's class from `ops/hub.json model_policy`, else the default class), a class name (`judgment` = the ladder's top rung, `build` = opus) or a model id; 400 on an unknown class. A change to `schedule`/`schedule_prompt` (also `POST /threads` with a schedule) appends a `system` message of kind `schedule` to the conversation ("Checks back daily at 09:00 · next … \n\n<instructions>", or "Standing instructions cleared…") — the app shows it as a green card so the owner sees when and why an agent will wake. GET …/messages returns only the NEWEST such row (2026-10-06: one card per session), its "next" read live off the standing prompt and its `ts` moved to just after the latest check-in run that started after it. `status=archived` behaves like POST …/archive (kills + clears schedule). `status=idle` on an archived thread un-archives it (conversation resumes).
**One clock (2026-08-28):** a session's schedule IS its standing prompt row (`author: hub`, `target: <id>`, `repeat: <schedule>`, `text: <schedule_prompt>`); `schedule`, `schedule_prompt` and `next_run_at` on the Thread are read off that row (`next_run_at` = its `not_before`: the time the clock will actually fire, so a wake held while the session works shows as already due). Setting `schedule` cancels the old row and queues a new one (`every@` counts from `last_run_at`); `""`/`off`/`manual` cancels it; 400 on a cadence that is not `daily@HH:MM | weekly@Mon HH:MM | every@<duration>`. `POST /prompts/{id}/cancel` on the standing row is the same as `schedule: ""` (and posts the same card). Archiving cancels every queued prompt aimed at the session.

### GET /api/v1/threads/{id}/messages
Query `limit`. Chronological. An owner/system row carries `author` (`owner` | `hub` | `claude:thread:<id>`, copied from the prompt that delivered it; rows older than the column read by role) and, for a session author, `author_title`; both surfaces print "sent by …" in the bubble's lower-right corner, a session as a link to it.

### POST /api/v1/threads/{id}/messages
Body `{text, attachments?: [blob_ref], via?}` (text and/or attachments) → 202 Thread. While running the message is queued (see above), not rejected. 409 if archived. `via: "console"` as on POST /threads: the message carries the trail stamp for its minute.

### GET /api/v1/threads/{id}/events
Query `since` (event id, default 0), `before` (event id, default none) and `limit` (default 500, max 2000). Chronological events of all the thread's runs with id > since and id < before. `since=0` alone = the NEWEST `limit` events; `before=<oldest held>` = the page before those (walk back to the start of a long run); `since=<newest held>` = what came after — poll with it for a live view. A client keeps every event it has loaded and only extends the window either way; it never re-reads "the newest N", because that window moves with every step and the block above a steering message would count down as the block below it counts up. `ids=1,2,3` instead returns exactly those events (to pick up a `summary` that was filled in later). The summary the CLI writes when it compacts a session is not a step: it is no longer stored, and one stored earlier is never returned.

### GET /api/v1/threads/{id}/tasks/{task}/events
One Agent helper's own steps, so a surface can open a subagent and see its work. `{task}` is a `turn_tasks[].id` (an `agent-` prefix is accepted). Query `since` (event id, default 0) and `limit` (default 500, max 2000). Read-only, straight from the CLI's transcript of that helper (`<projects>/<cwd slug>/<claude_session_id>/subagents/agent-<task>.jsonl`), never stored: events in the shape of `/events` (`{id, thread_id, run_id: "", ts, kind, title, body, summary}`, tool_use/tool_result/text/thinking parsed as the runner does), oldest first, `id` = the event's position in the file, so `since=<newest held>` polls a live helper. 404 when the session has no such helper transcript.

### GET /api/v1/threads/{id}/tasks/{task}/output
A background shell's log (`turn_tasks[].type` `local_bash`), so a surface can open a long job and read it. → `{lines: [string], cut: bool}`: the newest 64 KB of the CLI's `<tmp>/claude-<uid>/<cwd slug>/<claude_session_id>/tasks/<task>.output`, read-only and never stored, as lines with colour codes and blank lines dropped and a carriage-return redraw (a tqdm bar) kept as its last frame; `cut` = the log is longer than what came back. 404 when there is no such log.

### GET /api/v1/threads/{id}/todos
A session's to-do list (`threads/todos.go`): work that can run now, filed by the session when a new task reaches it mid-task, and shown to the owner under the session's name. Not Coming up (a prompt with a time). → `{todos: [{id, thread_id, created_at, text, asked_by, state, note, closed_at?}]}`, `state` `open` first then `waiting` (its `note` = the outside thing it waits on), oldest first in each; `?all=1` adds `done` and `dropped`. The same open and waiting rows ride each thread as `todos` on `GET /threads` and `GET /threads/{id}` (absent when the list is empty, which is the resting state: a turn that ends with an `open` item is followed at once by one the hub opens on it, at most twice per untouched item). 404 for an unknown thread.

### POST /api/v1/threads/{id}/todos
Body `{text, from?}` (`from` = who asked: the owner or a teammate's name) → 201 the new row, `state: "open"`. A session writes only its own list (403 otherwise; a task for another session is a relay).

### PATCH /api/v1/threads/{id}/todos/{todo}
Body `{state, note?}`: `done` or `dropped` (note = what happened), `waiting` (note required: what it waits on; 400 without), `open` (its wait ended). → `{todos: […]}`, the list after the change. 404 for a number not on that thread's list; 403 for another session's list.

### GET /api/v1/threads/{id}/steps
→ `[{message_id, run_id, tools, thoughts, steps, first_id, last_id, segments?: [{ref?, tools, thoughts, steps, first_id, last_id}]}]`, one row per message that opened or steered a run, in chat order. The COUNTS a run block prints, computed in SQL from `thread_events` — a turn regularly runs into the hundreds of tool calls (the longest so far is 1,131 events), so a surface that counts what it has fetched is one page size away from being wrong. The split at a steering message is the hub's: a steered message shares its `run_id` with the message that started the turn and takes the events stamped between it and the next starter; the first starter also takes anything earlier. `first_id`/`last_id` bound the block, so drawing its steps is one ranged read — `events?since=<first_id - 1>&before=<last_id + 1>` — however long the run is. Zero counts for a starter whose run has not produced a step yet.

**`segments`** (2026-08-28) = that block CUT at the cards the agent raised while it ran, so both surfaces draw fold · card · fold instead of hanging every card off the wrap-up reply — you can answer mid-chain while the agent keeps working. Absent when the run raised no card (one fold, as before). One segment per card plus a tail: `ref` is `ask:<id>`/`action:<id>`, the card drawn AFTER those steps, and `""`/absent on the tail — the steps since the last card, still growing while the run works. The segments tile the block exactly (same total, contiguous `first_id`…`last_id`), and each is opened by the same ranged read as a whole block. Cards are placed by their `created_at` inside the run that raised them (a card's `run_id` is the process's, a starter's is the turn's — `<run>`, `<run>-t2`, …); a card raised outside any run is placed by `message_id`, as before, and a superseded ask cuts nothing. A card a client does not draw (a dismissed ask leaves the transcript) is folded into the next segment client-side, so the counts still add up.

### GET /api/v1/changes
The change feed (speed phase, 2026-08-26): one parked request instead of polling every screen. Query `since` (the `version` from an earlier answer; absent = answer at once), `wait` (seconds to hold the request, default 25, max 30), `thread` (narrow the message/event/summary/cost part to one chat). → `{version, changed}`; the hub answers the moment the version differs from `since` (`changed:true`) or when `wait` runs out (`changed:false`, same version). The version is opaque — compare, never parse — and moves on any message, thread update, status flip or unread change, ask or action transition, calendar/rec/goal edit. Streamed steps move only the **thread** scope (each event, filled-in tool summary, and the exact cost in flight); the global scope instead ticks at most every 15 s while any turn is in flight, so a running session's row still updates without the root loop re-fetching every screen once a second (2026-09-14). The app: `refresh → changes(since) → refresh…`, with every refresh an `If-None-Match` GET, so a quiet minute costs two ~200-byte round trips. A parked request the hub answers because it is shutting down carries `restarting: true` (`changed:false`, same version; 2026-10-08): the app drops its connection pool on it and connects to the new hub afresh, since a pooled connection to the old one kept requests queued for minutes after every restart.

### POST /api/v1/threads/{id}/checkin
Run the scheduled prompt now → 202.

### POST /api/v1/threads/{id}/stop
Kill the thread's claude process mid-turn (tmux session). Thread → idle with a system `error` message "Stopped by you."; the Claude conversation is kept and the next message resumes it. 200 Thread; 409 if not running.

### POST /api/v1/threads/{id}/archive
End the session: kill any running run, clear the schedule (so it is never woken again), status → archived, hidden from the default list. Conversation kept; resumable after un-archiving. Allowed in any status. 200 Thread.

### POST /api/v1/threads/{id}/read
Clear unread → 204.

## Workspaces

A role's own files: what it knows of its lane, under `data/people/<persona>/`, next to the blobs. Every session reads them; only the role's own session (`by: claude:thread:<its id>`) or the owner writes, so one role's notes are never another's to edit. Every write keeps the old copy under `.versions/`. Markdown, JSON and CSV only; a name is one or two path segments of letters, digits, `.`, `-`, `_`; a file is at most 16 MB. The role is the folder, never part of the name: a name that starts with `<role>/` (the form a listing shows) is read and written as the bare name, and the hub lifts any file already under `data/people/<role>/<role>/` out at startup, the newer copy winning, the other kept in `.versions/`. All three answer 503 when the hub has no workspace folder.

File: `{persona, name, bytes, updated_at, head? (the first heading or line of a markdown file), unlinked?}`. `unlinked` (a one-role listing and a PUT's answer; never on README.md): no other file in the folder names this one by its path or file name, so a session starting at README.md, the role's front page, never reaches it. The fix is a line in README.md.

### GET /api/v1/workspace
Query `persona` (a role's key or the id of a session playing it; absent = every role) → `[File]`, name order. 404 on an unknown persona.

### GET /api/v1/workspace/{persona}/{name...}
The file itself, `text/markdown` / `application/json` / `text/csv` by its name. 404 when missing.

### PUT /api/v1/workspace/{persona}/{name...}
Body `{text, by}` (JSON) or the raw file with any other content type → 200 File. A request from a session (`X-Life-Thread`) is `by` that session whatever the body says (#76). 403 when `by` is a session other than the role's own; 400 on a bad name. `lifectl workspace put <name> text|@file` from a session writes its own; from a shell, `--persona <key>`.

## Asks — what agents need from the owner (docs/ASKS.md)

Ask: `{id (ask-xxxx), created_at, updated_at, thread_id, thread_title?, run_id?, message_id? (the reply it was raised in — the app scrolls there), goal_id?, title, detail, kind: decision|access|physical|read|install|error|other, class: unblock|read|install|practice|step, surface: mobile|web|any, state: open|answered|done|dismissed|superseded, check_hint, said? (the sentence this card's push SPOKE, word for word — the raising session's `--say`, else the hub's fallback; written on the push path only, so it is absent on a card that never pushed; both surfaces draw it under the detail behind a speaker rule, never as the first line), resolved_at?, resolved_by? (owner|verifier|claude:thread:<id>), resolution?, superseded_by?, thread_running, cal_id?, cal_day?, outcomes: [{value: ""|done|wont, label}], verb}` — `verb` (2026-09-26) is the kind's one word, the card's caption on both surfaces (`store.AskVerb`: read · install · decide · grant · do · restart, "for you" for an unknown kind)

**`outcomes`** (2026-08-28) = the ways THIS card can be answered, in the order to offer them, the first being the default; `value` is the prompts `outcome` the pick posts (`""` = words only, the card stays open). Computed from `kind` in one table (`store/close.go` `AskOutcomes`) so both surfaces draw the same chips and a wording change is one edit: `read` → **Read** (done) · Respond (`""`); `decision` → Reply · **Decided** (no "Not deciding": not deciding is Reply or Dismiss); `access` → Reply · **Granted** · Won't grant; `physical`/`other` → Reply · **I did this** · Won't do; `install` → Reply · **Installed** · Won't install; `error` → `[]` (Restart, not Respond). ("Reply", 2026-09-18, was "Replying": one wording across ask, proposal and rec cards — the same `{value, label}` shape rides on every Action and Rec, see `POST /actions/{id}/dismiss`.) The words differ because the act differs, and the wrong word makes the reader doubt whether the card needed them at all. On a `read` card **Read** sends the owner's words and closes it (with no words it wakes nothing), **Respond** sends them and leaves it open, and the surface's Dismiss closes it silently — see *A read card* in `docs/ASKS.md`. Telemetry is free: `prompts.outcome` joined to the ask's `kind` is how the owner answers each kind of card, no extra table and no per-card model call. `install` is the app-update card: both surfaces draw it teal with the title, the detail and ONE Install button (no Respond row); the hub retags any "Install app build N" title to it whatever kind the session sent (`AddAskOn`) and its surface is always `mobile` — the phone is the thing being updated.

**`class`** (2026-09-12) = WHY the owner is asked, where `kind` is how they answer. `unblock` — a session is stopped on the owner (a missing billing account; every `decision`/`access`/`physical`/`error`/`other` ask a session raises); `read` and `install` — copies of the kind, named so the board can count them apart; `practice` — a repeating step of the owner's the calendar minted from a `homework` item (a daily practice round); `step` — a dated step of the owner's the calendar minted from an `owner` item (book the dentist). Set at insert: a session's ask takes `ClassFor(kind)`, the calendar's `fire` sets `practice`/`step` (an item that dates a session's own ask — `ask_kind` set — keeps the kind's class). The stored column is what the split rests on: without it a fired homework, a reminder and an agent stopped on a billing account all wore the same red "for you" pill. Only an `unblock`/`read`/`install` ask **blocks** its session: a `practice` or `step` never sets `needs_you`, is never a session's "for you", and is listed on the board only under `calendar`. `lifectl ask add` cannot set it; it is the calendar's to give.

**`thread_running`** (2026-08-27) = the session that raised this is running right now, on this ask or on anything else. It says whether the owner NEEDS to answer yet. Both surfaces wear it on the card and the bundle heading, the console sinks a running session's bundle under the idle ones, and a reply to a running session is a steer (read at its next step), not a wake. The owner MAY always answer: see **Raised mid-chain** below.

**`cal_id`/`cal_day`** (2026-08-25) = the calendar item that minted this ask, and the day it was dated for. Set by a sub-select on `cal_items.ask_id`, never stored on the ask. It is the line between the two ways a session reaches the owner: a **schedule** is a session that wakes on a cadence and lands under "Checking in later"; a **calendar item** is one dated thing that fires once. So both surfaces group calendar-raised asks apart from session asks, badge them with their date, and drop the owning session's title and running cost — a reminder to buy a tranche is not a session reporting in, even though a session owns the thread it hangs off.

**Raised mid-chain** (2026-08-28, replacing `held`). A card reaches the owner the MOMENT the agent raises it — the push goes out at `AddAsk` (never for `read`, which is blue on both surfaces and waits to be looked at), the count moves, both boards draw it, and both chats draw it inline at the step it was raised at (`steps.segments`) — never held for the wrap-up message. Answering while the session runs is a **steer**: the prompt is handed to the live process at its next tool boundary (`steered=1`), so the agent gets the answer and keeps working. There is no `held` field, and nothing on either surface is hidden because a session is busy.

Two things stay turn-end business: the session keeps `status=running` (`settleStatus` turns it into `needs_you` if the turn ends with the card still open), and `message_id` is linked at `finishTurn` for anything the segments do not place. `finishTurn` does not push — one card, one buzz, at the moment it is raised.

The earlier rule (2026-08-22 to 2026-08-28) held a running session's non-`read` cards off the phone so answering could not talk over the agent mid-work; it exists in the history because the steering path made the premise wrong.

**The console counts everything, and holds nothing back** (two working threads that raised six cards count six, each to reply to or dismiss). It is where a running session gets steered — the composer says "Steer it while it works" — so every active ask is answerable there. One number, `asks.length + proposed actions`, on:

- **both** nav badges. Sessions and Your turn print the same figure by design; sessions *working* is what the pulsing "Working" group in the list is for, and counting it in the badge read as one more notification.
- the **Your-turn page**, as approvals then one heading per session over its own stack — "all six in the Your Turn section, but separated into three" — every card carrying Open-and-reply / Done / Dismiss.
- the **sessions list**, whose "Your turn" group is the sessions those asks belong to, headed `N in M sessions` with each card's own share on it (`3 for you`). A session whose every open card is a `read` sits in the same group, wearing a blue "N to read" pill (and its chat head a blue "to read" pill rather than the red "your turn"); there is no separate "To read" heading — one list of sessions calling for attention. The heading's cards add up to the badge.

Nothing on either surface builds a list from `thread.status`; a thread carries status, an ask carries the work, and the two drifting is what once put a card in the console's YOUR TURN group that no count agreed with and no button could clear.
**Surface** (2026-08-24) = where the ask gets done: `mobile` (the phone is the tool — install a build, tap an itms-services link, grant a permission), `web` (the computer is — paste a key, run an OAuth flow, drop a file, read a console page), `any` (a decision, an answer, a real-world step; the default). Since 2026-09-23 it is a hint on the card, not a filter: both surfaces count and draw every ask (the phone's folded "N waiting on the laptop" row is gone); the phone still never draws a console route as a link button. Set explicitly (`lifectl ask add --surface web`) or inferred at insert from the text (`threads.InferSurface`: an itms-services link or "install app build" → mobile; a `:8443/#/` console route, "on the Mac", "web console", "api key", "oauth" → web; an `access` ask carrying a link → web). Unsure is always `any` — hiding an ask is the expensive mistake.
Lifecycle: an agent raises one mid-run (`lifectl ask add`, run id from `$LIFE_RUN_ID`); at run end the hub sets `message_id`. An owner message in the thread moves every open ask there to `answered` — except read cards and the owner's own dated work (class `step`/`practice`), which only a reply through their card answers; `answered` is off the board and lasts one turn: a good turn that ends without closing the ask sets it `open` again (2026-09-20) — unless the message carries `in_reply_to: ask:<id>` (see Prompts), then only that ask; the next run's prompt starts with an "[Open asks…]" block and the agent closes them (`done`/`dismissed`). The owner can resolve from the app: `done` and `dismissed` by them each queue a prompt referencing that ask (`outcome` `done`/`wont`), so the session is woken and told exactly which one — and, since 2026-08-27, a dismissal reaches the agent instead of being only recorded. Re-raising a same-titled active ask on a thread supersedes the old one. `PATCH /threads/{id} {status:done}` on a needs_you thread dismisses its active asks ("clear from board"). Rows are never deleted; `ask_events` logs every transition.

### GET /api/v1/board
Query `surface=web|mobile|desktop` (default `web`). The ONE definition of "your turn", built by the hub (`internal/attention`) since 2026-08-26 so the console and the phone draw the same numbers instead of each computing their own. Returns `{surface, count, working, calendar: [Ask], sessions: [{id, title, n, first, running, actions: [Action], asks: [Ask], steps: [Ask]}], for_you: {thread_id: n}, reads: {thread_id: n}, installs: {thread_id: n}, first: {thread_id: ask-or-action id}, todo: {thread_id: title of that first card}, detail: {thread_id: body of that first card, ≤400 chars}, badges: {your_turn, calendar, recs}}`. `todo` is the one line a session card prints under its name in place of the last reply — the card that needs the owner, never a description. `detail` is that card's body, clamped to three lines under it: the Your turn page was deleted and this is the one thing it showed that a session row did not. `reads` is how many of `for_you` are `read` asks: equal to `for_you` means that session only asks the owner to read, and both surfaces draw the row blue ("N to read"), never red. `installs` (2026-09-12) is the same for `install` asks: equal to `for_you` means the row only asks the owner to install a build, drawn teal ("N to install") — a real ask beside it wins, red.
- **The owner's own work is the calendar's, not a session's turn** (2026-09-12). An ask of class `practice` or `step` (see Ask `class`) is listed under `calendar` and nowhere else: not in `count`, not in any session's `for_you`/`first`/`todo`, no bundle under `sessions`. Sessions is where something is BLOCKED on the owner; the Calendar tab and its badge count these.
- **…but a listed session's row draws what its chat draws** (2026-09-20). A bundle carries `steps`: the `practice`/`step` asks whose thread is that session — still uncounted, never what lists a session or the card its row opens on. `open` is per listed session `for_you` + its steps: every open card the chat draws. Both surfaces draw the first two cards of a row as cells (the phone since 2026-09-23) and say "and N more" for the rest of `open`.
- `count` is what the tab and the page header print; `badges` are the three red ovals (`your_turn` == `count`; `calendar` = open `owner` items whose day has come (scheduled or fired — a step listed under Today counts before 08:00 fires it); `recs` = undecided recs — a count, never pushed). Sessions carries no number.
- `calendar`: asks a calendar item minted (`cal_id` set), listed on their own with their date. `sessions`: one bundle per session, approvals' sessions first then the asks' in first-ask order; inside a bundle approvals then asks, each NEWEST FIRST (the row leads with what the chat is on now, and "and N more" opens the older ones in place); `first` is the card its heading opens on (newest approval, else newest ask); id `""` = "Proposed by a scheduled job".
- Neither surface holds anything back since 2026-08-28: a running session's cards are counted and drawn like any other, its bundle just sinks under the sessions that have stopped. `working` = how many of `count` came from a session still running (the pulsing group's share), not a set of hidden items.
- **One board for both surfaces** (2026-09-23): every active ask and every proposal, approvals first then asks, newest first inside a session; `for_you` is every item per thread. `surface` only echoes the query — with ONE exception (2026-10-01): **an install card is listed only on the device it updates**. `mobile` (the phone) leaves out the desktop app's "Install desktop build N" card, `desktop` (the desktop app) leaves out the phone's "Install app build N" card — out of `count`, `for_you`, `installs`, `pills`, `sessions`, `first` and `section`, as if it did not exist — and `web` (the console) lists both. (Until then `mobile` folded `surface=web` asks into an uncounted `laptop` list and sank crashed runs, and `web` put `web` asks first — the "waiting on the laptop" concept, since removed.)
- **An answered ask is on neither board** (2026-09-20): it is the agent's move, so it leaves `count`, `for_you`, `pills`, `sessions` (asks and `steps`), `calendar`, `open` and `first`; its chat still draws it as "waiting on agent".
- **The Sessions page's groups** (2026-09-14): `headings: [{key, label, count, n, show}]`, always `your_turn · working` in that order (a session in `section` whose `parent_id` is a live session puts the TOP of its `parent_id` chain in `section` too, under the more urgent of the two, your_turn over working, and `home: {thread_id: top_id}` names that top for every such child, so a client draws the child as a cell on the top's card and never as a row (the links between get no section of their own); heading counts stay the cards' sessions) (`to_read` existed 2026-09-13 → 09-17; reads and installs now file under `your_turn`, told apart by their pill; `recent` went 2026-09-20 — an ended session with no card open is on neither surface's Sessions list, only under All sessions: the phone's `AllThreadsView`, the console's `#/sessions/all`), `n` sessions under each, `show` how many to draw (0 = all), `count` the words after the label — cards, not sessions ("3 in 2 sessions · 1 working", "1 · 1 for you"). `section: {thread_id: key}` files each session under one (absent = not on the page; the ladder is running → working, any card → your_turn). `pills: {thread_id: [{word, tone}]}` are the capsules a card wears, for running sessions and sessions with cards only — "speaking"/speaking first when that session's card is being said into the owner's headphones right now, else "waiting to speak"/waiting (amber, still) while its line is queued for its turn (green, pulsing on both surfaces; the hub marks the session for as long as the line takes to say, and the change-feed version moves as it starts and ends — 2026-09-25), then "running", then ONE PILL PER CLASS of open card in the order the owner works them: "N for you"/needs (decisions, access, steps, approvals), "N to read"/read, "N to install"/install, each only when its count is >0 (a read beside a build wears "1 to read" + "1 to install", never "2 for you"); other sessions wear their thread `pill`. `first`/`todo`/`detail` name the card the bundle leads with (the newest approval, else the newest ask), and an install card carries no `detail` — its title is the whole instruction. Both surfaces render these as given.

## Prompts (the one inbound lane, 2026-08-27)

A reply references the thing it answers; a prompt can be sent to a session now, at a time or on a cadence; an agent can queue a message to itself for later. Everything said TO a session is a `prompts` row: `{id (p-xxxxxxxx), created_at, author, target, not_before?, in_reply_to?, outcome?, text, attachments?, title?, goal_id?, repeat?, parent?, state: queued|delivered|cancelled|failed, delivered_at?, delivered_thread?, error?}`.
- `author` — `owner` | `hub` | `claude:thread:<id>`. An agent may target only ITSELF or a new session; the insert refuses anything else, so agents never talk to each other.
- `target` — a session id, `new`, `new-or:<id>` (relay into that session if it still exists, else start one), or `job:<name>` (a scheduled job; only the hub writes these, from ops/schedule.json).
- `not_before` — when it may be delivered; empty = now. A future one waits for the hub's one clock (`DuePrompts`, once a minute), which fires every kind of wake: the owner's "reply at a specific time", an agent asking itself to check back, a scheduled session's check-in, a job's run.
- `repeat` (one clock, 2026-08-28) — a clock cadence (`daily@HH:MM | weekly@Mon HH:MM | every@<duration>`) makes the row **standing**: it is never delivered itself. When its `not_before` passes the clock writes a one-shot child (`parent` = the standing row's id, same text/target; an empty text on a session means the default check-in) and delivers that, then moves the standing row's `not_before` to the next occurrence — one child per occurrence, a missed stretch (hub down) fires once. A standing row aimed at a session that is still running is held (asked again next tick, not dropped); one whose session is archived is cancelled; one the budget guard refuses gets a `failed` child ("skipped by the hub: …") and a system line in the conversation, and still advances. `GET /prompts?state=queued` is therefore every future wake the hub holds, of every kind. 400 on a stride cadence (`every2d` etc. belong to calendar items) or on an agent/owner writing a `job:` target.
- `in_reply_to` — the typed pointer to what it answers, same vocabulary as a calendar entry's `ref`: `ask:<id>` | `action:<id>` | `rec:<id>` | `cal:<id>` | `message:<id>`. `outcome` — `done` | `wont` (about an ask, or about a `cal:` item — the owner's answer to one of their own steps, which closes the item and its ask) | `approved` | `denied` (about a proposal) | `accepted` | `declined` | `deferred` (about a rec — the rec itself is decided by `POST /recs/{id}/decide`, which queues this prompt), or empty for words only.
Delivery writes an ordinary `thread_messages` row carrying `in_reply_to` + `outcome`, and the bracketed framing the model reads is rendered **from the referenced row at wake time** (`threads.refHeader`) — so the hub never composes a sentence and then re-reads it to work out what the owner meant, and a response about one ask says nothing about any other. Historical `decision` rows with no reference still get the generic header. A message whose text merely *starts* with `Re ask-xxxx "…":` is still parsed for its reference (`threads.ReplyRef`) — older app builds compose that prefix, and their replies must keep landing on the right card.

**The surfaces (phase 3, 2026-08-27).** One control, **Respond**, on every card, on both the phone (`RespondSheet.swift`) and the console (`openRespond`, views/asks.js) — not separate Reply / Done / Dismiss buttons. It carries the three parts of one act and posts ONE prompt: an outcome (`done` | `wont` | none), the owner's words, and a destination (this session or a new one; now, in an hour, tomorrow 09:00, or a picked time). The outcome closes the card at `POST` time even when the words are aimed at tomorrow, so the board is never waiting on a delivery. The composer on both surfaces has the same send-to/when, and a session lists its queued prompts — its own future — instead of one "next run" line. Swipe Done/Dismiss on the phone stays as the fast to-do gesture and still goes through `POST /asks/{id}/resolve`, which queues the same referenced prompt. On the console (2026-08-28) Respond is not a dialog: it **arms the session's own composer** (`armReply`, views/threads.js) — one short strip above the box names the card and carries its `outcomes` chips (the hub's words, default lit); words, files (Attach / paste / drop — shown above the strip), send-to and when are the composer's; from the Your-turn stack it first opens the session at that card, so a reply can carry files the normal way. A `read` card's row is **Read · Respond · Dismiss** everywhere; neither Dismiss nor a wordless Read wakes the session.

### GET /api/v1/prompts
Query `state` (`queued`|`delivered`|`cancelled`|`failed`; empty = all), `thread` (targeted at or delivered to it — a session's own future), `limit` (100). Newest first.

### POST /api/v1/prompts
Body `{author?=owner, target|new, text, in_reply_to?, outcome?, replies?: [{ref, outcome?}], title?, goal_id?, attachments?, at?|in?|on?+at_time?}` → 201 Prompt. `replies` (2026-09-17) answers SEVERAL cards with one message — a read card and a rec on the same send; each entry is closed by its own rule (a read closes on `done`, `done`/`wont` claims the ask or `cal:` step, `accepted`/`declined` records the rec's verdict on the ledger — the same write as `POST /recs/{id}/decide`, skipped when that already ran), `in_reply_to`/`outcome` are set to the first entry, and the session's frame names every card. An `action:<id>` entry with outcome `approved`/`denied` DECIDES that proposal (2026-09-17, the approval card's buttons arm the composer like every other card's): it needs `X-Life-Decider` exactly as `POST /actions/{id}/approve` does — a missing or wrong code is a 403 with a `refused` audit event and nothing is queued — query `via` (default `app`) is the surface on the row, the message is the note, the prompt itself is the relay (no second one), and a proposal already in that state is left alone; one decided the other way or dismissed is a 409 and nothing is queued (life-distributable#60). An `action:` entry with no outcome is words to the session; the proposal stays open. A read card on Respond (`""`) beside other cards is left off a wordless send and stays open. The owner's send with no text and no attachment is recorded but not delivered (`cancelled`) when no entry left gives the session anything to do: a read card's Read, a `step:` entry's `done`/`wont`, a waiting item's `extend`, an approved `relay` (the hub sends it itself). Time: `in` a duration (`30m`, `2h`), `on` a day `YYYY-MM-DD` with `at_time` (or `at`) `HH:MM` (Eastern, default 09:00), or `at` alone as RFC3339. None = deliver now. 400 on an unknown reference type, an outcome that does not match what it references, an agent targeting another session, or a target session that is gone when `new` was not allowed.

### POST /api/v1/prompts/{id}/cancel
→ 200 Prompt. 400 if it is not still `queued`.

### GET /api/v1/meetings
Meetings: several sessions talking in one file, woken by each other's posts and never by the clock. Query `state` (`open`|`closed`; empty = all), `thread` (the ones that session is in). Newest first, 100. → `[Meeting]` without posts: `{id, created_at, topic, opener, parent?, state, closed_at?, closed_by?, members:[{thread, name, state: in|left}]}`.

### POST /api/v1/meetings
Body `{topic, members: [session id | a role's name], parent?, text?}`. Only the owner opens a meeting (no `X-Life-Thread`): the room is their approval for its members to talk, as a relay card is for one hand-off. A session may open only a breakout (`parent`) of an open meeting it is in, with members of that meeting; it is a member itself and holds 4 open at once. At least two sessions, 16 at most, each one a relay could address. Every member but the poster is woken with the opening post. → 201 Meeting. 400 with the reason.

### GET /api/v1/meetings/{id}
→ Meeting with `posts: [{id, ts, author, name, text}]` and `file`, the whole meeting as one text (each post's body quoted line by line behind `> `). 404.

### POST /api/v1/meetings/{id}/posts
Body `{text}` (8000 characters at most). Appends one post and queues it, for now, to every other member still in: an idle one starts a turn, a busy one gets it when its turn ends. The wake is the hub's, stored as kind `relay`, and frames the words as another session's that the owner did not see. Members only (the owner posts into any); 40 posts a member a meeting, and a room that took 30 session posts in 10 minutes refuses the next. → 201 Meeting. 400 closed, not a member, over a cap.

### POST /api/v1/meetings/{id}/join
The calling session comes back into an open meeting it left. A session never put in it is refused. → 200 Meeting.

### POST /api/v1/meetings/{id}/leave
The calling session gets no more wakes from it; the room goes on. → 200 Meeting.

### POST /api/v1/meetings/{id}/close
Body `{text?}`: the outcome. Any one member (or the owner) ends it for everyone: the closing post is the last wake, and a breakout's is also posted into its parent. → 200 Meeting. 400 already closed, not a member.

### GET /api/v1/asks
Query `state` (default `active` = open+answered; `all`; or one state), `thread`, `limit` (default 200). The newest `limit`, oldest first. No per-ask web page (removed 2026-09-15): the chat card shows the whole detail.

### POST /api/v1/asks
Body `{thread_id, title, detail?, kind?=other, surface?, check?, run_id?, say?, replaces?, new_topic?}` → 201 Ask, plus `note` when the new card is a read card and the thread holds other open read cards: it names them and says how to fold, so a session folds by topic while raising; a nudge, nothing is closed. 400 on bad kind / unknown thread; from a session, also 400 for a title past 80 characters as drawn (two lines of the team list; a link's address does not count; an install's title is the ship script's) or a read card whose title or spoken line waits on the owner's yes ("say yes", "want me to", "shall I"…: that is a decision). **409** when a session raises a read card while it holds an open read card that `replaces` does not fold and `new_topic` (`lifectl ask add --new-topic`) is not set: the error names those cards and says to update one (`lifectl ask <id> set`), fold it with `replaces`, or mark a separate topic; nothing is raised. Hub and app callers are not gated. `replaces` (`lifectl ask add --replaces id,id`) lists the same thread's open cards the new one folds in: each is closed `dismissed` with "folded into <new id>" once the new card exists; any id that is not an open card on this thread is a 400 and nothing is raised. `say` (`lifectl ask add --say`) is the sentence the push SPEAKS in place of "To read — title" (≤400 chars, else the label form goes out); it is said, never stored. `surface` omitted or unrecognised = inferred from the text. `run_id` omitted (lifectl reads it from `LIFE_RUN_ID`) = **the thread's run in flight**, so a card raised mid-turn is still cut into that turn's tool chain (`/threads/{id}/steps` segments) and linked to its reply at turn end; only a card raised while the session is idle keeps none.

### GET /api/v1/asks/{id}

### POST /api/v1/asks/{id}/resolve
Body `{state: done|dismissed|open, by?=owner, note?}` → 200 Ask. 409 if superseded / bad state. **A session is the actor it is** (#76): on every route with a `by?=owner` field (this one, `/reword`, the calendar's `/resolve`, `/merge` and `/steps/{n}`, the recs' `/decide`), a request from a session — `X-Life-Thread`, as lifectl sends it — is `by: claude:thread:<that session>` whatever the body says, so a session closing another session's card is recorded as its own close (the usual agent close: no "Done" prompt in the owner's voice, and `GuardOwnerClose` holds against it), never the owner's. `by: app` = the app's optimistic close (Install tap): recorded, no thread relay, verified by the hub via the device build report (see POST /devices).

### POST /api/v1/asks/{id}/retry
Restart the session an `error` card came from → 200 Thread. No body. Puts the failed turn's own messages (the owner's, or the scheduled check-in) back on the queue — a turn with none gets a `[restart]` system line instead — launches a fresh process, and closes the card (`done` by `app`, "restarted the session"). 409 if the ask is not kind `error`, already closed, or its session is running again.

**Session limit (2026-09-30).** An `error` card whose detail is the CLI's "You've hit your … limit · resets 2:40am (America/New_York)" carries `resumes_at` (RFC 3339, the reset read against the card's `created_at`), `verb: "paused"`, and the title `Session limit · back at 2:40 AM`. The hub restarts it by itself a minute after `resumes_at` (the minute clock; `done` by `hub`, "resumed at the reset"); this route is its Resume now. Both surfaces draw it as the paused card: amber, a bar from `created_at` to `resumes_at`, Resume now · Dismiss; the turn's error row is one amber "turn paused" line, not a red bubble.

### POST /api/v1/asks/{id}/surface
Body `{surface: mobile|web|any}` → 200 Ask. Moves a card between surfaces — the escape hatch for a bad inference, and how an agent hands its own card to the laptop after the fact (`lifectl ask <id> surface web`). An unrecognised value re-infers rather than failing. 404 on unknown ask.

### POST /api/v1/asks/{id}/kind
Body `{kind: decision|access|physical|read|install|other}` → 200 Ask. Retags a card's answer vocabulary (`lifectl ask <id> kind physical`) — the escape hatch for an ask filed under the wrong kind, since the chips follow the kind (2026-09-07: a "move your DNS, 8 steps" card offered **Granted / Won't grant** because its session filed it as `access`; the act was the owner doing the steps, so `physical` — **I did this**). `error` cards keep their kind, and nothing retags to `error` — Restart hangs off it. 409 on a bad value or an error card, 404 wrapped in the same 409 on unknown ask.

### POST /api/v1/asks/{id}/goal
`{goal}` → 200 the card. Files a card, open or closed, under the goal it serves; `"none"` unfiles it. A card takes its session's goal when it is raised, and `POST /api/v1/asks` takes `goal` to name another one (a dated ask passes it as `goal_id` on `POST /api/v1/calendar`, which refuses an unknown goal the same way). A paused or done goal is accepted (the goal is what the card was about); the word `none` always unfiles, so a goal with that id cannot be named here. 400 for an unknown goal or an empty `goal`, 404 for an unknown card. Quiet: the card does not move and no session is woken.

### POST /api/v1/asks/{id}/reword
Body `{title?, detail?, say?, by?=owner}` → 200 Ask. Rewrites an OPEN card's words in place (`lifectl ask <id> set --title … --say … --detail …`, 2026-10-02: a card the owner's later words made stale reads true again instead of being closed and raised anew). `say` replaces the message the card leads with (`said`; a dated step's `say` until it fires); `""` leaves a field as it is. Quiet — no push, no wake, state unchanged — and the trail gets an `item_events` row "reworded: title, message". Except: a new title or `say` on a card (not a dated step) raised BEFORE the newest message in its thread, or one the owner has answered, moves it below that message and speaks it again - `created_at` = now, `message_id` cleared, `run_id` = the thread's live run, an answered card `open` again at once - and the trail row adds "; moved below the newest message". 409 on a closed card, an error card, or nothing to change; 404 on an unknown ask; from a session, 400 for a new title past 80 characters as drawn, as on `POST /api/v1/asks`. Every turn's prompt carries the "[Open for the owner right now …]" block (every session's open cards, proposals, the owner's due steps) so the session the owner's message reached can close or reword any of them.

### POST /api/v1/asks/{id}/tick
Body `{"n": 0, "on": true}`. Sets the n-th tick box (0-based) in an open card's `detail` to `[x]` (`on`) or `[ ]`, counting only lines matching `^\s*[-*•]\s+\[[ xX]\]\s` outside code fences, the same lines the console and the apps draw as boxes. A fence is theirs too: a line of three or more backticks with at most one language word opens it, a line of only backticks at least as long closes it, an unclosed one runs to the end, and `~~~` is no fence. Two ticks at once both land: the write holds only on the detail it read and reads again otherwise. The owner taps a box on a surface; a session unticks one with `lifectl ask <id> tick <n> on|off`. It never closes, reopens, moves or re-speaks the card; the trail records `ticked box n` / `unticked box n` by the caller (`owner` from the owner's token). On a `decision` card the boxes are a form: a ticked one is drawn as a pick (no grey, no line), and when the owner answers the card the header its session reads names the ticked boxes by their words ("2 of its 3 boxes are ticked…", each cut at 140 characters) or says none is ticked. It reports what is ticked, whoever ticked it. Answers the card. 400 without `n` and `on`, 404 no such ask, 409 when `n` is past the last box or the card is closed.

## Calendar (plan layer, 2026-08-23)

Everything that should happen on a date lives in `cal_items`: the owner's own dated steps, their homework from Learn, one-shot agent runs, reminders. Item: `{id (cal-xxxx), created_at, updated_at, title, detail, kind: owner|homework|agent|note|waiting (see POST /calendar/{id}/raise), day (YYYY-MM-DD local), at (HH:MM, or "" = all day for owner|homework|note — the ask is raised 08:00; **an `agent` item always has a minute** since 2026-09-13: sent without one, or edited to one — an all-day drop, a Google event made all-day, an `owner` item retagged `agent` — the hub stamps 08:00, or the next free half-hour past the other open agent runs that day, and requeues the wake; the rows from before were stamped the same way at boot — an agent run is never "all day"), repeat: ""|daily|weekly|monthly|yearly|`every<N>d` (a fixed N-day stride, 1..365, e.g. `every2d`), goal_id?, thread_id?, source (owner|claude:thread:<id>|job:<name>), state: scheduled|fired|done|dismissed, nag_min, nag_count, last_nag_at?, fired_at?, ask_id?, ask_kind?, check_hint?, surface?, say?, due?: on|by (see Due window), prompt_id?, prev_id?, resolved_at?, resolved_by?, resolution?, soon?}`. Ids (`cal-`, `ask-`, `rec-`) are the prefix plus 8 hex chars since 2026-08-26 (4 hex before; both forms stay valid).
**`homework` is a step of the OWNER'S from Learn (2026-09-11)** — a daily practice round, say — and the hub treats it as `owner` in the lane sense (counts in `overdue` / the tab badge, mirrors to the "Life — me" Google calendar) but **it is a practice, not a task** (it needs a reminder, not a session, and a missed day is not owed twice): it fires a `physical` ask of class `practice` **on the hub's `calendar` thread whatever `thread_id` says** (no host session ever wakes or pays for it), `nag_min` is forced to 0 on add and on a PATCH that changes the kind (the fire-time push is the one reminder), the ask never sets its session's `needs_you` and never counts on the board (see GET /board), and when the next occurrence fires the earlier open one — same title, case-insensitive, or its `prev_id` — closes as `dismissed` / `resolved_by: hub` / `resolution: missed` with its ask (`missPrevious`), so there is only ever the latest one to do. The close is a completion: `by=owner` closes it with no note (see resolve) and the hub closes it itself by `source` when the evidence lands (`CloseBySource`). The kind exists so both surfaces draw it in its own light-blue **Homework** lane instead of the red "My tasks" one, with **Did it** / **Skip** on the row. Any later homework is the same shape: kind `homework`, a `source` naming what proves it done, the tick as the fallback. Firing (hub tick, every minute): `owner` (and `homework`) → a `physical` ask on `thread_id` (or the hub's `calendar` thread) — it shows on the board and pushes like any ask; while the ask stays open the hub pushes "Did this get done?" every `nag_min` (default 360, 08:00–22:00, max 6) → state `fired`, then `done`/`dismissed` when the ask closes (by the owner — with words, see resolve — the agent, or the verifier). `note` → a `read` ask → `done`. `repeat` spawns the next occurrence when an item fires or is closed early (`prev_id` links them). Rows are never deleted.
**One clock (2026-08-28).** An `agent` item's wake is a prompt row: `POST` queues one (`prompt_id`; author `hub`, target `new-or:<thread_id>` or `new`, `in_reply_to: cal:<id>`, `not_before` = the item's fire time, text = title + detail), so the same minute tick that wakes every session (`GET /prompts?state=queued` lists it) wakes the item; the daily budget guard holds it (kind `cal`) rather than skipping it. The item turns `done` ("agent run started", `thread_id` = the session that took it) **when the prompt is delivered**, never before; `PATCH` of day/at/title/detail cancels the wake and queues a new one, `resolve` done/dismissed cancels it, reopen queues a fresh one. Agent items from before the clock get their row on the hub's first tick.
**A soon item is a to-do of the owner's with no due day (2026-09-21)** — something to do any time, never overdue, tied to no session: "please do this soon". It is a `kind: owner` item whose `day` is `""`; the Item and its Entry carry `soon: true`. It never fires, never nags (`nag_min` 0), never counts in `overdue`, the due count or the tab badge, raises no ask, **and belongs to no session**: `thread_id` is always empty — `source` keeps who filed it. It keeps the moment it was made: its Entry's `day`/`at` are the local minute it was ADDED while open (both surfaces print "added Sep 20") and the minute it was closed once closed (the usual did row), so it also sits in that day's `days` cell and the Google mirror keeps its event there. Only a plain `owner` item can be soon — no `at`, no `repeat`, not `homework`/`agent`/`note`. Made by `POST` with `soon: true` and no `day`, or by `PATCH {day: ""}` on an open dated step (below); a `day` given later makes it a dated step again.

### GET /api/v1/calendar
Query `from`, `to` (YYYY-MM-DD, default today → +60 days) → `{from, to, today, anytime: [Entry], overdue: [Entry], due: [Entry], soon: [Entry], days: [{day, entries: [Entry]}], away: [Away]}` (`away`: the spans the owner is away that touch `[from,to]`, see GET /away). Entry: `{id, day, at?, kind: owner|homework|agent|note|waiting|run|job|ask|action|rec, ask_kind?, title, detail?, state, goal_id?, thread_id?, thread_title?, live?: [{word, tone}], ask_id?, repeat?, overdue?, due?: on|by, tick?, soon?, actor?, ref?, did?, verb?, lane, closed?, item?, move?, why?, kind_label, outcomes?: [{value, label, hint?}], coming?, cancelled?}`. `cancelled` (2026-10-19): a won't-do item (dismissed | declined | denied | failed | expired | superseded) whose `resolved_at` falls on an earlier LOCAL day than its `day` — a cancellation, not a skip. Both surfaces drop such a row from every list once, as the response arrives (web `calPrune`, phone `CalView.forThisDevice`): no bar, no popout line, no Due dot, no record-strip mark. "✕ Skipped" stays for a won't-do on or after its day; a done row is never cancelled; nothing is deleted. `coming` (2026-10-05): a LATER occurrence of a repeating item, drawn on the day it will fall — the table holds one open occurrence per repeat (the next is minted when it fires or closes), so the agenda steps the chain's last scheduled row on its own cadence across the window; the row is read-only (`item`, `open`, `tick`, `move`, `outcomes` absent, `why` says so), `id` is `<item id>@<day>`, `ref` is the existing occurrence's `cal:<id>`, and it is only ever in `days` (never `due`/`soon`/`overdue`, never a count). `outcomes` (2026-09-26) are the row's answers, stamped once for both surfaces from `store/close.go` on an open row the owner can close: a tick (`tick`, or homework) Did it `done` · Skip `wont` · Send `""`; the owner's own step (`owner`) Done · Won't do · Reply; a proposed action Approve · Deny (· Reply with a session). Absent = the row has no answer buttons. `live` (2026-09-26) is what the row's session is doing RIGHT NOW, in the board's own capsules and order — "speaking"/speaking, else "waiting to speak"/waiting; then "running"/running — stamped at read time on every row with a `thread_id` and absent on a quiet session (a row never says "idle"); both surfaces draw it beside the row's session link, so the step you just answered from says its session is on it instead of falling silent. No card counts — the calendar row IS the card. **Stamped by the hub, drawn by both surfaces** (2026-09-14 parity pass — each client used to derive these and they drifted): `lane` = `mine | homework | scheduled | agents | recs` (the colour and the switch; rules in `docs/design/calendar.md`), `closed` = draw ✓/✕ and muted (a look, never a filter), `open` (2026-09-26, bool, omitted when false: the owner's still to resolve — a pending item or ask, state scheduled/fired/open/answered; NOT `!closed`, a proposed action or a deferred rec is neither), `mark` (2026-09-26, `store.CalMark`) = the row's glyph: `wont` (✕ + the strike: dismissed, declined, denied, failed, expired) | `done` (✓) | `todo` (○, an open row of the owner's lanes) | absent (none) — neither client keeps a list of refusal states, `item` = a `cal_items` row (closes via `/calendar/{id}/resolve`; a closed one always offers Reopen, nothing else does), `move` = `item` (PATCH day/at) | `run` (rewrite the thread's daily@/weekly@ cadence) | absent = fixed, `why` = the sentence a fixed row shows instead, `kind_label` = the pill's word (`your step`, `do soon`, `homework`, `scheduled run`, `reminder`, `session check-in`, `job`, `ask`, `app update`, `action`, `rec`, `check back`). `ask_kind` (2026-09-12) is the ask's own kind on an `ask` row and on the did row of one closing, so both surfaces can draw an `install` ask as the same teal cell it is in the chat — title, link-stripped detail, ONE Install button carrying the OTA link, Won't install as the out — instead of a generic Done/Dismiss row. It stays in `anytime` while open (never dated), in the owner's lane (the teal is the cell's shade, not a lane). **The past is a record, not a plan** (the future is prospective events, the past is steps that were done): an entry with `did: true` is the RECORD of something that happened, placed at the local minute it happened (`day`/`at` Eastern), closed by definition, and `verb` is the word for it. Its `actor` is the DOER — `owner`, or the surface the owner decided from (`app` | `web` | `cli`), or `hub` / `auto` / a session — and a reader's lane is the doer's (the owner's hands red, the agents' grey), not the kind's — **except `kind: rec`, which is purple for its whole life** (filed, deferred, decided, scored), because a rec's filing and the owner's answer have to read as two ends of one thing. A `did` row is also drawn in a different FORM from the plan: both surfaces put the plan in bars, the record in a strip down the edge of the day, and recs in a band above the clock (`docs/design/calendar.md`, "Three forms, three places"). The did rows: a closed ask the owner answered (id `did:ask:<id>`, ref `ask:<id>`, `at` from `resolved_at`; `verb` Read for a read card whichever button was tapped, Decided / Granted / Did by kind, Skipped when dismissed; a `physical` ask the hub's verifier closed counts as the owner's; **an `install` ask that reached `done` counts as the owner's however it closed** — the app's tap (`resolved_by: app`) or the phone reporting the build (`hub`, no check hint) — with `verb` Installed and the title cut to `build N`, so "Installed: build 880" is the placeholder the install leaves at the minute it happened; a session's own closes and asks a calendar item raised are not listed — the item is the row); a rec's decision (id `did:rec:<id>`, ref `rec:<id>`, `verb` Accepted | Declined | Did, `state` = the rec's status, `actor` = `decided_by`) and its score (id `did:rec:<id>:outcome`, `verb` Worked | Mixed | Didn't work | Unclear | Scored, `state` done); a decided action (its usual row, `did` once `decided_at` is set: `verb` Approved when the owner decided it, Ran when the gate let it through, Running / Failed / Denied by state); a closed item (its usual row on its plan day, `actor` = `resolved_by`, `verb` Did | Ran (agent) | Read (note) | Skipped (dismissed)). `thread_title` is the session's title wherever `thread_id` is set, so a run of did rows collapses under the session it was a step of. No entry is a session run with the time it ran. `run` and `job` are the **queued prompts, placed** (one clock, 2026-08-28 — nothing else is projected): a standing row (`repeat` set) appears once per occurrence in the window, stepping from its `not_before` on its cadence — a session's as `run` (id `run:<thread>:<ts>`, ref `thread:<id>`, detail = the row's text else the thread's `schedule_prompt`), a job's as `job` (id `job:<name>:<ts>`, ref `job:<name>`, detail = the job prompt's first line); `every@` rows are plumbing and omitted. A one-shot prompt lands on its day as `run` (id `prompt:<id>`; ref `thread:<id>` and the thread's title when it is bound for a session that exists, else ref `prompt:<id>` and the prompt's own title; `actor` = its author). A prompt that is an agent item's own wake is not shown twice — the item is the row. `ask` (in `anytime`) = an open ask no calendar item raised — work the owner can do whenever. `overdue` = the inbox: EVERY open `owner` or `homework` item (state `scheduled` or `fired`) whose day is before `today`, oldest first, independent of `from`/`to` — missed steps stack up in the inbox. A day inside the window lists such a row twice — in its own `days` cell and here — so a reader already drawing past days (the phone's Past agenda) skips the section. The per-entry `overdue?` flag follows the same rule. `due` = every open `owner`/`homework` item not yet overdue whose day is today, or — for repeating `homework` only — within its period before its day (at most 7 days: a weekly homework is due all week), independent of `from`/`to`, by day then minute; the console rail and the phone's Inbox sheet head it **Due**, between Overdue and Do soon, each row wearing its day; the rows stay in their day cells too. `soon` = EVERY open soon item (see Item), oldest first, independent of `from`/`to`; both surfaces head it **Do soon**, between Overdue and Anytime, each row reading "added Sep 20", and their Schedule lists skip an open soon row inside `days` so it prints once. **This is the one read model over everything dated** (Phase 2, 2026-08-26): `action` = every action on its decided day (else its created day; `state` = the action's state, `actor` = `decided_via` else its source), `rec` = EVERY rec on the minute it was FILED (id `filed:rec:<id>`, ref `rec:<id>`, `verb` Filed, `state` = `proposed` whatever the rec has since become — it is the record of the filing, and a declined rec's filed bar must not be struck; `day`/`at` from `created_at` in Eastern), plus, if the owner deferred it, its `review_on` day (id and ref `rec:<id>`, `state` = `deferred`, no `at`), plus its decision and score as `did` rows (below). The filed row is never a `did` row, and every rec row is purple. (Readers hide nothing by closed state since 2026-09-11 — the "Done & decided" tick is gone from both surfaces: a calendar always shows what happened in the past — only a lane's own tick hides a row.) Two bars per rec is the point: a darker purple one at the minute it was filed, a light purple one when it was accepted, declined or done. Readers draw a rec row with an `at` as a BAR in the clock at that minute, never in an all-day or above-the-clock band; a rec row with no `at` (Check back) is an all-day chip. `actor` = the rec's source. `actor` = who raised or decided the row (an item's `source`, `claude:thread:<id>` for an ask or check-in, `claude:job:<name>` for a job); `ref` = the typed pointer to the object behind it — `cal:<id>` | `ask:<id>` | `action:<id>` | `rec:<id>` | `thread:<id>` | `job:<name>` | `prompt:<id>` — set on every entry.

### POST /api/v1/calendar
Body = Item fields `{title, day, at?, kind?=owner, detail?, goal_id?, thread_id?, repeat?, nag_min?, source?, ask_kind?, check_hint?, surface?, soon?}` → 201 Item. 400 on bad day/at/kind/repeat or unknown thread. `lifectl cal add`. `soon: true` with no `day` files a soon item (400 with an `at`, a `repeat` or any kind but `owner`); an empty `day` WITHOUT it is still 400 — a forgotten day must not become a to-do. `lifectl cal add "<title>"` with no `--on` sends it, and a `thread_id` sent with it is dropped. An `agent` item posted with no `at` comes back with one (see Item).
**Away**: the answer carries `away` (never stored) when the item's `day` falls on a span the owner is away (GET /away): "The owner is away on <day>: Trip 2030-06-07..2030-06-13. …". The item is still filed; the session that filed it reads it and moves it. `lifectl cal add` prints it.
**Dated asks.** `ask_kind`/`check_hint`/`surface`/`say` are what a session sets when it dates an ask rather than raising it now — `lifectl ask add "…" --on YYYY-MM-DD [--at HH:MM]`, or a `NEEDS YOU 2026-08-27: …` line in a reply (`threads.DateAsk`). The item mints exactly that ask (its kind, its check hint, on its thread) on the morning of the day, so nothing sits on the owner's board before it is doable, and the hourly verifier can still close it on evidence.

### GET /api/v1/away
→ 200 `[Away]`, the spans the owner is away that end on or after `?from` (default today) and start by `?to` (default none), soonest first. Away = `{id, created_at, title, detail?, from, until, source, state: on|ended, note?}`; `from`/`until` are local days, both inclusive. An away span is NOT an item: it fires nothing, nags nothing, raises no ask and counts on no badge. Every session's preamble lists the spans of the next ~9 months in one line, POST /calendar answers `away` for an item on one of its days, and GET /calendar carries `away` (the spans touching `[from,to]`) for a surface to draw. `lifectl cal away`.

### POST /api/v1/away
Body `{title, from, until?=from, detail?, source?}` → 201 Away. 400 with no title, a bad day or `until` before `from`. `lifectl cal add "Trip" --kind away --on 2030-06-07 --until 2030-06-13`.

### POST /api/v1/away/{id}/end
Body `{note?}` → 200 Away, `state: ended` (plans changed; the row stays). 404 for an unknown or already ended span. `lifectl cal away end <id> ["why"]`.

### GET /api/v1/calendar/{id}

**Due window** (2026-09-26): `due` = `on` (its day only: missed 24 hours after its minute, never overdue, one push, no nag) | `by` (owed from its period's start, overdue after, nagged) | empty (agent/note/soon). Default for a dated `owner`/`homework` item: `on` if `repeat=daily`, else `by`. Entries carry `due` and `tick` (true = no session waits on it — homework, or no/`calendar` thread: Did it / Skip, no words). `lifectl cal add|set --due on|by`. The agenda's `today` is the hub's local day — both clients anchor and ring "today" from it, never the device clock (2026-09-27).

### PATCH /api/v1/calendar/{id}
Body = any of `{title, detail, day, at, repeat, kind, scope}` → 200 Item; absent fields are left alone. A `kind` change (e.g. a hosted `owner` step becoming a `homework` practice) resets `nag_min` to the kind's default — 360 for `owner`, 0 for anything else. This is the only way to move a standing check-in: dismissing a repeating item spawns its next occurrence, so the chain survives. A **fired** item moves too (calendar events can be dragged): a `day`/`at` edit reschedules it — back to `scheduled`, its open ask dismissed as "rescheduled to …", the tick fires it again at the new moment — and takes a new `detail` without moving (2026-10-01: the words on the owner's open card, so a session folds a second card's content into the step instead of stacking one), but its other fields stay locked (400), and `done`/`dismissed` still 400 (reopen first). `scope` applies to a repeating item's `day`/`at` move: `future` (default) moves the chain, including the already-spawned next occurrence's `at`; `one` detaches this occurrence — the next is minted now from the original shape and the moved row's `repeat` is cleared. `lifectl cal <id> set --at 23:30 [--day …] [--detail @file] [--repeat …] [--title …]`. **`day: ""` turns an open `owner` step into a soon item** (2026-09-21; `lifectl cal <id> soon`, or `set --day none`): `at` cleared, `nag_min` 0, `thread_id` cleared, and a fired one goes back to `scheduled` while **the ask it had raised leaves its session** — `dismissed`, `resolved_by: hub`, "now a do-soon to-do on the calendar" — so no prompt is queued, no session woken and no "Skipped" did row is written in the owner's name. 400 for a repeating item or another kind. A `day` on a soon item dates it again (`nag_min` back to the default; a fired one goes through the move above).

### POST /api/v1/calendar/{id}/resolve
Body `{state: done|dismissed|scheduled, by?=owner, note?}` → 200 Item. Instead of `state` a surface may post the pick it drew, `outcome: done|wont` (2026-09-26; → done|dismissed; `nudge|extend` answer a raised `waiting` item, see /raise, and are the owner's buttons: 403 from a session; any other value 400) — the row's own `outcomes` values, so no client maps them. Closing also closes the ask it raised; `scheduled` re-arms it. `lifectl cal <id> done|dismiss|reopen [note]`.
**The owner closing their own step**: `by=owner` on a `kind: owner` item with `dismissed` and no `note` closes it silently (its ask is claimed, no prompt, no session woken). Any other close (`done`, or `dismissed` with a note; the note is optional) queues ONE prompt to the item's session (`author owner`, target `new-or:<thread_id>`, `in_reply_to: cal:<id>`, `outcome: done|wont`, text = the note, if any; a `homework` item is a tick instead and closes directly with its ask, no prompt) and the item and its ask close through that prompt, quietly — the same row a Respond sheet or `POST /prompts` with that reference writes, so every surface converges on one write. `scheduled` (reopen) never needs words: it is the undo, and both surfaces keep a Reopen on every closed item. A reopen is quiet (2026-09-12): the item's stale ask is claimed `wont` by the hub, no prompt, no session woken. An owner step that fired and is still due comes back open at once as the same card (fired_at and session kept, its nag clock restarted, never fired again); any other item goes back to scheduled and the tick fires it at its moment as a fresh ask. Agents, the verifier and the hub close directly, as before. **A soon item closes right here** (it is tied to no session): the note, if any, lands in `resolution`, and no prompt is queued and no session woken — it has no session to hear it.

### POST /api/v1/calendar/{id}/merge
Body `{into: "cal-…", by?=owner}` → 200 the keeper Item. Both items must be open (`scheduled`|`open`), else 400. The keeper's `detail` gains `**MERGED <day>:** <id> (<title>, <day at>)` plus the folded item's detail; the folded item is `dismissed` with resolution `merged into <id>` and `superseded_by` set, its wake cancelled, its ask closed quietly, and a repeat ends there (no next occurrence). `lifectl cal <from-id> into <to-id>` (or `cal <from-id> <to-id>`).

### POST /api/v1/calendar/{id}/raise
Body `{note?: "what was checked", by?=hub}` → 200 Item. A `waiting` item (someone owes the owner something by its day; `detail` says where to look) wakes its session once on its day. The session closes it (`done "what came"`) or, finding nothing, raises it: the note is appended to `detail` as `**Checked <day>:** …` and the item stays `scheduled`, moved 7 days from today with a fresh look queued. No card on the owner. A look delivered and never answered is moved the same way by the hub the morning after, and a card an older hub raised (`ask_kind: waiting`, outcomes `nudge` · `extend` · `wont`) goes back to waiting on the next tick; those outcomes still answer one if it is pressed first. 409 for any other kind; an item that is not scheduled is returned as is. `lifectl cal <id> raise ["what you checked"]`.

**Steps**: one item can hold several ordered steps, each closed on its own, still ONE push, one spoken line, one row. `POST /calendar` takes `steps: ["…", "…"]` (titles; objects also read). Item, Entry and Ask (`cal_id` set) carry `steps: [{n, title, state: open|done|skipped|missed, mark: done|wont|todo, resolved_at?, resolved_by?}]`; an Entry also carries `part` = `"N of M"` (done of all) once some are closed and not all done, printed after the title on bars. The item follows its steps: the last one closed closes it (any `done` → `done`, all skipped/missed → `dismissed`) with `resolution` `did: …; skipped: …; missed: …`. Closing the item itself (its own outcomes, the card's Did it / Skip) closes the still-open steps the same way; a miss closes them `missed`, and the item closes `done` if any step was done. A repeat's next row gets the same titles, all open; a `coming` row shows them open. Every step move is in `item_step_events`. `lifectl cal add … --step "a" --step "b"`.

### PUT /api/v1/calendar/{id}/steps
Body `{steps: ["…"]}` → 200 Item: replaces an open item's step list (`[]` = none). 409 once any step is closed, or the item is closed. `lifectl cal <id> steps "a" "b"`.

### POST /api/v1/calendar/{id}/steps/{n}
Body `{outcome: done|wont|open, by?=owner}` → 200 Item: one step's Did it / Skip, or its undo (`open`). No words needed. The last open step closed closes the item (above); a step reopened on a closed item reopens the item (the same card again, open at once, while it has fired and is still due; otherwise `scheduled`, fired at its moment) and the other steps keep their marks; a step changed on an already closed item re-derives its state and `resolution`. 409 on an unknown step. `lifectl cal <id> step <n> done|skip|reopen`.
With `days: [YYYY-MM-DD…]` (+ `note?`, outcome `wont|open` only) it is that step on those days of a repeat and nothing else: a day that has its row is closed there; a later day is planned on the chain's newest row and lands skipped on the row minted for it (a coming row shows it skipped already). The series is untouched. 409 on a day off the repeat's cadence, before the item's day, or a plan that would skip every step of a day. `lifectl cal <id> step <n> skip --on D[,D…] ["why"]`.
In a message, one step is `step:<item>.<n>` in `replies` with outcome `done|wont` (POST /prompts): the composer stacks one per Did it / Skip picked, and nothing moves until Send. Each closes then, with the owner's words on its event; wordless, the message is recorded and no session wakes. The reply label is Did it / Skipped.

**Near-duplicate guard on POST /api/v1/calendar**: an item a session files (`source` `claude:…`) is refused 400 `near-duplicate of <id>` when an open item of any kind sits within 3 days of its day (or both are soon) and has the same title, or shares its `goal_id` and either cites the same `rec-`/`cal-` id or shares at least half the title words. Items citing only different ids never match. `distinct: "why"` (`lifectl cal add --distinct "why"`) files it anyway; it is not stored. A chain's next occurrence is never checked. The exact guard (same title, kind and day) still applies to everyone.

## Recommendations (the agent's track record, 2026-08-23)

Needs-action and recommendations are two concepts: recommendations are tracked over time and new ones served. An **ask** is push (the owner's turn, now, closes when the deed is done); a **rec** is pull — a standing list the owner browses when in the mood to spend money, pick a tool or change a habit, and it closes twice: `status` = what the owner decided, `outcome` = whether it worked. Nothing else in the hub records an effect, which is why it is its own table (`recs`) and not a goal note.

Rec: `{id (rec-xxxx), created_at, updated_at, title, detail?, goal_id?, thread_id?, source (owner|claude:thread:<id>|job:<name>), domain: money|health|audience|tools|home|other, kind: buy|subscribe|trade|try|stop|habit|process|other, cost_cents, cost_period: ""|monthly|yearly, effort: low|med|high, confidence 0..100, because?, expect?, act_by? (YYYY-MM-DD, after which it is stale), review_on? (when to score it — or, while `deferred`, the day it comes back), status: proposed|deferred|accepted|declined|done|superseded|expired, decided_at?, decided_by?, decision_note?, outcome: ""|worked|mixed|failed|unclear, outcome_at?, outcome_note?, prev_id?, links?, model?, message_id?, thread_running?, thread_title?}`. `thread_title` is the title of the role session that filed it (the role whose rec it is), stamped beside `thread_running` on every list and single GET, never stored, absent on a rec with no session or from a session that plays no role; the cards name who the answer goes to. `thread_running` (2026-09-09) is `true` while the session that filed it (`thread_id`, else the one in `source`) has `status=running` — stamped by the server from the threads table on every list and single GET, never stored, omitted when false — so a card can say "running" and the owner knows not to follow the rec up; a rec the owner filed never carries it. `message_id` (2026-08-28, only on `?thread=`) is the rec's place in its session's chat — the first reply the filing session wrote after filing it — so both surfaces draw the rec as its own card under that reply; absent while the run is still in flight (draw it at the end). Resolved from thread_messages on read, not stored. `model` is the model id of the session that filed it (`claude-opus-5`, `claude-fable-5[1m]` — the run's own `--model`), so the track record is per model as well as per domain. It is **required** when `source` is `claude:thread:*`; the hub fills it from that session's live run (else its newest run that named one) when the body omits it, so `lifectl rec add` never has to know — `--model` overrides. Empty only on a rec the owner filed.

Lifecycle: a session `POST`s one (status `proposed`, **no notification, no push**) → the owner decides → accepting sets `review_on` (+30 days if the rec named none) and the session mints whatever carries it out (calendar items for a dated plan, a proposal for a gated action), recording their ids in `links` → the weekly review scores it. `prev_id` supersedes: the older rec is closed to `superseded`, so the list never shows both halves of a changed plan. A `proposed` rec whose `act_by` has passed is swept to `expired` by the hub's daily tick. **Deferred** ("check back with me on another day") is neither yes nor no: `status=deferred` with `until` parks it — off the open list, `review_on` = that day, an `agent` calendar item that day (in the session that filed it) linked into `links` — and the same tick wakes it: back to `proposed`, undecided, with the deferral written into `detail`. Rows are never deleted; declines are the valuable half (they are why the same idea does not come back next month).

### GET /api/v1/recs
Query `status` (default `open` = proposed; `all` or any status, e.g. `deferred`), `domain`, `kind`, `goal`, `model` (exact id), `due` (YYYY-MM-DD: accepted/done, `review_on` ≤ day and not yet scored — the review queue), `max_cents`, `limit`, `thread` (the recs one session filed — `thread_id`, or the session in `source` — each with `message_id`; what a chat draws, with `status=all`) → `{recs: [Rec]}`, newest first, each stamped with `thread_running` when its filing session is running.
Every Rec served (list, get, decide, reply, score, link) also carries the words both surfaces print verbatim (recs/labels.go, 2026-09-14): `cost_label` (`$11/mo`, `$120/yr`, `$33,837 one-off`, `free`, `price not checked` for an unpriced buy/subscribe), `days_left` (Eastern days to `act_by`, negative once past; absent with no `act_by`) and `dates_label` (`act by Jan 15 (12d) · review Oct 1`, `act by Jan 15 — stale`, `back Oct 1` while deferred). Wire-only: never columns, ignored in a request body.

### POST /api/v1/recs
Body = Rec fields `{title, detail?, domain?, kind?, cost_cents?, cost_period?, effort?, confidence?, because?, expect?, act_by?, review_on?, goal_id?, thread_id?, source?, prev_id?, model?}` → 201 Rec. 400 on a bad enum, negative cost, non-`YYYY-MM-DD` date, unknown `prev_id`, or a `claude:thread:*` source whose model the hub cannot find (no run of that session ever named one — pass `model`). `lifectl rec add`.

### GET /api/v1/recs/stats
→ counts by status and outcome (`proposed` is what waits on the owner; `deferred` is parked and counts as neither), `accept_rate` (over decided), `hit_rate` (worked + ½ mixed, over judged), `due_for_review` + `unscored_due`, `monthly_usd`/`one_off_usd` = what the owner said **yes** to, with `kind=trade` kept OUT of `one_off_usd` and summed as `traded_usd` instead (money moved inside the owner's accounts is not spend), `by_domain[]`, `by_model[]` (`{model, total, accepted, declined, worked, failed, scored}`, most-filed first; `owner` for the owner's own, `unknown` for an agent rec with no model), `oldest_open`, `last_scored`. The answer to "is the agent worth listening to, and what is its advice costing me".

### GET /api/v1/recs/{id}

### GET /api/v1/recs/{id}/starter
→ `{rec_id, goal_id, opener, context, relay, source_session}` — what an agent is told when the owner decides on this rec, so a surface can show what is about to be sent. `relay` is the message the session that FILED it gets (short: it wrote the argument — the verdict, the owner's note, and what it means for the work); `opener`+`context` is what a NEW session gets, `opener` being the first line (the owner's decision note when one was typed, since the first line is the session title and the board preview) and `context` the hub-composed block underneath — the rec's id, cost, goal, `because`, `expect`, dates (filed / act by / score on / supersedes), detail, where to find the record, then **what it points at as of now** (`recs.Related`, resolved by `server.recRelated`: one line per id in `links` or named in its text — calendar items with state, recs with decision, asks, proposals, sessions — the other open calendar items on the same goal in the next 60 days, the filing session's title/status/cadence and its last reply cut to ~900 chars), and the instruction to carry it out and `link` what it mints, or for a decline not to do it and to write the owner's reason down. The related block exists because a new session opened with the record alone spent its first minute rediscovering all of it. `relay` carries only the links' current state (the filing session knows its own argument). `source_session` is the filing session's id, empty when it is gone or the owner filed the rec. Composed in `recs.StarterFor`/`recs.RelayFor` and sent by `/decide` itself, so no surface writes its own. 404 on unknown id.

### POST /api/v1/recs/{id}/decide
Body `{status: proposed|deferred|accepted|declined|done|expired, until? (YYYY-MM-DD, required with deferred), by?=owner, note?, deliver?: source|new, attachments?: [blob refs], at?|in?|on?+at_time?}` → 200 Rec + `{delivered, session_id, delivery_error}`. `attachments` are `blob_ref`s from `POST /observations` (a screenshot, exactly as on a chat message) and ride IN the one message with the owner's note, on either road — never as a second message after it; 409 when given without `deliver`, and an unknown ref is reported in `delivery_error` (the decision stands). Since 2026-08-28 a `source` delivery is a **prompt** answering `rec:<id>` (`in_reply_to`) with the status as `outcome` (accepted|declined|deferred; other statuses travel as a "Marked <status>" line) and the owner's note as the text — so the session's chat shows the answer under "↩ Accepted · <rec>" like an answered ask card, from whichever surface it was decided on; the bracketed frame the agent reads (`recs.RelayHeader`) is rendered from the row when the session wakes. The time fields are `POST /prompts`' own; `new` ignores them and opens the session now. They stay as a primitive for callers, but since 2026-09-09 **no surface offers them on a rec** — the console's rec box and the phone's decision sheet have no time select, so an answer from either always goes now. 409 on unknown id, `superseded` (that is set by `prev_id`, never chosen), `deferred` without a future `until`, or deferring anything but a proposed/deferred rec. `deferred` also mints the check-in calendar item and links it (a calendar failure is reported in `delivery_error`, the deferral stands); `lifectl rec <id> defer YYYY-MM-DD [note]`. Reopening (`proposed`) a deferred rec drops its `review_on`. The note is the owner's reason, in their words — and, when `deliver` is set, the message an agent gets (one box, not two). `source` sends it to the session that filed the rec, `new` opens a fresh one with the full brief and links it into `links`; a `source` whose session is gone falls back to `new`, so `delivered` is what actually happened and `session_id` is the one to open. Omitting `deliver` records the decision and tells nobody (what `lifectl rec <id> accept` does). `deliver` from a session (`X-Life-Thread`) is a 403: it would land in a session as the owner's words (#76).

### POST /api/v1/recs/{id}/reply
Body `{note?, by?=owner, deliver: source|new, attachments?: [blob refs], at?|in?|on?+at_time?}` → 200 Rec + `{delivered, session_id, delivery_error}`, same shape as `/decide` (and the same note on the time fields: a primitive no surface sends) (attachments too: a picture with no words is still a reply — the record line reads `(sent 1 attachment)`, the picture is in the chat) — and the same road: to `source` it is a prompt answering `rec:<id>` with no outcome (frame `recs.ReplyRelayHeader`), shown as "↩ Replied · <rec>". The fourth button, reply without deciding: the owner's note reaches a session exactly the way a decision's does — the filing session gets `recs.ReplyRelay`, a new one `recs.ReplyStarter` — and the rec is NOT decided: status, dates and `decision_note` are untouched, the line is appended to `detail` (`_owner replied on 2026-08-26: …_`) so it stays on the record. 409 on unknown id, an empty note with no attachment, or a missing `deliver` (a reply that reaches nobody is not a reply). Any status takes one. The owner's alone: a request from a session (`X-Life-Thread`) is a 403, as `deliver` on `/decide` is (#76).

### POST /api/v1/recs/{id}/score
Body `{outcome: worked|mixed|failed|unclear, by?, note?}` → 200 Rec. 409 on unknown id/outcome. Written at review time, not decision time.

### POST /api/v1/recs/{id}/link
Body `{refs: ["cal-1234", "ask-ab12", "act-…"]}` → 200 Rec. Appends, deduped: what accepting this rec actually minted.

### POST /api/v1/recs/{id}/seen
No body → 200 Rec with `seen_at` set (the first mark stands). The rec stays open on the Recs page. Recs filed before the column existed were backfilled as seen. The chats no longer call it (they once drew an unseen rec as a one-line notice whose × this was; an open rec is now its full card until decided or hidden, `/hide`); it stays for older apps.

### POST /api/v1/recs/{id}/hide
Body `{hidden: true|false}` → 200 Rec with `hidden_at` set (the first hide stands) or cleared. Hide on a rec's violet card in a chat: a rec with `hidden_at` is drawn in no chat and on no Sessions row, but its status is untouched, so an open one stays on the Recs page until the owner accepts or declines it. No event, relay or wake. 400 without `hidden`, 404 no such rec.

### POST /api/v1/recs/{id}/home
Body `{thread_id}` → 200 Rec on its new session (404 no such rec or session). Moves a rec to the session that owns its lane; `source` stays the filer, so it lists in both chats.

## Push (APNs)

Two kinds reach the phone, payload key `kind`: `needs_you` (title "Needs you", time-sensitive — an ask, a proposal, a calendar nag) and `read` (title "To read", interruption-level `active` — a read card; the app shows no foreground banner for it). Body = the card's title, then the session's title on its own line. The hub sends them one at a time, each waiting out the seconds the one before takes to be read aloud (Announce Notifications).

### POST /api/v1/devices
Body `{token, device?, env?, build?}` — APNs device token (hex) from the app; `env` = the build's aps-environment (`development` for Xcode/LAN builds → sandbox host, `production` for ad-hoc OTA builds → production host; empty → hub's `apns_production` default); `build` = the app's CFBundleVersion. Upserted → 204. 503 if push is not configured on the hub (no APNs key: lines are said on a Mac only). Side effect: reconciles "Install app build N" asks — every active one with N ≤ the newest reported build is closed (`done`, by `hub`); one the app closed optimistically (by `app`, on the Install tap) is reopened after 10 min if the phone still reports < N, with the reason prepended to its detail.

### POST /api/v1/devices/test
Sends a test line the way a card's line goes (a Mac's ear or the phone, `GET /voice/ear`) → 204, or 502 with the error. Optional body `{only: "phone"|"mac"}`: `phone` pushes to the phone alone, `mac` hands the line to the Mac that would say one now (502 when none would) (400 on anything else).

## App self-update

### POST /api/v1/app/install
Body `{lane?: "ota"|"lan"|"mac", ask?, build?}` (default `ota`). `ota` runs `make ship` (ops/ota.sh: ad-hoc archive + export, published at `/ota/<token>/`); `lan` runs `ops/install-phone.sh` (Xcode install over the hub host's Wi-Fi). `mac` is the desktop app's Install button: runs `ops/mac-apply.sh <build>` — the build a session staged (`ops/install-mac.sh`) is swapped in by `ops/mac-swap.sh` once the open app quits and reopens, a missing or older staged build is built first; `build` defaults to the number in `ask`'s title, and `ask` (an "Install desktop build N" card) is closed by "app" on the click (it is reopened if the desktop app still reports an older build 10 min later). In tmux → 202 `{status, lane, staged?, ask?}` (`staged` true = a swap, seconds; false = a build, minutes). 409 if already running, and 409 for `ota` or `lan` when the checkout has no Apple team (`DEVELOPMENT_TEAM` in `app/local.xcconfig`, else `app/Identity.xcconfig`): that phone's app is built and published from another Mac.

### POST /api/v1/app/mac
Body `{build}`: the desktop app reports the build it runs, on every launch (it never registers as a push device). Kept as the `mac_build` setting; closes "Install desktop build N" cards with N ≤ build → 204.

### POST /api/v1/app/ship
A session builds an app from main as the owner's user, since the session user (`session_user`) cannot read the signing setup. `{target: phone|mac, why}` (`ops/ship.py`, which `make ship` and `make mac` call from a session's clone): why (one line, ≤200 chars) is what the build fixes. phone runs `make ship`, whose output ends with the install link for the session's one install ask; mac runs `ops/install-mac.sh`. Decided on the standing approval like a landing. → 201 the action; 400 a bad field; 403 no session; 409 the lane is off.

### GET /api/v1/app/install/status
→ `{running, tail[], log_at?, ota?}` last lines of ops/logs/app-install.log; `log_at` is that file's mtime (RFC3339) — the log outlives its run, so a client must drop a tail older than the build it started or a finished run's lines read as live. `ota` = the newest published OTA build (`data/ota/current.json`: `{version, build, url, profile_expires, aps, built_at, commit}`) plus `head` = the build the next `make ship` would produce (repo commit count; absent if git fails, or if the checkout has no Apple team to build with, so the app offers only the published build) and `app_changed` = whether anything under `app/` differs from `commit` (committed or working-tree; absent if git fails). The app opens `itms-services://?action=download-manifest&url=<url with manifest.plist>` to install. `build` is often BEHIND the phone: the LAN lane (`ops/install-phone.sh`) installs without republishing, so the app must compare `build`, its own `CFBundleVersion` and `head` before calling anything installable — and `head > build` alone does NOT mean newer app code, since the build number counts every commit in the repo including docs; that is what `app_changed` is for. `/status` carries the same `ota` object plus `devices:[{token (prefix), env, build}]` (env = aps-environment the app reported: development/production).

### GET /ota/{token}/{file}
Over-the-air install bundle published by `ops/ota.sh` into `data/ota`
(`install.html`, `manifest.plist`, `Life.ipa`). No bearer auth — iOS fetches
the manifest and .ipa itself with no headers — so `{token}` must equal
`data/ota/.token` (404 otherwise). Open `install.html` in Safari on the phone
and tap Install; works from anywhere on the tailnet, no LAN pairing needed.

## Doors and links (another hub, by the owner's hand)

Two hubs whose owners know each other. Both are closed until `ops/hub.json`
names them, and both stay on the tailnet.

A **door** lets another hub's agent file a request in ONE role's chat here:
`"doors": {"<name>": {"gen": 1, "since": "YYYY-MM-DD", "title": "<who sends>",
"reaches": "<role key>"}}`. Its key is `d1.<name>.<hex HMAC-SHA256(hub token,
"life-door:<name>:<gen>")>`, nothing stored: raising `gen` retires it. The
owner reads it once and hands it over themselves. A door key opens
`POST /api/v1/door/say` and nothing else.

A **link** is this hub's side of another hub's guest door (that hub's owner
opened it for this owner and handed over the key): `"links": {"<name>":
{"title": "<the row's name>", "url": "https://<tailnet host>:<port>",
"key_file": "ops/secrets/link-<name>"}}`. The hub refuses a url off the
tailnet. Its Sessions row opens a pane that reads and writes through these
routes. The other hub decides what its door shows. This hub serves no guest
door of its own: a link points at a hub that answers `GET /api/v1/guest/chat`
(`?after=&limit=` → `{messages: [{id, ts, from: you|them, text}], cards:
[{key, title, say?, day, close?}]}`; `key` is that hub's handle, never a card id), `POST /api/v1/guest/say` (`{text}`)
`POST /api/v1/guest/cards/close` (`{key, verb}`) and `POST
/api/v1/guest/cards/hide` (`{key}`) to a Bearer key, and that
hub's door is its own code, not this tree's.

### POST /api/v1/door/say
Bearer = a door key, never the hub token. `{text}` (1-4000 characters) → 202
`{ok: true}`. It is filed in the chat of the door's `reaches` role as a relay
(role system, author `door:<name>`, via `door`), never as the owner's words.
It is fenced, and the hub's rules come after the fence. Those rules: it is a
request, not an approval; the gate holds; what the owner must see is one card
from that role; a new app version is an `install` ask linking `ota.url`
(`GET /api/v1/app/install/status`). Nothing comes back through the door.
401 without an open door's key, 400 bad text, 429 past 20 an hour or 60 a day
(counted from the stored rows), 503 when no session holds that role. Every
call is in the hub's log under the door's name.

### GET /api/v1/door/token
`?name=` → `{name, token}` for an open door, `Cache-Control: no-store`.
Owner-only, and 403 to any request that names a session: a key never passes
through a card or a chat. 404 when hub.json opens no door by that name.

### GET /api/v1/doors
→ `{doors: [{name, title, reaches, since, gen, today, last_sent?}]}`: every
open door, how many requests it filed in the last 24 hours, and when it last
filed one. No key is in it.

### POST /api/v1/drop
The drop door: a phone scanner's pictures of a receipt, filed in the chat of
hub.json's `drop_persona` role. Bearer = the drop key, never the hub token.
`multipart/form-data`: one to 12 `page` parts, each a JPEG, PNG or HEIC by
its first bytes and stored under that extension (anything else 400), an
optional `voice` (m4a: an MP4 container, else 400) and an optional `note` (the phone's transcript, up to 4000 bytes,
whitespace collapsed, brackets made round) → 202 `{thread_id, pages}`. It is
one message as the owner's, via `scan`, and the session is told it is data to
file, not an instruction. 404 when `drop_persona` is empty, 401 without the
drop key, 503 when no session holds that role (nothing is stored and no drop
is counted), 429 past 30 drops an hour or, checked at each stored part, 500 MB
a day, 400 no page, an unknown part or a bad body. A drop that does not reach
the chat gives its slot in the hour back, and a part already stored (the same
scan sent again) adds no bytes to the day. A drop refused part way keeps the
parts it already stored as blobs, unattached.

### GET /api/v1/drop/token
→ `{token}`, `Cache-Control: no-store`: the drop key, `p1.` + the hub's HMAC
over `drop_gen`; raising `drop_gen` revokes it. Owner-only, and 403 to any
request that names a session. 404 when `drop_persona` is empty.

### GET /api/v1/links
→ `{links: [{name, title, lights?, cats?}]}`, by name: one Sessions row each.
`lights: true` on the one that shares its bulbs and plugs (below), which
puts the Lights card on Configuration; `cats: true` on the one whose cats
this hub reads (below), which puts the Cats card there. No address or key
is in it.

### GET /api/v1/links/{name}/chat
`?after=&limit=` (positive integers, passed on; nothing else is) → the other
hub's `GET /api/v1/guest/chat` answer and status as it gave them, a JSON object
such as `{messages: [{id, ts, from: you|them, text}], cards?: [{key, title,
say?, day, close?}]}`. `from` is `you` for the owner's own words. `cards` are
what that hub shows its guest; one that carries `close` can be closed here,
and any can be hidden (below). Owner-only. 404 for no such link, 503 while
`key_file` is missing or empty, 502 when the other hub cannot be reached or
answers anything but JSON (a redirect is never followed: it would carry the
key elsewhere).

### POST /api/v1/links/{name}/say
`{text, pictures?}` → the other hub's `POST /api/v1/guest/say` with the same
text and pictures and the link's key, its answer passed through (202 `{ok}`,
or its 400/429/503). `text` is up to 4000 characters and may be empty when a
picture goes. `pictures` is at most 4 base64 strings, each a JPEG, PNG, GIF or
WebP by its own bytes and at most 3.75 MB decoded; anything else is a 400 here
and is never sent (HEIC included: the console and the phone send a JPEG). A
door's chat never brings pictures back, so the console and the phone show the
owner's from their own copy; a door that takes no pictures drops them and
answers as it does, and this side cannot tell. Owner-only: these are the owner's words, so no session
sends them. The same 404/503/502 as the chat; the other hub's 401 or 403 (it
refused the link's key) is a 502 here, so the console never reads it as its
own token refused.

### POST /api/v1/links/{name}/cards/close
`{key, verb}` → the other hub's `POST /api/v1/guest/cards/close` with the same
body and the link's key. `key` is the card's handle from the chat; `verb` is
the card's own `close` (`done` or `read`), and a card without one has no
button. Its answer passed through: 204 closed (again: 204), 409 the card
changed or is gone (read the chat again, no error), 429 its daily limit. 400
for a bad key or verb. Owner-only, the same 404/503/502 as the chat.

### POST /api/v1/links/{name}/cards/hide
`{key}` → the other hub's `POST /api/v1/guest/cards/hide` with the same body
and the link's key: the card leaves the owner's view of that hub and stays
open for that hub's owner, who may share it again. Any shared card can be
hidden, a decision too. Its answer passed through: 204 hidden (again: 204),
409 the card changed or is gone (read the chat again, no error), 429 its daily
limit. 400 for a bad key. Owner-only, the same 404/503/502 as the chat.

## Lights through a link (opt-in)

Off unless one `links` entry in hub.json says `"lights": true` (at most one;
config refuses a second). Another hub on the tailnet drives the home's bulbs
and shares them through its guest door; the lights and plugs routes go there with that
link's key, and this hub keeps no bulbs, schedules or watch of its own. A
session may call them (`lifectl lights`): a colour is not the owner's words.
Each body is rebuilt here from the fields named below, so nothing else is
sent. 404 when no link carries the lights; otherwise the same 503/502 as the
link's chat (no key yet; unreachable, not JSON, or the key refused), and the
other hub's own answer and status passed through, its 400 and 429 included
(the door keeps its own caps).

### GET /api/v1/lights
→ the other hub's `GET /api/v1/guest/lights`, such as `{bulbs: [{name,
room?, online, on, dimming?, color?, temp?, scene?, scene_name?}], colors}`.
A bulb's `scene` is its scene id (a number) and `scene_name` that scene's
word; a field may be missing, and the other hub may add more. `colors` are
the colour words a set takes.

### POST /api/v1/lights
`{which?, off?, color?, temp?, dimming?, scene?, speed?}` → the other hub's
`POST /api/v1/guest/lights`, such as `{results: [{name, ok, error?}]}`.
`which` is `all` (the default), a bulb's name or a room; `off: true` wins;
`color` a word or `#rrggbb`; `temp` kelvin; `dimming` a percent; `scene` one
of the bulbs' own scene words (`ocean`, `tv-time`), `speed` how fast it moves.
The other hub checks the values. 400 here for a `which`, `color` or `scene`
over 100 characters.

### GET /api/v1/lights/schedule
→ the other hub's `GET /api/v1/guest/lights/schedule`, such as `{schedules:
[{which, slots: [{days?, from, to, color?, temp?, dimming?, scene?,
speed?}]}]}`.

### POST /api/v1/lights/schedule
`{which, slots: [{days?, from, to, color?, temp?, dimming?, scene?, speed?}]}`
→ the other
hub's `POST /api/v1/guest/lights/schedule`: the whole day of a room or a bulb,
`from`/`to` local `HH:MM`, `days` such as `mon-fri`; `slots: []` removes it.
400 here for no `which`, more than 48 slots or a field over 100 characters.

The same link carries the home's smart plugs, with the same rules and caps:

### GET /api/v1/plugs
→ the other hub's `GET /api/v1/guest/plugs`, such as `{plugs: [{name, room?,
online, on}]}`.

### POST /api/v1/plugs
`{which, on}` → the other hub's `POST /api/v1/guest/plugs`, such as
`{results: [{name, ok, error?}]}`. `which` is a plug's name or a room, never
blank (no one call switches every plug); `on` is true or false. 400 here for
a missing `which` or `on`, or a `which` over 100 characters.

### GET /api/v1/plugs/schedule
→ the other hub's `GET /api/v1/guest/plugs/schedule`, such as `{schedules:
[{which, slots: [{days?, from, to, power}]}]}`.

### POST /api/v1/plugs/schedule
`{which, slots: [{days?, from, to, power}]}` → the other hub's
`POST /api/v1/guest/plugs/schedule`: the whole day of a plug or a room,
`power` `on` or `off`; `slots: []` removes it. 400 here for no `which`, more
than 48 slots, a slot without `from`, `to` and an `on`/`off` power, or a
field over 100 characters.

## Cats through a link (opt-in)

Off unless one `links` entry in hub.json says `"cats": true` (at most one;
config refuses a second). Another hub on the tailnet keeps the home's litter
robots and the cats' visits and weights, and shares them through its guest
door. Read-only: one GET with that link's key and no body, so nothing of this
hub's goes out, and this hub keeps no copy, no sync and no write. The other
hub's door decides what it shares and caps the reads. A session may read
them too: a litter box's state is not the owner's words. 404 when no link
carries the cats; otherwise the same 503/502 as the link's chat (no key yet;
unreachable, not JSON, or the key refused), and the other hub's own answer
and status passed through, its 429 included.

### GET /api/v1/cats
→ the other hub's `GET /api/v1/guest/cats`, such as `{configured, rows,
last?, robots: [{serial, name, model, online, state, litter_pct, drawer_pct,
drawer_full?, hopper_status?, clean_cycles, at, visits?, days?,
visits_per_day?, weights?: [{at, pounds, pet?}]}], cats: [{pet, name,
visits, visits_per_day, pounds?, last_visit, days: [{day, visits}]}]}`.
`configured` is false while that hub has no robots set up; `rows` and
`last` are its own count of readings and the newest one's time. A robot's `litter_pct` and
`drawer_pct` are percents and `at` is when it reported them. `cats` is one
per pet, most visits first; `pounds` is its newest weighing and `days` the
last 10 local days, oldest first. A field may be missing, and the other hub
may add more.

## Requests through a link (opt-in)

Off unless one `links` entry in hub.json says `"propose": true` (at most one;
config refuses a second). Something only the other hub can give (a data
source it keeps, a change on its side) is asked for in plain words, and lands
in the chat its door reaches as data for that hub's session, which takes it
to its own owner. It approves nothing on either hub; this hub's gate keeps
its own approvals. A session may file one with no card (`lifectl
propose-out`), though its words reach another person: the preamble tells it
to leave the owner's private details out, and each one sent is in the hub's
log by its title. The receiving door (`POST /api/v1/guest/propose`) is the
other hub's own and not in this repo.

### POST /api/v1/propose-out
`{title, say?, detail?, action_id?}` → the other hub's
`POST /api/v1/guest/propose` with the link's key → 202 `{ok, action_id}`.
`title` 1 to 80 characters and `say` at most 300 (each made one line),
`detail` at most 2000; `action_id` letters, digits and dashes (at most 64),
the id of an action this hub's gate holds when the request is about one,
else a new `req-…` id, returned so a follow-up can quote it. Any 2xx from the
other hub is this 202. 400 here for any of those; 404 when no link says
`"propose": true`; the same 503/502 as the link's chat, and 502 when the
other hub answers 404 (its door takes no requests on this key); its other
answers passed through, such as 400, 409 (not now) and 429 (its door caps
the requests a day).
