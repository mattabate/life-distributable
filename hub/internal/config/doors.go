package config

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// DoorName: the shape of a door's or a link's name, which rides in a key and
// a path.
var DoorName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

var roleKey = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

// checkDoors: what is wrong with doors and links, one line each. A link is
// refused off the tailnet: the hub's outbound calls stay on it.
func (c *Config) checkDoors() []string {
	var bad []string
	names := make([]string, 0, len(c.Doors))
	for n := range c.Doors {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d := c.Doors[n]
		_, err := time.Parse("2006-01-02", d.Since)
		switch {
		case !DoorName.MatchString(n):
			bad = append(bad, fmt.Sprintf("doors: %q is not a name (a-z, 0-9, dashes)", n))
		case d.Gen < 1:
			bad = append(bad, fmt.Sprintf("doors.%s: gen must be 1 or more", n))
		case err != nil:
			bad = append(bad, fmt.Sprintf("doors.%s: since must be YYYY-MM-DD", n))
		case !roleKey.MatchString(d.Reaches):
			bad = append(bad, fmt.Sprintf("doors.%s: reaches must be a role key", n))
		}
	}
	names = names[:0]
	for n := range c.Links {
		names = append(names, n)
	}
	sort.Strings(names)
	lights, propose, cats := "", "", ""
	for _, n := range names {
		l := c.Links[n]
		if l.Lights {
			if lights != "" {
				bad = append(bad, fmt.Sprintf("links.%s: lights is already links.%s's; one link only", n, lights))
			}
			lights = n
		}
		if l.Propose {
			if propose != "" {
				bad = append(bad, fmt.Sprintf("links.%s: propose is already links.%s's; one link only", n, propose))
			}
			propose = n
		}
		if l.Cats {
			if cats != "" {
				bad = append(bad, fmt.Sprintf("links.%s: cats is already links.%s's; one link only", n, cats))
			}
			cats = n
		}
		u, err := url.Parse(l.URL)
		switch {
		case !DoorName.MatchString(n):
			bad = append(bad, fmt.Sprintf("links: %q is not a name (a-z, 0-9, dashes)", n))
		case err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil:
			bad = append(bad, fmt.Sprintf("links.%s: url must be https://host:port and nothing else", n))
		case !onTailnet(u.Host):
			bad = append(bad, fmt.Sprintf("links.%s: %s is not a Tailscale address, refused", n, u.Hostname()))
		case l.KeyFile == "":
			bad = append(bad, fmt.Sprintf("links.%s: key_file required", n))
		}
	}
	return bad
}

// LightsLink: the link that carries the lights, by name; ok false when none.
// With two (config refuses that), the first by name.
func (c *Config) LightsLink() (string, Link, bool) {
	return c.linkWith(func(l Link) bool { return l.Lights })
}

// ProposeLink: the link this hub's requests go out on, by name; ok false
// when none. With two (config refuses that), the first by name.
func (c *Config) ProposeLink() (string, Link, bool) {
	return c.linkWith(func(l Link) bool { return l.Propose })
}

// CatsLink: the link whose hub's cats this hub reads, by name; ok false when
// none. With two (config refuses that), the first by name.
func (c *Config) CatsLink() (string, Link, bool) {
	return c.linkWith(func(l Link) bool { return l.Cats })
}

func (c *Config) linkWith(has func(Link) bool) (string, Link, bool) {
	names := make([]string, 0, len(c.Links))
	for n, l := range c.Links {
		if has(l) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "", Link{}, false
	}
	sort.Strings(names)
	return names[0], c.Links[names[0]], true
}

// LinkKeyPath: where a link's key file is (relative = under the checkout).
func (c *Config) LinkKeyPath(l Link) string {
	p := expand(l.KeyFile)
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.Root, p)
	}
	return p
}
