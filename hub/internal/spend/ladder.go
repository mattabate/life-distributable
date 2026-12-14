package spend

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Model ladder: every session runs the top model until its
// plan bucket is used up, then the next rung, then the next — a session must
// never stall on "limit reached". The picker consults the same usage buckets
// the Spend tab shows; a rung is closed when a bucket named after it (e.g.
// seven_day_fable, five_hour_opus) is at 100%, or when a run on it just
// died with a limit error (the usage endpoint lags a minute or so). If the
// shared all-model buckets are full, nothing helps: the bottom rung still
// runs, so the session fails loudly rather than silently sitting.

// DefaultLadder. No 1M-context variant: long-context input is billed higher
// and threads rarely need it — the CLI compacts instead. Fable 5.1 on top
// (same base price as 5, cheaper cache reads, better benchmarks), Opus 5.5
// as the fallback (cheaper than Opus 5, $4/$20 against $5/$25), Sonnet 5.5
// at the bottom.
var DefaultLadder = []string{"claude-fable-5-1", "claude-opus-5-5", "claude-sonnet-5-5"}

// HelperModel: the one-turn, tool-less helper calls (session summaries, the
// router's pick, steerprobe). One id here so a model change is one line; they
// had pinned claude-haiku-4-5-20251001 by hand.
const HelperModel = "claude-haiku-5-5"

// successors: a rung the ladder retired → the id that replaced it. A thread
// pins its model at birth (threads.DefaultModel), so threads made on a
// retired rung would resume on the old id forever — off the ladder, so no
// step-down and no fable day cap, and fable 5 reads its cache at 4× fable
// 5.1's price.
var successors = map[string]string{
	"claude-fable-5":  "claude-fable-5-1",
	"claude-opus-5":   "claude-opus-5-5",
	"claude-sonnet-5": "claude-sonnet-5-5",
}

// Current: the model a pinned rung runs on today — its successor when the
// ladder retired it, else itself.
func Current(model string) string {
	if s, ok := successors[model]; ok {
		return s
	}
	return model
}

// DefaultStepDown (never hit the limits, but use as much fable as
// possible): rung i closes once the shared 5h/7d
// bucket — or a bucket named after its family — reaches StepDown[i]%, not
// 100%. Fable runs until 85%, opus until 95%, sonnet takes the last 5%, so
// the bar never actually fills. The bottom rung never closes.
var DefaultStepDown = []float64{85, 95}

// exhaustedTTL: how long a rung stays closed after a run on it hit a limit
// when the usage endpoint does not (yet) confirm it. Five-hour buckets roll
// continuously, so re-trying hourly is cheap.
const exhaustedTTL = time.Hour

// LimitErrorRe matches what the CLI prints when a plan bucket is used up.
// 2026-08-23: the live message is "You've reached your Fable 5 limit. Switch
// to another model, …" — none of the original alternatives matched it, so
// the reactive step-down never fired and every thread died instead.
// Only consulted on turns that already failed, so loose is safe.
var LimitErrorRe = regexp.MustCompile(`(?i)(rate.?limit|usage limit|hit your limit|reached your [^.]{0,40}limit|limit reached|limit has been reached|switch to another model|out of extra usage|out of credits|credit balance|cc_cli_limit)`)

// IsLimitError reports whether a failed turn's text is a plan/rate limit.
func IsLimitError(text string) bool { return LimitErrorRe.MatchString(text) }

// UnsupportedModelRe matches the API's answer when the installed CLI is too
// old for a model id: "API Error: 400 Claude Code 2.1.276 does not support
// this model; version 2.1.280 or newer is required. [claude-code:unrecognized_model]".
// A model put on a rung before the installed CLI knows it would otherwise
// kill every turn that steps down to it.
var UnsupportedModelRe = regexp.MustCompile(`(?i)(unrecognized_model|does not support this model)`)

// IsUnsupportedModelError reports whether a failed turn died on a model id
// the CLI rejects. The ladder treats it like a limit: close the rung, step down.
func IsUnsupportedModelError(text string) bool { return UnsupportedModelRe.MatchString(text) }

// RefusedModelRe matches the API refusing a model to this login's organization
// (#262): "API Error: 400 In order to access this model, your organization or
// workspace must have data retention enabled". Only an org admin changes it,
// so the rung stays shut until a preflight probe passes it again.
var RefusedModelRe = regexp.MustCompile(`(?i)(to access this model, your (organization|workspace)|(organization|workspace) (does not|doesn't) have access to (this )?model)`)

