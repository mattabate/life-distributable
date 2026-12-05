// Package secrets holds what the hub knows about credential shapes.
package secrets

import "regexp"

// Redact replaces what has the shape of a live credential with a label. A key
// pasted into a chat, or one a tool printed, used to be stored whole in
// thread_messages and thread_events, where any session can read it back with
// `ops/db.sh`. The shapes are vendor key formats that cannot be ordinary
// words; the label keeps the row readable.
func Redact(s string) string {
	for _, sh := range shapes {
		if sh.need == nil {
			s = sh.re.ReplaceAllString(s, sh.to)
			continue
		}
		s = sh.re.ReplaceAllStringFunc(s, func(m string) string {
			if sh.need.MatchString(m) {
				return sh.to
			}
			return m
		})
	}
	return s
}

// HasShape reports whether Redact would change s.
func HasShape(s string) bool {
	for _, sh := range shapes {
		for _, m := range sh.re.FindAllString(s, -1) {
			if sh.need == nil || sh.need.MatchString(m) {
				return true
			}
		}
	}
	return false
}

var digit = regexp.MustCompile(`[0-9]`)

var shapes = []struct {
	re   *regexp.Regexp
	to   string
	need *regexp.Regexp // when set, a match is redacted only if this matches it too
}{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|\z)`), "[redacted private key]", nil},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{30,}`), "[redacted GitHub token]", nil},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`), "[redacted GitHub token]", nil},
	{regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{24,}`), "[redacted Anthropic key]", nil},
	{regexp.MustCompile(`\bsk-(proj-)?[A-Za-z0-9_-]{32,}`), "[redacted API key]", nil},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), "[redacted Google API key]", nil},
	{regexp.MustCompile(`\bya29\.[0-9A-Za-z_-]{20,}`), "[redacted Google token]", nil},
	{regexp.MustCompile(`\b1//0[0-9A-Za-z_-]{30,}`), "[redacted Google refresh token]", nil},
	{regexp.MustCompile(`\bGOCSPX-[0-9A-Za-z_-]{20,}`), "[redacted Google client secret]", nil},
	{regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`), "[redacted AWS key]", nil},
	{regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}`), "[redacted Slack token]", nil},
	{regexp.MustCompile(`\btskey-[a-z]+-[0-9A-Za-z-]{10,}`), "[redacted Tailscale key]", nil},
	{regexp.MustCompile(`\bK00[0-9A-Za-z/+]{28}\b`), "[redacted B2 key]", nil},
	{regexp.MustCompile(`\bs1\.[A-Za-z0-9_-]{4,}\.[0-9a-f]{32,}`), "[redacted session token]", nil},
	// The decider code (actions.NewSecret): four groups of five from its
	// alphabet, with the dashes a phone keyboard may turn the hyphen into.
	// Uppercase always; any other case only with a digit in it, since the
	// hub's decider check (actions.Decider.Verify, #321) also uppercases, as
	// the phone does (so a lowercase paste is the code), but without a digit
	// the shape fits words like ready-check-start-where. A code with no digit
	// at all is about 1 in 1,800 (22/32 to the 20th).
	{regexp.MustCompile(`\b[0-9A-HJKMNP-TV-Z]{5}(?:[-\x{2010}\x{2011}\x{2012}\x{2013}\x{2014}\x{2212}][0-9A-HJKMNP-TV-Z]{5}){3}\b`), "[redacted decider code]", nil},
	{regexp.MustCompile(`(?i)\b[0-9A-HJKMNP-TV-Z]{5}(?:[-\x{2010}\x{2011}\x{2012}\x{2013}\x{2014}\x{2212}][0-9A-HJKMNP-TV-Z]{5}){3}\b`), "[redacted decider code]", digit},
	// user:password@ inside a URL.
	{regexp.MustCompile(`(https?://)[^\s/:@"'<>]{1,80}:[^\s/:@"'<>]{8,}@`), "${1}[redacted login]@", nil},
}
