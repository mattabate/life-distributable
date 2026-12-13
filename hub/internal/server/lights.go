package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"unicode/utf8"
)

// Lights through a link: another hub on the tailnet drives the home's bulbs
// and shares them through its guest door; the link that says `"lights": true`
// (config.LightsLink) is where this hub's /api/v1/lights goes. This hub keeps
// no bulbs, no schedules and no watch of its own: there is one table, the
// other hub's, and its door keeps its own caps (sets an hour, schedule
// writes a day). Unlike the chat calls a session may use these: a colour and
// a time of day are not the owner's words, and "make the lights blue" is a
// session's job. Each body is rebuilt here from its known fields, so nothing
// else rides to the other hub.

const (
	lightsWordMax = 100 // a bulb's name, a room, a colour word, a days list
	lightsSlotMax = 48
)

type lightsSet struct {
	Which   string `json:"which,omitempty"`
	Off     bool   `json:"off,omitempty"`
	Color   string `json:"color,omitempty"`
	Temp    *int   `json:"temp,omitempty"`
	Dimming *int   `json:"dimming,omitempty"`
	Scene   string `json:"scene,omitempty"`
	Speed   *int   `json:"speed,omitempty"`
}

type lightsSlot struct {
	Days    string `json:"days,omitempty"`
	From    string `json:"from"`
	To      string `json:"to"`
	Color   string `json:"color,omitempty"`
	Temp    *int   `json:"temp,omitempty"`
	Dimming *int   `json:"dimming,omitempty"`
	Scene   string `json:"scene,omitempty"`
	Speed   *int   `json:"speed,omitempty"`
}

type lightsSchedule struct {
	Which string       `json:"which"`
	Slots []lightsSlot `json:"slots"`
}

// lightsCall: one call to the lights link's door, or 404 when no link
// carries the lights.
func (s *Server) lightsCall(w http.ResponseWriter, method, path string, body []byte) {
	name, l, ok := s.cfg.LightsLink()
	if !ok {
		jsonErr(w, 404, `no lights here: a hub.json links entry with "lights": true shares another hub's`)
		return
	}
	s.linkCall(w, name, l, method, "/api/v1/guest"+path, body)
}

func lightsWord(field, v string) string {
	if utf8.RuneCountInString(v) > lightsWordMax {
		return field + ": at most " + strconv.Itoa(lightsWordMax) + " characters"
	}
	return ""
}

// getLights: GET /api/v1/lights — the other hub's bulbs, as its door shows them.
func (s *Server) getLights(w http.ResponseWriter, r *http.Request) {
	s.lightsCall(w, "GET", "/lights", nil)
}

// postLights: POST /api/v1/lights {which?, off?, color?, temp?, dimming?, scene?, speed?} —
// set them; the other hub checks the values and answers per bulb.
func (s *Server) postLights(w http.ResponseWriter, r *http.Request) {
	var in lightsSet
	if !decode(w, r, &in, 4<<10) {
		return
	}
	for _, e := range []string{lightsWord("which", in.Which), lightsWord("color", in.Color), lightsWord("scene", in.Scene)} {
		if e != "" {
			jsonErr(w, 400, e)
			return
		}
	}
	body, _ := json.Marshal(in)
	s.lightsCall(w, "POST", "/lights", body)
}

// getLightsSchedule: GET /api/v1/lights/schedule — the other hub's schedules.
func (s *Server) getLightsSchedule(w http.ResponseWriter, r *http.Request) {
	s.lightsCall(w, "GET", "/lights/schedule", nil)
}