// IsModelRefusedError reports whether a failed turn died on a model the API
// refuses to this organization.
func IsModelRefusedError(text string) bool { return RefusedModelRe.MatchString(text) }

// IsRungError: a failure the next rung down fixes — a full plan bucket, a
// model id this CLI does not know, or a model the org may not use.
func IsRungError(text string) bool {
	return IsLimitError(text) || IsUnsupportedModelError(text) || IsModelRefusedError(text)
}

type Picker struct {
	Q      *QuotaFetcher
	Ladder []string
	// StepDown[i]: utilization % at which rung i closes (missing = 100).
	StepDown []float64

	// Usages: local transcript spend, for the weekly pace line (nil = the
	// last-day ramp only). main.go hands it the spend cache.
	Usages func() ([]Usage, error)

	mu     sync.Mutex
	closed map[string]time.Time // model → when it was seen exhausted
	// refused: model → why, for a rung the API refuses to this login (Refuse);
	// shut until a preflight probe passes it, not for an hour.
	refused map[string]string
	// limit: the owner's model cap (config model_cap, SetCap): no pick starts
	// above it. "" or a model off the ladder = the top rung.
	limit string

	// Strict (config model_strict): every pick lands on the ladder. A start
	// whose family the ladder lacks (a session pinned to a model the owner
	// took off, a policy rung naming one) starts at the top instead of
	// running as is.
	Strict bool
	// WeekStepDown[i] (config model_week_step_down): a flat utilization % at
	// which a 7-day bucket closes rung i, in place of the weekly pace line.
	// Missing or 0 = the pace line. The 5-hour buckets keep StepDown.
	WeekStepDown []float64
}

// ResolveLadder: a ladder as hub.json gives it, each entry a model id or a
// family word ("opus"), the word becoming the newest id of that family this
// build knows (DefaultLadder's, else HelperModel's), so an owner who names
// families moves to each new model with the update. A retired id becomes
// its successor; an unknown word is kept as written.
func ResolveLadder(ladder []string) []string {
	out := make([]string, 0, len(ladder))
	for _, m := range ladder {
		m = strings.TrimSpace(m)
		if !strings.HasPrefix(m, "claude-") {
			for _, id := range append(slices.Clone(DefaultLadder), HelperModel) {
				if Family(id) == strings.ToLower(m) {
					m = id
					break
				}
			}
		}
		out = append(out, Current(m))
	}
	return out
}

// SetCap makes model the best rung any pick may start on ("" = the top).
// A model the ladder does not list is refused.
func (p *Picker) SetCap(model string) error {
	if model != "" {
		model = ResolveLadder([]string{model})[0]
	}
	if model != "" && p.rung(model) < 0 {
		return fmt.Errorf("model cap %q is not on the ladder (%s)", model, strings.Join(p.Ladder, ", "))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.limit = model
	return nil
}

// Cap: the model cap, "" for none (the top rung).
func (p *Picker) Cap() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.limit
}

// CapIndex: the ladder index of the cap, 0 for none.
func (p *Picker) CapIndex() int {
	if i := p.rung(p.Cap()); i > 0 {
		return i
	}
	return 0
}

// rung: model's index on the ladder, -1 when it is not on it.
func (p *Picker) rung(model string) int {
	if model == "" {
		return -1
	}
	for i, m := range p.Ladder {
		if m == model {
			return i
		}
	}
	return -1
}

func (p *Picker) usages() []Usage {
	if p.Usages == nil {
		return nil
	}
	us, _ := p.Usages()
	return us
}

func NewPicker(q *QuotaFetcher, ladder []string, stepDown []float64) *Picker {
	if len(ladder) == 0 {
		ladder = DefaultLadder
	} else {
		ladder = ResolveLadder(ladder)
	}
	if len(stepDown) == 0 {
		stepDown = DefaultStepDown
	}
	return &Picker{Q: q, Ladder: ladder, StepDown: stepDown, closed: map[string]time.Time{}, refused: map[string]string{}}
}

