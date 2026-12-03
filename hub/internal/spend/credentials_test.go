package spend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Claude Code on Linux keeps its login in ~/.claude/.credentials.json, the
// Keychain item's JSON; the hub reads the token from there, and no error
// ever carries the token.
func TestCredentialsFileToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, ".credentials.json")
	if credentialsFile() != path {
		t.Fatalf("credentialsFile = %q, want %q", credentialsFile(), path)
	}
	if _, err := fileToken(path); err == nil {
		t.Fatal("a missing file gave a token")
	}
	later := time.Now().Add(time.Hour).UnixMilli()
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"claudeAiOauth":{"accessToken":"sk-fake-1","expiresAt":` + strconv.FormatInt(later, 10) + `}}`)
	if tok, err := fileToken(path); err != nil || tok != "sk-fake-1" {
		t.Fatalf("fileToken = %q, %v", tok, err)
	}
	write(`{"claudeAiOauth":{"accessToken":"sk-fake-2","expiresAt":1}}`)
	if _, err := fileToken(path); err == nil || strings.Contains(err.Error(), "sk-fake-2") {
		t.Fatalf("expired token: err = %v", err)
	}
	write(`{"claudeAiOauth":{"accessToken":"sk-fake-3"`)
	if _, err := fileToken(path); err == nil || strings.Contains(err.Error(), "sk-fake-3") {
		t.Fatalf("broken JSON: err = %v", err)
	}
	write(`{}`)
	if _, err := fileToken(path); !errors.Is(err, ErrAPILogin) {
		t.Fatalf("no claudeAiOauth: err = %v, want ErrAPILogin", err)
	}
}

// An org's managed-key login has no claude.ai plan (#262): the meter says
// "billed by the API" in grey, never a red error, and the picker has no
// windows to steer by.
func TestAnAPILoginIsNotAnError(t *testing.T) {
	q := &QuotaFetcher{Token: func(context.Context) (string, error) { return "", ErrAPILogin }}
	got := q.Quota(context.Background(), nil, time.Now())
	if got.Available || got.Error != "" || got.Billing != "api" {
		t.Fatalf("quota = available %v, error %q, billing %q", got.Available, got.Error, got.Billing)
	}
}

// A daemon-mode hub has no login Keychain and holds only the
// CLAUDE_CODE_OAUTH_TOKEN it was started with (#308): a failed login read
// falls back to it, an API login stays an API login, and with neither the
// read fails as before.
func TestTheDaemonTokenIsTheLastTry(t *testing.T) {
	gone := errors.New("keychain: no such item")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	if _, err := envTokenOr("", gone); err != gone {
		t.Fatalf("no env token: err = %v", err)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", " sk-fake-env\n")
	if tok, err := envTokenOr("", gone); err != nil || tok != "sk-fake-env" {
		t.Fatalf("env token: %q, %v", tok, err)
	}
	if _, err := envTokenOr("", ErrAPILogin); !errors.Is(err, ErrAPILogin) {
		t.Fatalf("an API login took the env token: %v", err)
	}
	if tok, err := envTokenOr("sk-fake-login", nil); err != nil || tok != "sk-fake-login" {
		t.Fatalf("a good login read lost to the env token: %q, %v", tok, err)
	}
	if runtime.GOOS != "darwin" {
		t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()) // no credentials file
		if tok, err := KeychainToken(context.Background()); err != nil || tok != "sk-fake-env" {
			t.Fatalf("KeychainToken with no file: %q, %v", tok, err)
		}
	}
}

// With no reading, no rung closes on its thresholds, so a blind ladder ran
// unattended work on the top rung until a real limit (#308). While usage
// cannot be read, a pick starts one rung down and says why; the quota tick
// returns the error. An API login has no plan to read, so it is not blind.
func TestABlindLadderStartsOneRungDown(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	p := pickerWith("") // the usage read fails
	if got := p.pick(ctx, now); got != "claude-opus-5-5" {
		t.Fatalf("blind, from the top: %s", got)
	}
	if got := p.PickFrom(ctx, "claude-opus-5-5"); got != "claude-sonnet-5-5" {
		t.Fatalf("blind, from opus: %s", got)
	}
	if got := p.PickFrom(ctx, "claude-sonnet-5-5"); got != "claude-sonnet-5-5" {
		t.Fatalf("blind, from the bottom: %s", got)
	}
	if m, why := p.Explain(ctx, now); m != "claude-opus-5-5" || !strings.Contains(why, "plan usage cannot be read") {
		t.Fatalf("explain: %s, %q", m, why)
	}
	apiLogin := func(context.Context) (string, error) { return "", ErrAPILogin }
	if got := NewPicker(&QuotaFetcher{Token: apiLogin}, nil, nil).pick(ctx, now); got != "claude-fable-5-1" {
		t.Fatalf("an API login is not blind: %s", got)
	}
	q := &QuotaFetcher{Token: func(context.Context) (string, error) { return "", errors.New("keychain: no such item") }}
	if err := q.Quota(ctx, nil, now).Err(); err == nil || !strings.Contains(err.Error(), "keychain") {
		t.Fatalf("the quota tick's error: %v", err)
	}
	if err := (&QuotaFetcher{Token: apiLogin}).Quota(ctx, nil, now).Err(); err != nil {
		t.Fatalf("an API login is not a failed tick: %v", err)
	}
}
