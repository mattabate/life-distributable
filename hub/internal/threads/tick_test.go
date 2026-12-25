package threads

import (
	"strings"
	"sync"
	"testing"
)

// The hub numbers boxes the way the console and the phone draw them: only a
// backtick line with at most one language word opens a fence, only a line of
// bare backticks at least as long closes it, and ~~~ is prose (otherwise a
// box after ~~~ is box 1 on screen and box 0 here, so a tap ticks the wrong
// line or answers 409).
func TestTickDetailUsesTheSurfacesFences(t *testing.T) {
	for _, c := range []struct{ detail, want string }{
		{"~~~\n- [ ] a\n~~~\n- [ ] b", "~~~\n- [ ] a\n~~~\n- [x] b"},
		{"```bash title\n- [ ] a\n- [ ] b", "```bash title\n- [ ] a\n- [x] b"},
		{"```ls``` now\n- [ ] a\n- [ ] b", "```ls``` now\n- [ ] a\n- [x] b"},
		{"````\n```python\n- [ ] in\n```\n````\n- [ ] a\n- [ ] b", "````\n```python\n- [ ] in\n```\n````\n- [ ] a\n- [x] b"},
		{"```json\n- [ ] in\n```\n- [ ] a\n- [ ] b", "```json\n- [ ] in\n```\n- [ ] a\n- [x] b"},
	} {
		got, err := TickDetail(c.detail, 1, true)
		if err != nil || got != c.want {
			t.Errorf("%q: got %q %v, want %q", c.detail, got, err, c.want)
		}
	}
	if _, err := TickDetail("```\n- [ ] in\n- [ ] in too", 0, true); err != ErrNoSuchBox {
		t.Errorf("an unclosed fence runs to the end: %v", err)
	}
}

// Two ticks in flight at once both land: each write holds only on the detail
// it read, so the second no longer writes back the first's old box.
func TestTickAskKeepsQuickTaps(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("Setup", "life", "", "Steps.", "", "", nil)
	const n = 6
	detail := strings.Repeat("- [ ] step\n", n)
	a, err := m.AddAsk(th.ID, "", "Copy the settings", detail, "physical", "")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := m.TickAsk(a.ID, i, true, "owner"); err != nil {
				t.Errorf("tick %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	got, _ := m.GetAsk(a.ID)
	if strings.Count(got.Detail, "[x]") != n {
		t.Fatalf("lost a tick: %q", got.Detail)
	}
}

// A reworded card's detail is stored as written and listed only on the way
// out; the tick's write holds on the stored row, so it lands (it held on the
// listed words and every tick on such a card answered 409).
func TestTickAskOnARewordedParagraph(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("Setup", "life", "", "Steps.", "", "", nil)
	a, err := m.AddAsk(th.ID, "", "Copy the settings", "- [ ] one", "physical", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.RewordAsk(a.ID, "", "- [ ] done: 1) open the page 2) press Save", "", "agent"); err != nil {
		t.Fatal(err)
	}
	got, err := m.TickAsk(a.ID, 0, true, "owner")
	if err != nil || !strings.Contains(got.Detail, "- [x] done") {
		t.Fatalf("tick on a reworded card: %q %v", got.Detail, err)
	}
}

// A decision card's boxes are the owner's answer: the header the session gets
// when they answer names the ones they ticked, by the same counting the tick
// used, so a box inside a fence is not one.
func TestRefHeaderSaysWhatTheyTicked(t *testing.T) {
	m, _, _ := setup(t)
	th, _ := m.Create("Trip", "life", "", "Places.", "", "", nil)
	detail := "Tick every one you want.\n\n- [ ] **1. The coast.** Two days.\n- [ ] **2. The hills.** " + strings.Repeat("long ", 60) + "\n```\n- [x] in a fence\n```\n- [ ] 3. The lake"
	a, err := m.AddAsk(th.ID, "", "Pick the places", detail, "decision", "")
	if err != nil {
		t.Fatal(err)
	}
	if h := m.refHeader("ask:"+a.ID, "done", "decision"); !strings.Contains(h, "None of its 3 boxes is ticked.") {
		t.Fatal(h)
	}
	for _, n := range []int{0, 1} {
		if _, err := m.TickAsk(a.ID, n, true, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	h := m.refHeader("ask:"+a.ID, "done", "decision")
	// The long line is cut at tickedMax and ends in an ellipsis.
	if !strings.Contains(h, `2 of its 3 boxes are ticked, and those are the picks: "1. The coast. Two days."; "2. The hills. long`) ||
		!strings.Contains(h, `…".`) || strings.Count(h, "long ") > tickedMax/5 ||
		strings.Contains(h, "in a fence") || strings.Contains(h, "The lake") {
		t.Fatal(h)
	}
	// Steps ticked off along the way are progress, not an answer; no boxes, no line.
	p, err := m.AddAsk(th.ID, "", "Copy the settings", "- [x] one", "physical", "")
	if err != nil {
		t.Fatal(err)
	}
	q, err := m.AddAsk(th.ID, "", "Pick a date", "Friday or Monday?", "decision", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{p.ID, q.ID} {
		if h := m.refHeader("ask:"+id, "done", "decision"); strings.Contains(h, "ticked") {
			t.Fatal(h)
		}
	}
}
