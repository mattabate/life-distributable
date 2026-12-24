package spend

import (
	"strings"
	"testing"
)

// #53: priceFor takes the first matching prefix, so no row may be a prefix
// of a row after it, whatever order prices.json lists them in.
func TestNoPricePrefixShadowsALaterOne(t *testing.T) {
	for i, a := range prices {
		for _, b := range prices[i+1:] {
			if strings.HasPrefix(b.Prefix, a.Prefix) {
				t.Errorf("%q comes before %q and would swallow it", a.Prefix, b.Prefix)
			}
		}
	}
}

// A point release is priced by its own row: without one, "claude-opus-5-6"
// falls to the "claude-opus-5" row and a 5.6 session is costed at the older,
// dearer rate.
func TestPointReleasesHaveTheirOwnPrice(t *testing.T) {
	for _, c := range []struct {
		model         string
		in, out, read float64
	}{
		{"claude-opus-5-6", 4, 20, 0.20},
		{"claude-opus-5-5", 4, 20, 0.20},
		{"claude-sonnet-5-6", 2, 10, 0.10},
		{"claude-sonnet-5-5", 2, 10, 0.10},
	} {
		p, ok := priceFor(c.model)
		if !ok || p.Input != c.in || p.Output != c.out || p.CacheRead != c.read {
			t.Errorf("%s: priced %v/%v, cache read %v (known %v), want %v/%v, %v",
				c.model, p.Input, p.Output, p.CacheRead, ok, c.in, c.out, c.read)
		}
	}
}
