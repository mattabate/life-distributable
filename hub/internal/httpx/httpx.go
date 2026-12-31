// Package httpx is the connectors' shared HTTP plumbing: one JSON call with a
// bounded body and a readable error, one 429 backoff loop, and the nil-client
// default, so a connector never grows its own copy.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MaxBody caps what a JSON call reads from one response.
const MaxBody = 8 << 20

// ErrRateLimited is what Retry429 returns once its retries are spent.
var ErrRateLimited = errors.New("rate limited; will retry")

// Default is the client a nil one means. Unlike http.DefaultClient it has a
// timeout: a connector whose server stops answering must not hold its clock
// task (and so every later run of it) forever.
var Default = &http.Client{Timeout: 2 * time.Minute}

// Or is c, or Default when c is nil.
func Or(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return Default
}

// JSON sends one request (body, when non-nil, is marshalled as JSON), and
// decodes a 2xx response into out. Any other status is an error carrying the
// code and the first 300 bytes of the body.
func JSON(ctx context.Context, c *http.Client, method, u string, hdr map[string]string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return ScrubURLError(err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	b, err := Bytes(c, req, MaxBody)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// StatusError is a non-2xx answer: its code and the start of what it said.
// Callers that branch on the code use errors.As; everyone else prints it.
type StatusError struct {
	Code int
	Body string // trimmed, at most 300 bytes
}

func (e *StatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("HTTP %d", e.Code)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Code, e.Body)
}

// Status is the code with its standard text, "403 Forbidden" — what
// resp.Status read, for errors that never quoted the body.
func (e *StatusError) Status() string {
	return fmt.Sprintf("%d %s", e.Code, http.StatusText(e.Code))
}

// Code is the HTTP status behind err, or 0 when err is not a StatusError.
func Code(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// Bytes sends req and returns the body of a 2xx answer, read up to max bytes
// (0 = MaxBody). Any other status is a *StatusError. The one copy of the
// "read the body, check the status, keep a snippet" block every connector
// used to carry (review 2026-09-26 §2).
func Bytes(c *http.Client, req *http.Request, max int64) ([]byte, error) {
	if max <= 0 {
		max = MaxBody
	}
	resp, err := Or(c).Do(req)
	if err != nil {
		return nil, ScrubURLError(err)
	}
	return Read(resp, max)
}

// secretParams are query names whose value is a credential. A transport
// failure (timeout, DNS, reset) is a *url.Error that prints the whole request
// URL, query and all, and that string can land in a stored error or a page.
var secretParams = map[string]bool{"key": true, "api_key": true, "apikey": true, "access_token": true,
	"token": true, "refresh_token": true, "client_secret": true, "secret": true, "password": true, "code": true}

// ScrubURLError blanks a login (user:password@) and credential query values in
// a *url.Error's URL, so a failed request's message names the endpoint but
// never the key it carried. net/http hides only the password of a login, and
// some services hand out an access URL whose user half is secret too.
func ScrubURLError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) || ue.URL == "REDACTED" { // not one, or done already
		return err
	}
	old := ue.Error()
	scrubURL(ue)
	// A caller's fmt.Errorf around it fixed its text before the scrub. Only
	// this error's own words are cleaned: an address the caller puts in the
	// text itself, or a second joined error, is the caller's to scrub.
	if msg := strings.ReplaceAll(err.Error(), old, ue.Error()); msg != err.Error() {
		return &reworded{err, msg}
	}
	return err
}

// reworded is an error with its text replaced and its chain kept.
type reworded struct {
	error
	msg string
}

func (e *reworded) Error() string { return e.msg }
func (e *reworded) Unwrap() error { return e.error }

