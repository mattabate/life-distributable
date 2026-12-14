package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A checkout with no Apple team (a phone whose app another Mac's account
// builds) never offers the next build: ops/ota.sh would stop on the team.
func TestCanSignApp(t *testing.T) {
	s := newTest(t)
	root := t.TempDir()
	s.cfg.Root = root
	s.cfg.BlobDir = filepath.Join(root, "data", "blobs")
	app := filepath.Join(root, "app")
	os.MkdirAll(app, 0o755)
	write := func(f, body string) { os.WriteFile(filepath.Join(app, f), []byte(body), 0o644) }

	if s.canSignApp() {
		t.Fatal("no xcconfig at all signs")
	}
	write("Identity.xcconfig", "// DEVELOPMENT_TEAM = <10-char Apple team id>\nDEVELOPMENT_TEAM =\n")
	if s.canSignApp() {
		t.Fatal("the shipped defaults (a blank team) sign")
	}
	write("local.xcconfig", "LIFE_BUNDLE_ID = com.example.life\nDEVELOPMENT_TEAM = \n")
	if s.canSignApp() {
		t.Fatal("a blank team in local.xcconfig signs")
	}
	write("local.xcconfig", "LIFE_BUNDLE_ID = com.example.life\nDEVELOPMENT_TEAM = ABCDE12345\n")
	if !s.canSignApp() {
		t.Fatal("a team in local.xcconfig does not sign")
	}
	write("local.xcconfig", "DEVELOPMENT_TEAM = ABCDE12345\nDEVELOPMENT_TEAM =\n")
	if s.canSignApp() {
		t.Fatal("a blank last line signs (Xcode and the scripts take the last)")
	}
	// No team: Update refuses a phone build before it starts one.
	write("local.xcconfig", "LIFE_BUNDLE_ID = com.example.life\n")
	for _, lane := range []string{"ota", "lan"} {
		if w := s.do(t, "POST", "/api/v1/app/install", map[string]string{"lane": lane}); w.Code != 409 || !strings.Contains(w.Body.String(), "no Apple team") {
			t.Fatalf("%s with no team: %d %s", lane, w.Code, w.Body.String())
		}
	}
	if m := s.OTACurrent(); m != nil {
		t.Fatalf("no published build, got %v", m)
	}
}