// Below: the first rung under `family` (Below("fable") = "claude-opus-5-5" on
// the default ladder), or "" when the ladder has nothing under it. The fable
// day cap in internal/budget starts every process there once the day's fable
// allowance is gone, so the model to fall to is read off the ladder rather
// than written down twice.
func (p *Picker) Below(family string) string {
	seen := false
	for _, m := range p.Ladder {
		if Family(m) == family {
			seen = true
			continue
		}
		if seen {
			return m
		}
	}
	return ""
}

// NotAbove: `start` (or "" for the top rung) clamped to no higher than
// `floor`. A model the ladder does not list stands at its family's first
// rung (#335); one whose family is not on it is left alone, as an explicit
// model id from the policy means what it says.
func (p *Picker) NotAbove(start, floor string) string {
	start = Current(start)
	if floor == "" {
		return start
	}
	idx := func(m string) int {
		for i, x := range p.Ladder {
			if x == m {
				return i
			}
		}
		return -1
	}
	fi := idx(floor)
	if fi < 0 {
		return start
	}
	si := 0 // "" = the top rung
	if start != "" {
		if si = idx(start); si < 0 {
			if si = p.familyRung(start); si < 0 {
				return start
			}
		}
	}
	if si < fi {
		return floor
	}
	return start
}

// threshold for rung i; the bottom rung is always open.
func (p *Picker) threshold(i int) float64 {
	if i == len(p.Ladder)-1 {
		return 101
	}
	if i < len(p.StepDown) && p.StepDown[i] > 0 {
		return p.StepDown[i]
	}
	return 100
}

// MarkExhausted closes a rung for exhaustedTTL (a run on it hit a limit).
func (p *Picker) MarkExhausted(model string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed[model] = time.Now()
}

// Refuse shuts a rung the API refuses to this login, `why` saying so; "" opens
// it again (a preflight probe passed it).
func (p *Picker) Refuse(model, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refused == nil {
		p.refused = map[string]string{}
	}
	if why == "" {
		delete(p.refused, model)
	} else {
		p.refused[model] = why
	}
}

func (p *Picker) refusal(model string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refused[model]
}

// Pick returns the model for the next run. Never empty.
func (p *Picker) Pick(ctx context.Context) string {
	return p.pick(ctx, time.Now())
}

// PickFrom walks the ladder from `start` instead of the top (the model
// policy's rung for a check-in or a build thread); a start that is not on
// the ladder (haiku, say) is used as is, and "" means the top rung.
func (p *Picker) PickFrom(ctx context.Context, start string) string {
	start = Current(start)
	if start == "" {
		return p.pick(ctx, time.Now())
	}
	from := -1
	for i, m := range p.Ladder {
		if m == start {
			from = i
		}
	}
	if from < 0 {
		fi := p.familyRung(start)
		if p.Strict {
			// Off the ladder never runs as is: an older or [1m] id of a
			// listed family walks from that family's rung, any other from the top.
			return p.pickFrom(ctx, time.Now(), max(fi, 0))
		}
		if fi >= 0 && fi < p.CapIndex() {
			return p.pickFrom(ctx, time.Now(), fi) // above the cap (#335)
		}
		return start
	}
	return p.pickFrom(ctx, time.Now(), from)
}

// familyRung: for a model the ladder does not list (a "[1m]" variant, say),
// the index of the first rung of its family, so the cap still holds it; -1
// when its family is not on the ladder (#335).
func (p *Picker) familyRung(model string) int {
	for i, m := range p.Ladder {
		if Family(m) == Family(model) {
			return i
		}
	}
	return -1
}

// Explain returns the model a new session would use and, when that is not
// the top rung, a one-line reason ("fable 7 days at 100%, resets in 3d").
// The Spend tab shows it so "why am I on opus?" is never a mystery.
func (p *Picker) Explain(ctx context.Context, now time.Time) (string, string) {
	return p.ExplainFrom(ctx, now, "")
}