// postLightsSchedule: POST /api/v1/lights/schedule {which, slots} — replace
// the day of a room, a bulb's name or its mac; `slots: []` removes it.
func (s *Server) postLightsSchedule(w http.ResponseWriter, r *http.Request) {
	var in lightsSchedule
	if !decode(w, r, &in, 32<<10) {
		return
	}
	if in.Which == "" {
		jsonErr(w, 400, "which: a room, a bulb's name or its mac")
		return
	}
	if len(in.Slots) > lightsSlotMax {
		jsonErr(w, 400, "slots: at most "+strconv.Itoa(lightsSlotMax))
		return
	}
	errs := []string{lightsWord("which", in.Which)}
	for _, sl := range in.Slots {
		if sl.From == "" || sl.To == "" {
			jsonErr(w, 400, "slots: each needs from and to")
			return
		}
		errs = append(errs, lightsWord("days", sl.Days), lightsWord("from", sl.From), lightsWord("to", sl.To), lightsWord("color", sl.Color), lightsWord("scene", sl.Scene))
	}
	for _, e := range errs {
		if e != "" {
			jsonErr(w, 400, e)
			return
		}
	}
	if in.Slots == nil {
		in.Slots = []lightsSlot{}
	}
	body, _ := json.Marshal(in)
	s.lightsCall(w, "POST", "/lights/schedule", body)
}

// Smart plugs ride the same link: the other hub's door shares its plugs
// beside its bulbs, with the same caps, so /api/v1/plugs goes where
// /api/v1/lights goes.

type plugsSet struct {
	Which string `json:"which"`
	On    bool   `json:"on"`
}

type plugsSlot struct {
	Days  string `json:"days,omitempty"`
	From  string `json:"from"`
	To    string `json:"to"`
	Power string `json:"power"`
}

type plugsSchedule struct {
	Which string      `json:"which"`
	Slots []plugsSlot `json:"slots"`
}

// getPlugs: GET /api/v1/plugs — the other hub's plugs, as its door shows them.
func (s *Server) getPlugs(w http.ResponseWriter, r *http.Request) {
	s.lightsCall(w, "GET", "/plugs", nil)
}

// postPlugs: POST /api/v1/plugs {which, on} — switch one plug or a room's;
// `which` is required, so no call switches every plug at once.
func (s *Server) postPlugs(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Which string `json:"which"`
		On    *bool  `json:"on"`
	}
	if !decode(w, r, &in, 4<<10) {
		return
	}
	if in.Which == "" || in.On == nil {
		jsonErr(w, 400, "which (a plug's name or a room) and on (true or false)")
		return
	}
	if e := lightsWord("which", in.Which); e != "" {
		jsonErr(w, 400, e)
		return
	}
	body, _ := json.Marshal(plugsSet{Which: in.Which, On: *in.On})
	s.lightsCall(w, "POST", "/plugs", body)
}

// getPlugsSchedule: GET /api/v1/plugs/schedule — the other hub's plug days.
func (s *Server) getPlugsSchedule(w http.ResponseWriter, r *http.Request) {
	s.lightsCall(w, "GET", "/plugs/schedule", nil)
}

// postPlugsSchedule: POST /api/v1/plugs/schedule {which, slots} — replace a
// plug's or a room's day; each slot is on or off; `slots: []` removes it.
func (s *Server) postPlugsSchedule(w http.ResponseWriter, r *http.Request) {
	var in plugsSchedule
	if !decode(w, r, &in, 32<<10) {
		return
	}
	if in.Which == "" {
		jsonErr(w, 400, "which: a plug's name or a room")
		return
	}
	if len(in.Slots) > lightsSlotMax {
		jsonErr(w, 400, "slots: at most "+strconv.Itoa(lightsSlotMax))
		return
	}
	errs := []string{lightsWord("which", in.Which)}
	for _, sl := range in.Slots {
		if sl.From == "" || sl.To == "" || (sl.Power != "on" && sl.Power != "off") {
			jsonErr(w, 400, "slots: each needs from, to and power (on or off)")
			return
		}
		errs = append(errs, lightsWord("days", sl.Days), lightsWord("from", sl.From), lightsWord("to", sl.To))
	}
	for _, e := range errs {
		if e != "" {
			jsonErr(w, 400, e)
			return
		}
	}
	if in.Slots == nil {
		in.Slots = []plugsSlot{}
	}
	body, _ := json.Marshal(in)
	s.lightsCall(w, "POST", "/plugs/schedule", body)
}
