package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A console write sent again under the same X-Life-Request runs once; the
// repeat gets the first answer (a retried POST could send a chat message
// twice). Another name, another caller or no name at all runs anew.
func TestRepeatedWriteRunsOnce(t *testing.T) {
	c := &replayCache{seen: map[string]*replayed{}}
	var runs atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := runs.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"n":` + string(rune('0'+n)) + `}`))
	})
	send := func(id, auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/threads/x/messages", strings.NewReader(`{"text":"hi"}`))
		if id != "" {
			r.Header.Set(replayHeader, id)
		}
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		c.serveOnce(w, r, h)
		return w
	}
	first := send("a1", "Bearer t")
	again := send("a1", "Bearer t")
	if runs.Load() != 1 {
		t.Fatalf("the repeat ran the handler: %d runs", runs.Load())
	}
	if again.Code != http.StatusCreated || again.Body.String() != first.Body.String() || again.Header().Get("X-Life-Replayed") != "1" {
		t.Fatalf("repeat answered %d %q, first %q", again.Code, again.Body.String(), first.Body.String())
	}
	send("a2", "Bearer t")
	send("a1", "Bearer other")
	send("", "Bearer t")
	send("", "Bearer t")
	if runs.Load() != 5 {
		t.Fatalf("want 5 runs (new name, other caller, two unnamed), got %d", runs.Load())
	}
	r := httptest.NewRequest("GET", "/api/v1/board", nil)
	r.Header.Set(replayHeader, "a1")
	if replayKey(r) != "" {
		t.Fatal("a GET is never held back")
	}
}

// The same name with another query or from another session (one shared hub
// token, X-Life-Thread apart) is another write (#338).
func TestReplayKeyQueryAndThread(t *testing.T) {
	key := func(target, thread string) string {
		r := httptest.NewRequest("POST", target, nil)
		r.Header.Set(replayHeader, "a1")
		r.Header.Set("Authorization", "Bearer t")
		if thread != "" {
			r.Header.Set("X-Life-Thread", thread)
		}
		return replayKey(r)
	}
	base := key("/api/v1/blobs?ext=png", "")
	if base == key("/api/v1/blobs?ext=pdf", "") || base == key("/api/v1/blobs?ext=png", "th-a") || key("/api/v1/blobs?ext=png", "th-a") == key("/api/v1/blobs?ext=png", "th-b") {
		t.Fatal("a different query or session shares a replay key")
	}
	if base != key("/api/v1/blobs?ext=png", "") {
		t.Fatal("the same write got two keys")
	}
}

// A repeat of a write whose answer the gzip layer compressed decodes: the copy
// kept the plain body, so it must not keep gzip's Content-Encoding either
// (#334). Wired as ServeHTTP wires it; the repeat also reaches a caller that
// never asked for gzip as plain JSON.
func TestRepeatOfAGzippedWriteDecodes(t *testing.T) {
	c := &replayCache{seen: map[string]*replayed{}}
	body := `{"text":"` + strings.Repeat("x", 3000) + `"}`
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(body[:1000]))
		w.Write([]byte(body[1000:]))
	})
	send := func(gzipOK bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/threads/x/messages", strings.NewReader(`{}`))
		r.Header.Set(replayHeader, "big")
		r.Header.Set("Authorization", "Bearer t")
		if gzipOK {
			r.Header.Set("Accept-Encoding", "gzip")
		}
		w := httptest.NewRecorder()
		gw, done := maybeGzip(w, r)
		c.serveOnce(gw, r, h)
		done()
		return w
	}
	read := func(w *httptest.ResponseRecorder) string {
		if w.Header().Get("Content-Encoding") != "gzip" {
			return w.Body.String()
		}
		zr, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatalf("labelled gzip, not gzip: %v", err)
		}
		b, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for i, gz := range []bool{true, true, false} {
		w := send(gz)
		if got := read(w); got != body || w.Code != http.StatusCreated {
			t.Fatalf("send %d (gzip %v): %d, %d bytes decoded", i, gz, w.Code, len(got))
		}
		if !gz && w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("a plain caller got Content-Encoding %q", w.Header().Get("Content-Encoding"))
		}
	}
}
