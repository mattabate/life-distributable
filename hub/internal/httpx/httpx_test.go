package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "k" {
			http.Error(w, strings.Repeat("no key ", 100), http.StatusForbidden)
			return
		}
		w.Write([]byte(`{"n":3}`))
	}))
	defer srv.Close()
	var out struct{ N int }
	if err := JSON(context.Background(), nil, "GET", srv.URL, map[string]string{"X-Key": "k"}, nil, &out); err != nil || out.N != 3 {
		t.Fatal(out, err)
	}
	err := JSON(context.Background(), srv.Client(), "GET", srv.URL, nil, nil, &out)
	if err == nil || !strings.HasPrefix(err.Error(), "HTTP 403: no key") || len(err.Error()) > 320 {
		t.Fatalf("err = %v", err)
	}
}

// The 300-byte cap on an error body can land inside a multi-byte character.
func TestStatusErrorBodyCapKeepsWholeCharacters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, strings.Repeat("a", 299)+"é and more", http.StatusBadRequest)
	}))
	defer srv.Close()
	var out struct{}
	err := JSON(context.Background(), srv.Client(), "GET", srv.URL, nil, nil, &out)
	if err == nil || !strings.HasSuffix(err.Error(), strings.Repeat("a", 299)) {
		t.Fatalf("err = %v", err)
	}
}

// A transport failure prints the request URL; an API key riding in the query
// must not ride along into the stored error.
func TestTransportErrorScrubsQueryKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	u := srv.URL + "/video/v3/channels?part=snippet&key=SYNTHETICKEY123&id=UCx"
	srv.Close()
	var out any
	err := JSON(context.Background(), nil, "GET", u, nil, nil, &out)
	if err == nil {
		t.Fatal("closed server answered")
	}
	msg := err.Error()
	if strings.Contains(msg, "SYNTHETICKEY123") || !strings.Contains(msg, "key=REDACTED") ||
		!strings.Contains(msg, "/video/v3/channels") || !strings.Contains(msg, "id=UCx") {
		t.Fatalf("err = %s", msg)
	}
	// Not a *url.Error: untouched.
	plain := errors.New("x?key=1")
	if ScrubURLError(plain) != plain {
		t.Fatal("plain error rewritten")
	}
}

// net/http hides a login's password and prints its user; both are secret.
func TestTransportErrorScrubsLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()
	for _, c := range []struct{ u, keep string }{
		{"http://USERHALF:PASSHALF@" + host + "/accounts?pending=1", "http://REDACTED@" + host + "/accounts?pending=1"},
		{"http://USERHALF@" + host + "/accounts?token=TOKENHALF", "token=REDACTED"},
		{"http://USERHALF:PASSHALF@bad host/accounts?key=TOKENHALF", "not a valid address"},
		{"http://USERHALF:PASSHALF", "not a valid address"},
		// Printed decoded, the slash and the space would end the host early.
		{"http://USER%2FHALF:PASSHALF@" + host + "/accounts", "http://REDACTED@" + host + "/accounts"},
		{"http://USER%20HALF:PASSHALF@" + host + "/accounts", "http://REDACTED@" + host + "/accounts"},
		// Parsed without an error, and still no web address.
		{"USERHALF:PASSHALF@" + host + "/accounts", "not a valid address"},
		{"http//USERHALF:PASSHALF@" + host + "/accounts", "not a valid address"},
		{"http://" + host + "/accounts?key=TOKENHALF%zz", "/accounts?REDACTED"},
	} {
		_, err := Do(context.Background(), nil, "GET", c.u, nil, nil, 0)
		var out any
		jerr := JSON(context.Background(), nil, "GET", c.u, nil, nil, &out)
		for _, err := range []error{err, jerr} {
			if err == nil {
				t.Fatalf("%s: no error", c.keep)
			}
			msg := err.Error()
			if strings.Contains(msg, "HALF") || !strings.Contains(msg, c.keep) {
				t.Errorf("err = %s, want %s in it", msg, c.keep)
			}
		}
	}
}

// A timeout stays one after its address is blanked, readable or not.
func TestScrubKeepsTheCause(t *testing.T) {
	for _, u := range []string{"http://USER HALF:***@feed.example.com/x", "http://bad host/HALF", "http://USER/HALF:PASSHALF@feed.example.com/x"} {
		for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
			err := ScrubURLError(&url.Error{Op: "Get", URL: u, Err: cause})
			err = ScrubURLError(err) // twice is once
			if !errors.Is(err, cause) || strings.Contains(err.Error(), "HALF") {
				t.Errorf("err = %v", err)
			}
		}
	}
}