// ExplainFrom is Explain for a session pinned to `start` — the Spend page's
// toggle, which threads.go stamps into every new thread. The ladder only ever
// steps DOWN from that rung, so explaining the top-of-ladder pick instead
// would name a model the pinned session never ran on. "" means the top rung.
func (p *Picker) ExplainFrom(ctx context.Context, now time.Time, start string) (string, string) {
	from := 0
	if start != "" {
		from = -1
		for i, m := range p.Ladder {
			if m == start {
				from = i
			}
		}
		if from < 0 {
			if from = p.familyRung(start); p.Strict {
				from = max(from, 0) // strict: as PickFrom
			} else if from < 0 || from >= p.CapIndex() {
				return start, "" // not on the ladder: an explicit id means what it says
			}
		}
	}
	if c := p.CapIndex(); from < c {
		from = c // the owner's cap: nothing starts above it
	}
	model := p.pickFrom(ctx, now, from)
	if len(p.Ladder) == 0 || model == p.Ladder[from] {
		return model, ""
	}
	var reasons []string
	for i := from; i < len(p.Ladder) && p.Ladder[i] != model; i++ {
		if why := p.refusal(p.Ladder[i]); why != "" {
			reasons = append(reasons, why)
		}
	}
	if err := p.blind(ctx); err != nil {
		reasons = append(reasons, "plan usage cannot be read ("+err.Error()+"), so new sessions start one rung down")
	}
	us := p.usages()
	if p.Q != nil {
		if raw, err := p.Q.raw(ctx); err == nil {
			for i := from; i < len(p.Ladder); i++ {
				m := p.Ladder[i]
				if m == model {
					break
				}
				for _, w := range windowsFrom(raw) {
					th := p.windowThreshold(w, i, us, now)
					if w.Utilization < th || (!w.ResetsAt.IsZero() && !w.ResetsAt.After(now)) {
						continue
					}
					fam := Family(m)
					if w.Key != fiveHourKey && w.Key != sevenDayKey && !strings.Contains(w.Key, fam) {
						continue
					}
					// "Fable · 7 days" already names the family; on a shared
					// window name the model being skipped, not "All models".
					r := fmt.Sprintf("%s at %.0f%%", w.Label, w.Utilization)
					if w.ScopeModel == "" {
						r = fmt.Sprintf("%s %s at %.0f%%", fam, windowBase(w.Key), w.Utilization)
					}
					r += fmt.Sprintf(" (cutoff %.0f%%)", th)
					if !w.ResetsAt.IsZero() {
						r += ", resets " + humanUntil(w.ResetsAt.Sub(now))
					}
					reasons = append(reasons, r)
					break
				}
			}
		}
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "a run on a higher rung just hit its limit")
	}
	return model, strings.Join(reasons, "; ")
}

func humanUntil(d time.Duration) string {
	switch {
	case d <= 0:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("in %dh", int(d.Hours()))
	}
	return fmt.Sprintf("in %dd", int(d.Hours()/24))
}

// blind: why plan usage cannot be read, nil when it can or when there is no
// plan to read (an API login, or no fetcher). With no reading no rung closes
// on its thresholds, so unattended work would run the top rung until a run
// hit a real limit (#308); while blind, a pick starts one rung below where it
// would have.
func (p *Picker) blind(ctx context.Context) error {
	if p.Q == nil {
		return nil
	}
	if _, err := p.Q.raw(ctx); err != nil && !errors.Is(err, ErrAPILogin) {
		return err
	}
	return nil
}

func (p *Picker) pick(ctx context.Context, now time.Time) string {
	return p.pickFrom(ctx, now, 0)
}

