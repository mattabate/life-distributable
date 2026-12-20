package server

import "net/http"

// Cats through a link: another hub on the tailnet keeps the home's litter
// robots and the cats' visits and weights, and shares them through its guest
// door; the link that says `"cats": true` (config.CatsLink) is where this
// hub's GET /api/v1/cats goes. Read-only: there is no write, no sync and no
// copy here, and the call carries no body, so nothing of this hub's goes out.
// The other hub's door decides what it shares and caps the reads. Like the
// lights, a session may read them: a litter box's state is not the owner's
// words.

// getCats: GET /api/v1/cats, the other hub's robots and cats, as its door
// shows them, or 404 when no link carries the cats.
func (s *Server) getCats(w http.ResponseWriter, r *http.Request) {
	name, l, ok := s.cfg.CatsLink()
	if !ok {
		jsonErr(w, 404, `no cats here: a hub.json links entry with "cats": true shares another hub's`)
		return
	}
	s.linkCall(w, name, l, "GET", "/api/v1/guest/cats", nil)
}