func scrubURL(ue *url.Error) {
	// hide drops the whole address and the reason, which can quote a piece of
	// it (a failed lookup names the host); a timeout or a cancel stays one.
	hide := func(why string) {
		cause := errors.New(why)
		if ue.Timeout() || errors.Is(ue.Err, context.DeadlineExceeded) {
			cause = context.DeadlineExceeded
		} else if errors.Is(ue.Err, context.Canceled) {
			cause = context.Canceled
		}
		ue.URL, ue.Err = "REDACTED", cause
	}
	// net/http prints the user half decoded, so it may hold a "/", "?" or
	// space that a parse would take for the end of the host: that shape is cut
	// out of the text first.
	s := ue.URL
	if i, j := strings.Index(s, "://"), strings.LastIndex(s, ":***@"); i >= 0 && j > i {
		s = s[:i+3] + "REDACTED@" + s[j+len(":***@"):]
	}
	u, perr := url.Parse(s)
	if perr != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		// Not a web address, so nobody can say which part is the login.
		hide("not a valid address")
		return
	}
	// A login pasted with a raw "/", "?" or "#" in it: the parse took a piece
	// of it for the host, and its "@" is still to come. So an "@" after the
	// host is one too many where a login was read, and where none was, one with
	// a ":" before it. Harmless addresses of that shape are hidden with it.
	_, rest, _ := strings.Cut(s, "://")
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	at := strings.LastIndex(rest, "@")
	if at > end && (u.User != nil || strings.Contains(rest[:at], ":")) {
		hide("address hidden, it may hold a login")
		return
	}
	if u.User != nil {
		u.User = url.User("REDACTED")
	}
	q, qerr := url.ParseQuery(u.RawQuery)
	hit := false
	for k := range q {
		if secretParams[strings.ToLower(k)] {
			q[k] = []string{"REDACTED"}
			hit = true
		}
	}
	if qerr != nil {
		u.RawQuery = "REDACTED"
	} else if hit {
		u.RawQuery = q.Encode()
	}
	if u.User != nil || hit || qerr != nil {
		ue.URL = u.String()
	}
}

// Read is Bytes for a response the caller already has (after Retry429, say):
// it closes the body.
func Read(resp *http.Response, max int64) ([]byte, error) {
	defer resp.Body.Close()
	if max <= 0 {
		max = MaxBody
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max))
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(b))
		if len(msg) > 300 {
			msg = strings.ToValidUTF8(msg[:300], "")
		}
		return nil, &StatusError{Code: resp.StatusCode, Body: msg}
	}
	return b, err
}

// Do builds one request (hdr set verbatim, body sent as is) and returns what
// Bytes returns.
func Do(ctx context.Context, c *http.Client, method, u string, hdr map[string]string, body io.Reader, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, ScrubURLError(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return Bytes(c, req, max)
}

// Pages walks a paged API: fetch reads one page by its token ("" = the
// first) and returns the next token, "" when it was the last. It stops after
// max pages (0 = no cap), so a server that keeps handing back a token cannot
// hold a sync forever.
func Pages(ctx context.Context, max int, fetch func(ctx context.Context, token string) (next string, err error)) error {
	token := ""
	for n := 0; max == 0 || n < max; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		next, err := fetch(ctx, token)
		if err != nil {
			return err
		}
		if next == "" || next == token {
			return nil
		}
		token = next
	}
	return nil
}

// Retry429 calls do until it answers something other than 429, waiting 2s,
// 4s, 8s… between tries; after `retries` waits it gives up with
// ErrRateLimited. A burst limit is a pause, not a verdict. The caller owns the
// returned response's body.
func Retry429(ctx context.Context, retries int, do func() (*http.Response, error)) (*http.Response, error) {
	return retry429(ctx, retries, 2*time.Second, do)
}

func retry429(ctx context.Context, retries int, backoff time.Duration, do func() (*http.Response, error)) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := do()
		if err != nil || resp.StatusCode != http.StatusTooManyRequests {
			return resp, ScrubURLError(err)
		}
		resp.Body.Close()
		if attempt >= retries {
			return nil, ErrRateLimited
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
	}
}
