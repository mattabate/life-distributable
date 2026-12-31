package secrets

import (
	"strings"
	"testing"
)

// The phone takes the decider code in any case (normalizeDecider uppercases),
// so a lowercase paste is the code all the same. Lowercase is held to a
// digit: without one the shape fits ordinary words.
func TestDeciderCodeAnyCase(t *testing.T) {
	g := []string{"7k2mq", "x9ptb", "4hn0c", "rw8ez"}
	for _, code := range []string{strings.Join(g, "-"), strings.Join(g, "–"), "7K2mq-x9PTB-4hn0c-RW8EZ"} {
		got := Redact("my code is " + code + " now")
		if got != "my code is [redacted decider code] now" {
			t.Fatalf("%q: %q", code, got)
		}
	}
	for _, s := range []string{"ready-check-start-wheat", "phase-three-agent-steps"} {
		if Redact(s) != s || HasShape(s) {
			t.Fatalf("ordinary words redacted: %q", s)
		}
	}
}

// The hub's token is bare hex: only the exact value handed to Known is
// redacted, and a value under 32 characters is never taken (#336).
func TestKnownValue(t *testing.T) {
	knownMu.Lock()
	was := known
	knownMu.Unlock()
	t.Cleanup(func() { knownMu.Lock(); known = was; knownMu.Unlock() })
	tok := strings.Repeat("9e", 24)
	other := strings.Repeat("9f", 24)
	if HasShape("token " + tok) {
		t.Fatal("bare hex redacted before Known")
	}
	Known(tok, "short", "")
	if got := Redact("token " + tok + " and " + other); got != "token [redacted hub token] and "+other {
		t.Fatalf("got %q", got)
	}
	if !HasShape(tok) || HasShape("short words") {
		t.Fatal("HasShape disagrees with Redact")
	}
}

// The fixtures are fake and joined at run time, so no line here has a
// credential's shape for a secret scanner to flag.
func TestRedact(t *testing.T) {
	fill := strings.Repeat("a1B2", 12)
	for _, c := range []struct{ in, gone, want string }{
		{"token " + "github" + "_pat_" + fill + " ok", fill, "token [redacted GitHub token] ok"},
		{"gh" + "p_" + fill, fill, "[redacted GitHub token]"},
		{"key=" + "AI" + "za" + fill[:35] + ".", fill[:35], "key=[redacted Google API key]."},
		{"https://" + "user0123:" + fill + "@bank.example.com/access", fill, "https://[redacted login]@bank.example.com/access"},
		{"Get \"https://" + "user0123:***@bank.example.com/access\"", "user0123", "Get \"https://[redacted login]@bank.example.com/access\""},
		{"Get \"https://" + "us/ e r@0123:***@bank.example.com/access\"", "0123", "Get \"https://[redacted login]@bank.example.com/access\""},
		{"s" + "1.some-session-0000aaaa." + strings.Repeat("0f", 32), "0f0f", "[redacted session token]"},
		// The hub's other keys (server/sessiontoken.go): a linked hub's door
		// key, the phone scanner's drop key, the console's cookie.
		{"key: d" + "1.other-hub." + strings.Repeat("0f", 32) + ".", "0f0f", "key: [redacted door key]."},
		{"p" + "1." + strings.Repeat("0f", 32), "0f0f", "[redacted drop key]"},
		{"life_token=b" + "1.1767225600.." + strings.Repeat("0f", 32), "0f0f", "life_token=[redacted browser token]"},
		{"b" + "1.1767225600.some-session-0000aaaa." + strings.Repeat("0f", 32) + " end", "0f0f", "[redacted browser token] end"},
		// Vendor keys the egress guard knew and Redact did not.
		{"sk" + "_live_" + fill, fill, "[redacted Stripe key]"},
		{"r" + "k_test_" + fill, fill, "[redacted Stripe key]"},
		{"x" + "app-1-A0123ABCD-1234567890-" + strings.Repeat("0f", 32), "0f0f", "[redacted Slack token]"},
		{"HF_TOKEN=h" + "f_" + fill[:34] + "\n", fill[:34], "HF_TOKEN=[redacted Hugging Face token]\n"},
		{"gl" + "pat-" + fill[:20], fill[:20], "[redacted GitLab token]"},
		{"x" + "ai-" + strings.Repeat("a1B2", 20), "a1B2a1B2", "[redacted xAI key]"},
		{"g" + "sk_" + strings.Repeat("a1B2", 13), "a1B2a1B2", "[redacted Groq key]"},
		{"n" + "pm_" + fill[:36], fill[:36], "[redacted npm token]"},
		{"py" + "pi-AgEIcHlwaS5vcmc" + fill + fill, fill, "[redacted PyPI token]"},
		{"d" + "op_v1_" + strings.Repeat("0f", 32), "0f0f", "[redacted DigitalOcean token]"},
		{"https://hooks.slack" + ".com/services/T0123ABC/B0123ABC/" + fill, fill, "https://[redacted Slack webhook]"},
		{"https://discord" + ".com/api/webhooks/123456789012345678/" + fill + fill[:20], fill, "https://[redacted Discord webhook]"},
		{"bot 1234567890:A" + "A" + fill[:33] + " ok", fill[:33], "bot [redacted Telegram bot token] ok"},
		{"-----BEGIN " + "PRIVATE KEY-----\nMIIabc\n-----END " + "PRIVATE KEY----- after", "MIIabc", "[redacted private key] after"},
	} {
		got := Redact(c.in)
		if got != c.want || strings.Contains(got, c.gone) || !HasShape(c.in) {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// Ordinary text is left alone.
	for _, s := range []string{
		"see https://github.com/example/project/issues/204 and mail someone@example.com",
		"https://my-mac.example.ts.net:8443/ota/x/manifest.plist",
		"ask-0000abcd at 17:24: the task-id is 0123456789abcdef0",
		"git@github.com:example/project.git",
	} {
		if Redact(s) != s || HasShape(s) {
			t.Errorf("Redact changed %q to %q", s, Redact(s))
		}
	}
}