func (p *Picker) pickFrom(ctx context.Context, now time.Time, from int) string {
	var live []Window // live windows only
	us := p.usages()
	if p.Q != nil {
		if raw, err := p.Q.raw(ctx); err == nil {
			for _, w := range windowsFrom(raw) {
				if w.ResetsAt.IsZero() || w.ResetsAt.After(now) {
					live = append(live, w)
				}
			}
		}
	}
	if c := p.CapIndex(); from < c {
		from = c // the owner's cap: nothing starts above it
	}
	if p.blind(ctx) != nil && from < len(p.Ladder)-1 {
		from++
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, m := range p.Ladder {
		if i < from {
			continue
		}
		if t, ok := p.closed[m]; ok && now.Sub(t) < exhaustedTTL {
			continue
		}
		if p.refused[m] != "" {
			continue
		}
		if bucketFull(m, live, func(w Window) float64 { return p.windowThreshold(w, i, us, now) }) {
			continue
		}
		return m
	}
	return p.Ladder[len(p.Ladder)-1]
}

// The weekly pace line. A flat 85% on a 7-day bucket spends the reserve on
// nothing when the reset is near (a rung sitting at 87% an hour before the
// reset should run), and says nothing about whether Monday's pace is the
// owner's normal Monday. So a 7-day
// window closes a rung when what is used plus what history says the rest of
// the window will use crosses rampCeiling:
//
//	threshold = rampCeiling − need × f
//
// need = the mean spend over the last paceWeeks weeks in the SAME hours of
// the week (now → reset, shifted back a week at a time — the hours the owner was
// actually working the agent), at this window's own $→% rate. f scales the
// reserve per rung so the order holds (fable 1, opus (100−95)/(100−85) = ⅓):
// a typical 15-point need reproduces the flat 85/95. With no usable history
// the flat threshold ramps up to rampCeiling over the window's last day.
// The 5-hour windows keep the flat threshold.
const (
	rampWindow  = 24 * time.Hour
	rampCeiling = 98.0
	paceFloor   = 30.0 // a noisy estimate never shuts a rung for the week
	paceWeeks   = 4
	week        = 7 * 24 * time.Hour
)

// windowThreshold: the utilization at which window w closes rung i.
func (p *Picker) windowThreshold(w Window, i int, us []Usage, now time.Time) float64 {
	th := p.threshold(i)
	if i < len(p.Ladder)-1 && i < len(p.WeekStepDown) && p.WeekStepDown[i] > 0 && strings.HasPrefix(w.Key, sevenDayKey) {
		return p.WeekStepDown[i] // a flat weekly mark (the bottom rung never closes)
	}
	if th >= rampCeiling || w.ResetsAt.IsZero() || !strings.HasPrefix(w.Key, sevenDayKey) {
		return th
	}
	if n, ok := paceNeed(w, us, now); ok {
		f := 1.0
		if top := 100 - p.threshold(0); top > 0 {
			f = (100 - th) / top
		}
		return max(paceFloor, min(rampCeiling, rampCeiling-n*f))
	}
	left := w.ResetsAt.Sub(now)
	if left >= rampWindow {
		return th
	}
	return rampCeiling - (rampCeiling-th)*float64(max(left, 0))/float64(rampWindow)
}

// paceNeed: the % of window w the rest of it should use, going by the same
// hours of the week in past weeks. ok=false without a $→% rate (too little
// spent yet to divide by) or a single fully-covered past week.
func paceNeed(w Window, us []Usage, now time.Time) (float64, bool) {
	left := w.ResetsAt.Sub(now)
	if left <= 0 {
		return 0, true
	}
	start := w.ResetsAt.Add(-week)
	var spent float64
	past := make([]float64, paceWeeks+1)
	earliest := now
	for _, u := range us {
		if w.ScopeModel != "" && Family(u.Model) != w.ScopeModel {
			continue
		}
		if u.TS.Before(earliest) {
			earliest = u.TS
		}
		usd, _ := u.Cost()
		if !u.TS.Before(start) && u.TS.Before(now) {
			spent += usd
			continue
		}
		for j := 1; j <= paceWeeks; j++ {
			off := time.Duration(j) * week
			if !u.TS.Before(now.Add(-off)) && u.TS.Before(w.ResetsAt.Add(-off)) {
				past[j] += usd
			}
		}
	}
	if w.Utilization < 5 || spent < 5 {
		return 0, false
	}
	var sum float64
	n := 0
	for j := 1; j <= paceWeeks; j++ {
		if earliest.After(start.Add(-time.Duration(j) * week)) {
			break // that week is not fully on disk
		}
		sum += past[j]
		n++
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n) / (spent / w.Utilization), true
}

// bucketFull: a model is blocked when a bucket whose key names its family
// (claude-opus-5-5 ↔ seven_day_opus) or a shared bucket (five_hour, seven_day)
// is at or above the rung's threshold. The bottom rung's threshold is >100,
// so it is never blocked and the ladder always resolves to something.
func bucketFull(model string, live []Window, threshold func(Window) float64) bool {
	fam := Family(model)
	for _, w := range live {
		k, u := w.Key, w.Utilization
		if u < threshold(w) {
			continue
		}
		if k == fiveHourKey || k == sevenDayKey {
			return true
		}
		if fam != "" && strings.Contains(k, fam) {
			return true
		}
	}
	return false
}

// Family: "claude-fable-5[1m]" → "fable".
func Family(model string) string {
	s := strings.TrimPrefix(model, "claude-")
	for _, f := range []string{"fable", "mythos", "opus", "sonnet", "haiku"} {
		if strings.HasPrefix(s, f) {
			return f
		}
	}
	if i := strings.IndexAny(s, "-["); i > 0 {
		return s[:i]
	}
	return s
}