// A login pasted unescaped: the parse takes its first piece for the host, and
// the failed lookup quotes that piece.
func TestTransportErrorHidesARawLogin(t *testing.T) {
	for _, u := range []string{"https://USERHALF/x:PASSHALF@h.example.com/a", "https://USERHALF:12/PASSHALF@h.example.com/a",
		"https://USERHALF?x:PASSHALF@h.example.com/a", "https://USERHALF#x:PASSHALF@h.example.com/a",
		"https://USER:PA@USERHALF/PASSHALF@h.example.com/a", "https://USER:***@USERHALF/PASSHALF@h.example.com/a",
		"https://me@mail.example:12/PASSHALF@h.example.com/a", "https://US/ER@mail.example:PASSHALF@h.example.com/a"} {
		err := ScrubURLError(&url.Error{Op: "Get", URL: u, Err: errors.New("dial tcp: lookup USERHALF: no such host")})
		if strings.Contains(err.Error(), "HALF") {
			t.Errorf("err = %v", err)
		}
	}
	// An "@" in a path with no ":" before it is an ordinary address.
	const cal = "https://api.example.com/calendars/me@mail.example/events?from=10:00"
	if err := ScrubURLError(&url.Error{Op: "Get", URL: cal, Err: errors.New("EOF")}); !strings.Contains(err.Error(), cal) {
		t.Errorf("err = %v", err)
	}
}

// The caller's own request inside Retry429 fails with the same error.
func TestRetry429ScrubsTransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	u := strings.Replace(srv.URL, "://", "://USERHALF:PASSHALF@", 1) + "/x?key=TOKENHALF"
	srv.Close()
	_, err := Retry429(context.Background(), 1, func() (*http.Response, error) { return http.Get(u) })
	if err == nil || strings.Contains(err.Error(), "HALF") {
		t.Fatalf("err = %v", err)
	}
	// Wrapped by the caller first, its text already holds the address.
	_, err = Retry429(context.Background(), 1, func() (*http.Response, error) {
		_, err := http.Get(u)
		return nil, fmt.Errorf("feed: %w", err)
	})
	var ue *url.Error
	if !errors.As(err, &ue) || !strings.HasPrefix(err.Error(), "feed: Get ") || strings.Contains(err.Error(), "HALF") {
		t.Fatalf("err = %v", err)
	}
}

func TestRetry429(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`ok`))
	}))
	defer srv.Close()
	get := func() (*http.Response, error) { return http.Get(srv.URL) }
	resp, err := retry429(context.Background(), 3, time.Millisecond, get)
	if err != nil || resp.StatusCode != 200 || n != 3 {
		t.Fatal(resp, err, n)
	}
	resp.Body.Close()
	n = 0
	if _, err := retry429(context.Background(), 1, time.Millisecond, get); !errors.Is(err, ErrRateLimited) || n != 2 {
		t.Fatalf("err = %v after %d calls", err, n)
	}
}

func TestBytesStatusErrorAndPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "":
			w.Write([]byte("2"))
		case "2":
			// last page: no next token
		case "gone":
			http.Error(w, "no such thing", http.StatusNotFound)
		default:
			w.Write([]byte(strings.Repeat("x", 100)))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	_, err := Do(ctx, nil, "GET", srv.URL+"?page=gone", nil, nil, 0)
	if Code(err) != 404 || err.Error() != "HTTP 404: no such thing" {
		t.Fatalf("err = %v", err)
	}
	var se *StatusError
	if !errors.As(err, &se) || se.Status() != "404 Not Found" {
		t.Fatalf("status = %v", err)
	}
	if b, err := Do(ctx, nil, "GET", srv.URL+"?page=big", nil, nil, 10); err != nil || len(b) != 10 {
		t.Fatalf("cap: %d %v", len(b), err)
	}
	var seen []string
	err = Pages(ctx, 0, func(ctx context.Context, tok string) (string, error) {
		seen = append(seen, tok)
		b, err := Do(ctx, nil, "GET", srv.URL+"?page="+tok, nil, nil, 0)
		return string(b), err
	})
	if err != nil || strings.Join(seen, ",") != ",2" {
		t.Fatalf("pages %q %v", seen, err)
	}
	// A server that never stops handing out a token stops at the cap.
	n := 0
	Pages(ctx, 3, func(ctx context.Context, tok string) (string, error) { n++; return tok + "x", nil })
	if n != 3 {
		t.Fatalf("capped pager ran %d pages", n)
	}
}
