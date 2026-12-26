// life hub — laptop console: Sessions (the list, one chat, the composer).
// views.sessions — see ui.js for the shared pieces and app.js for the router.
'use strict';
// ================= sessions =================
// #/sessions/<thread>/<ask-id> opens the thread AT that ask. 2026-08-24:
// "I don't know where this 'Your Turn' message points to… when you click the
// 'Your Turn' button, it should open directly to that message." Clicking a
// card used to drop him at the bottom of a hundred-message chat with nothing
// saying which card was his turn.
async function drawSessions(view, rest) {
  // NO SESSION OPEN = THE EMPTY CHAT (2026-09-17: "when you land on the
  // sessions page, there is nothing… I kind of prefer that there is no
  // nothing page and that there is only the chat interface"). `#/sessions`
  // draws the list and, beside it, a chat with nothing in it yet and the
  // composer ready: clicking Sessions from Money means he can start typing.
  // The `#/sessions/new` route went with the "Pick a session" pane; an old
  // link to it lands here.
  // A module's own page in the chat pane (`#/sessions/<page>`) comes from
  // its hook, so this file works without that module
  // (distributable v4). The
  // `#/sessions/all` page (every session, ended ones included — where Recent
  // went, 2026-09-20) is gone since 2026-10-24 (00:42: "all
  // sessions is no longer native… you don't need any button for getting
  // back to those sessions"); an old link to it lands here. The sessions
  // themselves stay in the hub (`GET /threads`), for analysis.
  const id = rest[0] === 'new' || rest[0] === 'all' ? '' : (rest[0] || '');
  const focus = rest[1] || '';
  view.innerHTML = `
    <div class="pane list ${id ? 'hide-narrow' : ''}" id="list"></div>
    <div class="pane chat ${id ? '' : 'hide-narrow'}" id="chat"></div>`;
  await Promise.all([drawList(id), id ? openThread(id, focus) : newSession()]);
  // The root change feed (app.js) repaints the list with the board it just
  // loaded; the open chat has its own thread-scoped feed (watchThread). The
  // composer holds a draft, so the list refreshes even while he types.
  const wake = id ? () => { watchThread(id); refreshThread(id).catch(() => {}); } : null;
  setRedraw(() => drawList(id, true), view, { typing: true, wake });
  if (id) watchThread(id);
}
views.sessions = { draw: drawSessions, redraw: () => render() };
registerTab({ key: 'sessions', label: 'Sessions', order: 10, badge: 'your_turn' });
// Sessions is also Your turn since 2026-09-02: the page that was `asks`
// (`#/asks`, ThreadsView's `.yourTurn`) is deleted on both surfaces, and its
// stack is this page's first group.
registerPlace('sessions', { label: 'Sessions', view: 'views/threads.js', phone: 'ThreadsView.swift', deep: [
  { at: 2, label: 'one session', phone: 'ThreadDetail.swift' },
] });

// Scroll the focused ask into view and flash it once. Runs after the chat is
// in the DOM; only on the first draw, so a poll five seconds later does not
// yank him back to it while he is reading something else.
function focusAsk(askID) {
  if (!askID) return false;
  const el = document.getElementById('ask-card-' + askID);
  if (!el) return false;
  if (el.tagName === 'DETAILS') el.open = true; // a folded card's row
  el.scrollIntoView({ block: 'center' });
  el.classList.add('flash');
  setTimeout(() => el.classList.remove('flash'), 1600);
  pinCard('ask-card-' + askID);
  return true;
}

// HOLD THE CARD WHERE IT LANDED while the chat settles (2026-09-28:
// "sometimes the session opens in like a random height where you cant see
// that card"). The card is centred the moment the chat is drawn, but the
// screenshots in his bubbles and the run blocks above it fill in over the
// next few hundred ms — measured: the chat grew 2157 → 2615 px within 100 ms
// and the card slid 146 px down; in a longer chat, off the bottom. So for a
// few seconds every frame puts the card back at the height it was centred
// at, re-finding it by id (a redraw replaces the node). His own wheel, touch,
// key or click on the chat lets go at once: it never fights him.
function pinCard(elID) {
  const box = document.getElementById('msgs'), el = document.getElementById(elID);
  if (!box || !el) return;
  const at = el.getBoundingClientRect().top - box.getBoundingClientRect().top;
  const until = performance.now() + 4000;
  let done = false;
  const stop = () => {
    done = true;
    for (const ev of ['wheel', 'touchstart', 'keydown', 'mousedown']) box.removeEventListener(ev, stop);
  };
  for (const ev of ['wheel', 'touchstart', 'keydown', 'mousedown']) box.addEventListener(ev, stop, { passive: true });
  const hold = () => {
    const b = document.getElementById('msgs'), c = document.getElementById(elID);
    if (done || !b || !c || b !== box || performance.now() > until) return stop();
    const drift = c.getBoundingClientRect().top - b.getBoundingClientRect().top - at;
    if (Math.abs(drift) > 1) b.scrollTop += drift;
    requestAnimationFrame(hold);
  };
  requestAnimationFrame(hold);
}

async function drawList(activeID, reuse) {
  // Asks + approvals per session come from the board's `for_you`, for the
  // sessions list. Its "Your turn" group is the sessions these belong to, and
  // every card prints its own share, so N cards visibly adding up to the
  // badge is the whole point. `reuse`: the live loop loaded the board a
  // moment ago, so it is not asked for twice. Only the live sessions are
  // read (`live=1`: working, or a card open for him — the board's rule); the
  // whole list is All sessions' own read (2026-10-06: 589 sessions, 475 KB,
  // on every refresh was what made the page feel slow).
  const gen = route.gen;
  listSide = activeID;
  const [threads, b, team, open, extra] = await Promise.all([
    get('/threads?live=1&surface=web'), reuse && board ? board : loadBoard().catch(() => board || EMPTY_BOARD),
    get('/threads?persona=1').catch(() => []), get('/recs').catch(() => ({ recs: [] })),
    Promise.all(listRows.map(f => f(activeID).catch(() => ''))),
  ]);
  const list = document.getElementById('list');
  if (!list || gen !== route.gen) return;
  const by = id => b.for_you[id] || 0;
  // A PERSON is a session with a role (persona=1 rows; `role` rides every
  // row of hers). Only people are rows on this list (2026-10-24
  // 00:20: "all of the text should be personified… they should live under
  // people"); any other session is a row only while it is waiting on him —
  // under Your turn, as an accident (00:42: "if by some insane accident one
  // of those sessions gets a message and is waiting, then sure, you should
  // put it back here. But I'd consider that to be an accident").
  const person = t => !!(t.persona || t.role);
  const shown = (t, key) => person(t) || key === 'your_turn';
  // The nav oval hangs off Sessions now — this page IS Your turn (2026-09-02).
  setBadge('sessions', b.count);
  // The open chat's head moves with the same board its row does.
  if (chatState.id) paintChatPills((threads || []).find(t => t.id === chatState.id));
  // A card is the session's NAME, what it needs from him, what it is doing
  // and which model it runs on — never the last reply (2026-08-28: "the
  // description is not helping. If there's a to-do item, that's helpful, and
  // then maybe the model"). A dead turn's error still shows: that is a fact
  // about the session, not a description. Tokens stay off the card (they are
  // inside the session; the card shows dollars — 2026-08-25).
  const bundles = {};
  for (const x of b.sessions || []) bundles[x.id] = x;
  // A SESSION ANOTHER ONE SPUN OFF IS A ROW INSIDE THAT ONE'S CARD
  // (2026-10-23 01:23: one role running, with two little subagents; 01:34, of the first cut's indented cards: "I prefer
  // something… more like this… the parent and then 2 of these… collapsing
  // after 5 or 3"): a row whose `parent_id` is filed on this list is a cell
  // on its parent's card, like an open card — its title, its state, its own
  // card's tint and verb when it has one — three, then "and N more". The
  // hub's `home` names the card: the top of the chain, so a run started by a
  // run started by a role is a cell on that role's card (2026-10-27).
  const home = b.home || {};
  const nested = t => !!home[t.id];
  const kids = {};
  for (const t of threads) if (nested(t) && sectionOf(b, t)) (kids[home[t.id]] ||= []).push(t);
  // A sub-session as a line under its person: its own first card's colour
  // and mark, else grey.
  const subItem = k => {
    const cs = sessionCards(bundles[k.id], speakingOn(b, k.id));
    const c = cs.find(x => x.speaking) || cs[0];
    const href = `#/sessions/${encodeURIComponent(k.id)}${b.first[k.id] ? '/' + encodeURIComponent(b.first[k.id]) : ''}`;
    return { id: 'sub ' + k.id, title: k.title || k.id, tint: c ? c.tint : 'quiet', under: c && c.under, speaking: !!(c && c.speaking), href };
  };
  // THE DESKTOP'S SIDEBAR, line for line (ThreadRow.macCard, 2026-11-08:
  // the web app should match the desktop app): edge to edge, a line under
  // each person, the name, the role and one status pill, then each open
  // card as a coloured dot and its title, two and then "N more" opening the
  // rest in place.
  const card = (t, st, at) => {
    const href = `#/sessions/${encodeURIComponent(t.id)}`;
    const items = [];
    const jobs = jobCells(t);
    const cards = sessionCards(bundles[t.id], speakingOn(b, t.id));
    const todo = by(t.id) && !cards.length ? (b.todo || {})[t.id] || '' : '';
    if (todo) items.push({ id: 'todo', title: todo, tint: '', href: href + (b.first[t.id] ? '/' + encodeURIComponent(b.first[t.id]) : '') });
    // Subagents are one grey count, never their names.
    const agents = jobs.filter(k => k.job.type === 'local_agent');
    if (agents.length) items.push({ id: 'agents', title: agents.length === 1 ? '1 subagent' : `${agents.length} subagents`, tint: 'quiet', href });
    for (const k of jobs.filter(k => k.job.type !== 'local_agent')) items.push({ ...k, tint: 'quiet', href });
    for (const c of cards) items.push({ ...c, href: `${href}/${encodeURIComponent(c.id)}` });
    for (const k of kids[t.id] || []) items.push(subItem(k));
    const unbundled = Math.max(0, ((b.open || {})[t.id] || 0) - cards.length);
    const drawn = moreOpen.has(t.id) ? items : items.slice(0, SIDE_ROWS);
    const hidden = items.length - drawn.length + (cards.length ? unbundled : 0);
    const more = !hidden ? '' : items.length > drawn.length
      ? `<a class="side-more" href="#" onclick="event.preventDefault();toggleMoreCards('${escJS(t.id)}')">${hidden} more</a>`
      : `<a class="side-more" href="${href}">${hidden} more</a>`;
    return sideRowHTML(t, {
      active: t.id === activeID,
      first: b.first[t.id] || '',
      status: st === 'speak' || st === 'wait' ? at : st,
      pill: st === 'speak' || st === 'wait' ? audioSlotHTML(b, t) : st === 'work' || t.status === 'running' ? `<span class="pill ${SIDE_PILL.work[0]}">${SIDE_PILL.work[1]}</span>` : '',
      items: drawn.map(sideItemHTML).join('') + more + sideTodosHTML(t, href) + sideRecsHTML(recsBy[who(t.id)], href),
    });
  };
  // ONE ROW PER PERSON: a role with two sessions is the one key `who`, its
  // persona, else the session's own id.
  const known = {};
  for (const t of (team || []).concat(threads)) known[t.id] = t;
  const who = id => (known[id] && known[id].persona) || id;
  // A session's person: the board's `home` (the top of a listed chain), else
  // up the `parent_id` chain of the sessions this page holds. A quiet
  // sub-session on neither list cannot be walked without another read, so
  // its rec stays under its own id and draws on no row.
  const ownerOf = id => {
    if (home[id]) return home[id];
    for (const seen = new Set([id]); known[id] && known[id].parent_id && !seen.has(known[id].parent_id);) seen.add(id = known[id].parent_id);
    return id;
  };
  // A person's open recs: the filing session is `thread_id`, or on an older
  // rec the id inside `source` (`claude:thread:<id>`, the hub's
  // recs.SourceThread); a rec the owner filed has neither and is on no row.
  const recsBy = {};
  for (const r of (open && open.recs) || []) {
    const src = r.thread_id || (/^claude:thread:(.+)$/.exec(r.source || '') || [])[1];
    if (src && !r.closed && !r.hidden_at) (recsBy[who(ownerOf(src))] ||= []).push(r);
  }
  // Every session filed under a person (the board's `home`): its cards and
  // its share of `for_you` count on the person's row.
  const members = {};
  for (const [k, top] of Object.entries(home)) (members[top] ||= []).push(k);
  // ONE LIST, NO HEADINGS, under one "Your team" band whose line meets the
  // chat head's: each row the name, the role in its own left-aligned column
  // and one status pill on the right, a side line in the pill's colour. A
  // person's row is their highest-status session, and the rows run by the
  // pill each wears, in this order: install, your turn, to read, idle with
  // only recs, working, idle with to-dos, then the plain idle pairs. An
  // install card makes the row Install; any other card but a read is Your turn as the
  // person's own status, ahead of a running turn (the hub files that one
  // under Working), though the row then wears Working. The cards are the
  // person's own and every sub-session's under them, so a sub-session's
  // decision makes the row Your turn even where the hub's rollup says
  // Working.
  // ONE PILL PER PERSON, never stacked: the card being said, else Working
  // while the turn runs, else the person's own status (`pillOf`). The row
  // sorts by its pill, so a row wearing Working sits with the working rows;
  // its red lines still say what is the owner's.
  // SPEAKING AND WAITING ARE PILLS ONLY: the row keeps its own status's
  // place and edge colour, with the audio pill on it, so a card never jumps
  // up the list while it is read aloud. An install card is the top stack,
  // over Your turn, and Working never covers it.
  const audioOf = t => {
    const ps = (b.pills || {})[t.id] || [];
    return ps.some(p => p.tone === 'speaking') ? 'speak' : ps.some(p => p.tone === 'waiting') ? 'wait' : '';
  };
  const pillOf = (t, base) => (!base ? '' : audioOf(t) || (base !== 'install' && t.status === 'running' ? 'work' : base));
  const statusOf = t => {
    const ids = [t.id].concat(members[t.id] || []);
    const cs = ids.flatMap(id => sessionCards(bundles[id], false));
    const asks = ids.reduce((n, id) => n + by(id), 0);
    const kind = c => (c.speaking ? c.under : c.tint);
    if (cs.some(c => kind(c) === 'install')) return 'install';
    if (cs.some(c => kind(c) !== 'read') || (asks && !cs.length)) return 'turn';
    if (cs.length) return 'read';
    if (ids.some(id => (b.section || {})[id] === 'your_turn')) return 'turn';
    if (sectionOf(b, t) === 'working' || t.status === 'running') return 'work';
    return (t.todos || []).length ? 'todo' : (recsBy[who(t.id)] || []).length ? 'recs' : '';
  };
  // ONLY PEOPLE ARE ROWS (2026-10-24 00:20, of "Torus
  // crossword grid" and "Higher leverage growth" as rows: the list is "ONLY
  // the persona sessions… nothing else as a top-level row"); a session that
  // is not a person shows only while it waits on him (`shown`). Every other
  // session — the topic chats from before people-only routing (10-22), a
  // scheduled job, an ended one — has NO row and no page: the "All sessions
  // · 850" line and the Legacy box that stood in for it one evening went
  // 2026-10-24 00:42 ("the footer that says 850 sessions goes… you don't
  // need any button for getting back to those sessions"). No "+ New session"
  // button in this column — it is on the toolbar, on every page
  // (2026-08-26). A module's own link is the last row, always a whole one,
  // drawn by that module when it is loaded.
  // THE PLAIN IDLE ARE EVERYONE ELSE, each person once (the desktop's
  // macItems): two to a line, the name over the role, at the foot.
  const people = (team || []).filter(t => person(t) && !nested(t));
  const live = threads.filter(t => !nested(t) && shown(t, sectionOf(b, t)));
  const liveIDs = new Set(live.map(t => t.id));
  const ranked = live.concat(people.filter(t => !liveIDs.has(t.id))).map((t, i) => {
    const base = statusOf(t), st = pillOf(t, base), at = st === 'speak' || st === 'wait' ? base : st;
    const fresh = newestCard([t.id].concat(members[t.id] || []).map(id => bundles[id]));
    return { t, i, st, at, own: base ? SIDE_PICK[base] : 99, tier: at ? SIDE_TIER[at] : 99, new: fresh };
  });
  // Each person once: their highest-status session by its own status (a
  // running one with a decision beats an idle one with a card to read), the
  // first in the hub's order (the newest) within one status. Then the rows
  // run by the pill each wears.
  ranked.sort((x, y) => x.own - y.own || x.i - y.i);
  const once = new Set();
  const firsts = ranked.filter(x => !once.has(who(x.t.id)) && once.add(who(x.t.id)));
  // Within a stack, the newest card first: the newest are the ones the
  // owner answers first, an older one is often kept for a later day.
  const rows = firsts.filter(x => x.at).sort((x, y) => x.tier - y.tier || y.new - x.new || x.i - y.i);
  const idle = firsts.filter(x => !x.at && person(x.t)).map(x => x.t);
  paint(list, `
    <div class="side-top">Your team</div>
    ${rows.map(x => card(x.t, x.st, x.at)).join('')}
    ${extra.join('')}
    ${idle.length ? `<div class="idle-grid">${idle.map(t => idleCellHTML(b, t, t.id === activeID)).join('')}</div>` : ''}
    ${(b.threads_total || threads.length || people.length || extra.some(Boolean)) ? '' : emptyHTML('No sessions yet.')}`);
}

// A module's whole rows on the list, after the people with a status and
// before the idle grid: each entry is `activeID => Promise<html>` (views/
// links.js pushes the links' rows), '' for none. One that fails draws nothing.
const listRows = [];

// The board's filing of a session (your_turn | working), else (a session
// newer than the last board) running → working.
const sectionOf = (b, t) => (b.section || {})[t.id] || (t.status === 'running' ? 'working' : '');

// How many lines a person's row draws before "N more" (the desktop's sideRows).
const SIDE_ROWS = 2;

// A row's status: its rank on the list, and its pill's class and word.
// (STATUS_PILL is the rec card's, in ui.js.) A person with only recs sits
// under the reads, over Working.
const SIDE_TIER = { install: 0, turn: 1, read: 2, recs: 3, work: 4, todo: 5 };
// Which of a person's sessions is their row: the recs are the person's, so
// every idle session of theirs wears them, and a running one must still win.
const SIDE_PICK = { ...SIDE_TIER, recs: 4.5 };
// Only Working wears a word: Install, Your turn, To read and Idle are already
// said by the cards under the name, and the side line keeps the status
// colour. A running row with an install card wears Working too.
const SIDE_PILL = { work: ['running', 'Working'] };

// One person on the list: three columns, the name, the role and the status
// pill, then its lines; the side line is the status colour, the open row
// tinted.
function sideRowHTML(t, o) {
  const href = `#/sessions/${encodeURIComponent(t.id)}${o.first ? '/' + encodeURIComponent(o.first) : ''}`;
  const failed = t.status !== 'running' && t.last_message_kind === 'error' && !isPauseText(t.last_message);
  return `
    <div class="side-row st-${o.status}${o.active ? ' on' : ''}" onclick="if(!event.target.closest('a'))location.hash='${escJS(href)}'">
      <div class="side-g3${t.role ? '' : ' norole'}"><a class="side-t${t.unread > 0 ? ' unread' : ''}" href="${esc(href)}">${mdInline(t.title || t.id, false)}</a>${t.role ? `<span class="side-role">${esc(t.role)}</span>` : ''}<span class="side-st">${o.pill || ''}</span></div>
      ${failed ? `<div class="side-err wrap2">${failedPreview(t.last_message)}</div>` : ''}
      ${o.items || ''}
    </div>`;
}

// The small speaker the card being spoken wears instead of its dot, the size
// of the dots, green like the row's edge and pill whatever the card's kind.
const SPEAKER_SVG = '<svg class="side-spk" viewBox="0 0 16 16" aria-label="speaking"><path d="M1.5 5.75h2.6L7.6 2.9v10.2L4.1 10.25H1.5z" fill="currentColor"/><path d="M10 5.4a3.6 3.6 0 0 1 0 5.2M12.3 3.3a6.6 6.6 0 0 1 0 9.4" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>';

// One line under a name: a dot in the card's colour (red do, blue read, teal
// install, grey in hand) and its whole title; a running job is grey with its
// bar while it has a count.
function sideItemHTML(c) {
  const tone = c.speaking ? 'speaking' : c.tint || '';
  const mark = c.speaking ? SPEAKER_SVG : '<span class="side-dot"></span>';
  return `<a class="side-item ${tone}${c.job ? ' job' : ''}" href="${esc(c.href)}"><span class="side-mark">${mark}</span><span class="side-tt">${mdInline(c.title, false)}</span></a>`
    + (c.job && c.job.total > 0 ? `<div class="side-bar">${taskBarHTML(c.job)}</div>` : '');
}

// A session's to-do list under its cards, apart from them: a hollow grey dot
// and the task, a waiting one grey with what it waits on. The newest two,
// then "N more" opens the rest in place, as the cards fold.
function sideTodosHTML(t, href) {
  const all = [...(t.todos || [])].sort((x, y) => Number(y.id) - Number(x.id));
  if (!all.length) return '';
  const ds = todosOpen.has(t.id) ? all : all.slice(0, SIDE_ROWS);
  const more = all.length > ds.length ? `<a class="side-more" href="#" onclick="event.preventDefault();toggleMoreTodos('${escJS(t.id)}')">${all.length - ds.length} more</a>` : '';
  return `<div class="side-todos">${ds.map(d => {
    const wait = d.state === 'waiting';
    return `<a class="side-item todo${wait ? ' wait' : ''}" href="${esc(href)}"><span class="side-mark"><span class="side-dot"></span></span><span class="side-tt">${mdInline(d.text, false)}${wait ? ` · ${d.note ? mdInline(d.note, false) : 'waiting'}` : ''}</span></a>`;
  }).join('')}${more}</div>`;
}

// The one audio pill by a name, one state at a time: green speaking, else
// orange "Waiting" (the hub's "Waiting to speak" would make the list's one
// pill width too wide).
function audioSlotHTML(b, t) {
  const ps = ((b && b.pills) || {})[t.id] || [];
  const p = ps.find(x => x.tone === 'speaking') || ps.find(x => x.tone === 'waiting');
  return p ? `<span class="side-audio">${livePillsHTML([p.tone === 'waiting' ? { ...p, word: 'Waiting' } : p])}</span>` : '';
}

// A person's open recs, the lowest lines, under the to-dos: a violet dot and
// the title; it opens the chat, where the rec is its card.
function sideRecsHTML(rs, href) {
  return (rs || []).map(r => `<a class="side-item rec" href="${esc(href)}"><span class="side-mark"><span class="side-dot"></span></span><span class="side-tt">${mdInline(r.title, false)}</span></a>`).join('');
}

// An idle person: the name (its audio pill beside it) over the role.
function idleCellHTML(b, t, on) {
  return `<a class="idle-cell${on ? ' on' : ''}" href="#/sessions/${encodeURIComponent(t.id)}"><span class="side-name"><strong>${esc(t.title)}</strong>${audioSlotHTML(b, t)}</span>${t.role ? `<span class="side-role">${esc(t.role)}</span>` : ''}</a>`;
}

// A session's open cards in the board's own order: approvals (the session is
// stopped on them), then its asks as the hub sorted them, then the owner's
// dated steps that sit in this chat (`steps`, the calendar's). An answered
// ask is never here: the board drops it (2026-09-20). `tint` is the card's
// class: '' do (red), read, install, paused, err-card.
// THE CARD BEING SPOKEN is `speaking` and keeps its own class in `under`
// (the desktop's SessionCell.cells): the ask the hub marks, else — a replay
// holds the session's floor, not the card's — its first card with a line.
function sessionCards(bundle, floor) {
  if (!bundle) return [];
  const acts = (bundle.actions || []).map(a => ({ id: a.id, title: a.title, tint: '' }));
  const voiced = ((bundle.asks || []).find(a => a.speaking) || (floor ? (bundle.asks || []).find(a => a.said) : null) || {}).id;
  const asks = (bundle.asks || []).concat(bundle.steps || []).map(a => {
    const k = a.kind, paused = k === 'error' && !!a.resumes_at;
    const tint = k === 'read' ? 'read' : k === 'install' ? 'install' : paused ? 'paused' : k === 'error' ? 'err-card' : '';
    if (voiced && a.id === voiced) return { id: a.id, title: a.title, tint: 'speaking', under: tint, speaking: true };
    return { id: a.id, title: a.title, tint };
  });
  return acts.concat(asks);
}
// When the newest open card of these bundles was raised (ms; 0 for none).
function newestCard(bundles) {
  let n = 0;
  for (const b of bundles) {
    for (const c of b ? [...(b.actions || []), ...(b.asks || []), ...(b.steps || [])] : []) n = Math.max(n, +new Date(c.created_at) || 0);
  }
  return n;
}
// "N MORE" OPENS THE REST IN PLACE (2026-10-18 00:43: "could be able to
// expand to get to the previous action items"). Kept per session across the
// list's repaints.
const moreOpen = new Set();
let listSide = '';
function toggleMoreCards(id) {
  if (!moreOpen.delete(id)) moreOpen.add(id);
  drawList(listSide, true);
}
const todosOpen = new Set();
function toggleMoreTodos(id) {
  if (!todosOpen.delete(id)) todosOpen.add(id);
  drawList(listSide, true);
}

// A session's running jobs as row lines (mock B, 2026-11-05): the actions
// the hub runs for it and its helpers, reply sent or not.
const jobCells = t => liveTasks(t).map(k => ({ id: 'job:' + (k.id || k.description), title: k.description || 'helper', job: k }));
// Whether the session's card is being spoken (board pills, 2026-09-25).
const speakingOn = (b, id) => ((b.pills || {})[id] || []).some(p => p.tone === 'speaking');

// (The All sessions page — `#/sessions/all`, every session as a table of
// fifty, a find box, 2026-09-20 to 2026-10-24 — is gone: drawSessions.)

// A session's capsules, in the hub's order and words (board `pills`, else the
// thread's own `pill`): "running" + "2 for you", "1 to read" + "1 to
// install", "done". The tone is the pill's class; `idle` has none.
const PILL_CLASS = { needs: 'needs', read: 'read', install: 'install', running: 'running', done: 'done', waiting: 'waiting' };

// The open chat's head: the same pills, but the live ones are the controls
// (2026-09-28, once Check in and Archive left the head: "maybe if you
// scroll over running it should change to stop? and if you scroll over
// speaking you can make it stop speaking"). Hovered, "running" reads Stop
// and stops the turn; "speaking" / "waiting to speak" read Stop too and
// hush the line — the card stays (headHush); the tooltip says Stop speaking.
// The pill is sized by the wider of its word and its hover word, so the hover
// word is never longer than the word: with "Stop speaking" under it, a
// resting "speaking" sat in a pill twice its size (2026-09-30, "speaking
// cell too wide on top bar when clicking into session").
const HEAD_ACT = {
  running: ['Stop', "threadAct('stop')", 'Stop'],
  speaking: ['Stop', 'headHush()', 'Stop speaking'],
  waiting: ['Stop', 'headHush()', 'Stop speaking'],
};
function headPills(b, t) {
  const pills = (b && b.pills || {})[t.id] || (t.pill ? [t.pill] : null)
    || (t.status === 'running' ? [{ tone: 'running', word: 'running' }] : null);
  if (!pills) return statusPill(t.status);
  // No "speaking" in the head: the card and the Sessions row already carry
  // it. ThreadDetail.macHeadPills drops it the same way.
  return pills.filter(p => p.tone !== 'speaking').map(p => {
    const act = HEAD_ACT[p.tone];
    if (!act) return pill(p.word, PILL_CLASS[p.tone]);
    const dot = p.tone === 'waiting' ? '<span class="dot"></span>' : '<span class="dot pulse"></span>';
    return `<button class="pill ${p.tone} pill-act" onclick="${act[1]}" title="${esc(act[2])}"><span class="w">${dot}${esc(p.word)}</span><span class="h"><span class="dot"></span>${esc(act[0])}</span></button>`;
  }).join('');
}
// Stop what this session is saying: a replay playing in any console window
// (sayHush + the one-voice broadcast, and the hub's "speaking" mark ended),
// and every open card of it that has a line — hushed on the hub, which cuts
// the Mac's voice mid-line and drops a queued one (POST /voice/hush). Cards
// already heard are unaffected; nothing is dismissed.
function headHush() {
  if (typeof sayHush === 'function') sayHush();
  if (typeof winSend === 'function') winSend('say', {});
  const cards = new Set([...document.querySelectorAll('#msgs .ask .say-btn[data-ref]')].map(e => e.dataset.ref));
  toast('stopped speaking');
  hushVoice(chatState.id, [...cards], true);
}

// The open chat's head wears the same pills as its row, and they move on
// their own — "waiting to speak" → "speaking" → nothing — without a message,
// a card or a status change, so the head is repainted IN PLACE by every
// refresh: the chat's own (refreshThread, whose full redraw is gated on the
// structure changing) and the list's (drawList, which holds the board the
// live loop just loaded, while the chat's `board` may be a beat older). Until
// 2026-09-26 the head kept the pills of its last full redraw: a card said at
// 01:04 read "waiting to speak · running" in the head for as long as the
// chat stayed open, while its row on the left had long gone quiet (
// "that waiting to speak stuck there even after the recording had stopped
// playing and the word speaking had went away from the tab on the left").
// A change of those pills also rereads the chat, so a card's own "Waiting to
// speak" moves with its row (refreshThread's askKey carries the mark).
function paintChatPills(t) {
  const el = document.getElementById('chat-pills');
  if (!el || !t || chatState.id !== t.id) return;
  const html = headPills(board, t);
  const was = chatState.pillsHTML;
  if (html === was && chatState.pillsFor === t.id) return;
  const moved = chatState.pillsFor === t.id;
  chatState.pillsHTML = html; chatState.pillsFor = t.id;
  el.innerHTML = html;
  if (moved) refreshThread(t.id).catch(() => {});
}

// The open chat's own change feed: one parked GET /changes?thread= at a time,
// so a streaming turn's steps land as they happen and a quiet chat costs one
// request every 25 s. It ends when the chat, the route or the tab goes away;
// coming back to the tab starts it again (the page's `wake`).
function watchThread(id) {
  const gen = route.gen;
  const token = chatState.watch = (chatState.watch || 0) + 1;
  return longPoll({
    query: '&thread=' + encodeURIComponent(id),
    alive: () => chatState.id === id && route.gen === gen && chatState.watch === token && !document.hidden,
    onChange: () => refreshThread(id).catch(() => {}),
    backoff: () => { const el = document.getElementById('chat'); return el && el.dataset.status === 'running' ? 3000 : 15000; },
    // The first answer is the baseline, and a change that landed between
    // the opening draw and it is already inside it — so it refreshes too.
    // Until 2026-09-26 it didn't: a turn that ended ~1 s after he opened it
    // kept "starting…" and a Stop button forever, and Stop said "thread is
    // not running" ("im trying to kill this thread and its not working").
    baseline: true,
  });
}

// A cadence in words: "weekly@Mon 09:00" → "weekly Mon 09:00".
function cadenceWords(s) { return (s || '').replace('@', ' '); }
// A standing wake is ONE pill, its period and its next minute
// (2026-10-23, circling "weekly Wed 09:30" beside "next Wed 9:30 AM": "2
// bubbles that kind of were redundant"): "weekly · next Wed 9:30 AM". The
// phone's cadenceNext (Format.swift) says the same.
function cadenceNext(s, next) { return (s || '').split('@')[0] + ' · next ' + next; }

// A new session takes files too (2026-08-23: "i cant include an image
// with new sessions"): the phone can start a thread from a photo, so the
// laptop — where the screenshot usually is — has to as well. Same lane as the
// chat composer: upload as observations first, pass the blob refs.
// The page the open composer belongs to (places.js), or null when he did not
// come here from a page. Read again by createSession(), which puts it in words
// at the top of the first message.
let newPlace = null;
// What the empty transcript says (2026-09-17: the old line — the route,
// the hash and the files that draw the page, i.e. placeBlock() in words —
// "isn't really appealing… I don't really understand it. Can literally say
// something like 'Ready when you are.'"). The place still goes with the
// message (createSession); the transcript just no longer prints it. Same two
// lines on the phone (NewThreadSheet.swift).
const HELLO = 'Ready when you are.';
const PLACE_RIDES_ALONG = 'The page you came from goes with your message.';
// A NEW SESSION IS AN EMPTY CHAT (2026-09-17: "the new session page can
// just sort of be equal to a new chat page… I'm never going to add the link
// to the goal myself. I'm never going to add a checkback time by myself. I'm
// just going to say it in the prompt"). Same head, same transcript pane, same
// composer box as an open session — the transcript just has nothing in it
// yet. The goal and the cadence are the session's to infer from his words
// (DESIGN.md: "Goals are inferred by the agent… follow-through is the
// agent's call"), so the two selects that asked him for them are gone.
// Since 2026-09-17 it is also what `#/sessions` shows with no session open
// (drawSessions) — the one chat surface, empty until he types.
async function newSession() {
  const gen = route.gen;
  const view = document.getElementById('chat');
  if (!view || gen !== route.gen) return;
  chatState.id = null;
  newSending = 0;
  composerReset('new');
  clearDraft('new');
  // Only a press of "+ New session" carries a place; landing on #/sessions any
  // other way (the nav tab, a bookmark, a back button) carries none, and must
  // not inherit the last one. That press is also the one time a narrow
  // window swaps the list for the chat — the same swap opening a session does.
  newPlace = pendingPlace; pendingPlace = null;
  newAbout = pendingAbout; pendingAbout = null;
  if (newPlace) {
    const list = document.getElementById('list');
    if (list) list.classList.add('hide-narrow');
    view.classList.remove('hide-narrow');
  }
  view.innerHTML = `
    <div class="chat-head">
      <button class="sm narrow-only" onclick="showList()">←</button>
      <div class="grow" style="min-width:0">
        <div class="trunc"><strong>${newPlace ? 'Session from this screen' : 'New session'}</strong></div>
        <div class="small muted trunc" id="new-start" hidden></div>
      </div>
    </div>
    <div class="msgs" id="msgs">
      <div class="hello">
        <div class="hello-line">${HELLO}</div>
        ${newAbout ? aboutTagHTML(newAbout) : newPlace ? `<div class="small muted">${PLACE_RIDES_ALONG}</div>` : ''}
        <div class="working small muted" id="new-sending" hidden></div>
      </div>
    </div>
    <div class="composer-wrap">${composerHTML('new', newComposerSpec())}</div>`;
  wireComposer('new');
  wireDrop(document.getElementById('msgs'), 'new');
  const box = document.getElementById('c-new-draft');
  if (box) box.focus();
  // A picture of the page he pressed the button on, taken before the router
  // replaced it. Uploaded in the background: he can type while it lands.
  if (pendingShot) {
    const p = pendingShot; pendingShot = null;
    p.then(f => { if (f && document.getElementById('c-new-draft')) uploadFiles([f], 'new'); });
  }
  // "Starts on <model>" comes from /spend/quota, which reads every transcript
  // and, right after a hub restart, took 6.6 s and then 23.5 s (2026-09-25,
  // "it took like a long time and just kind of hung here silently").
  // This pane used to wait on it before drawing anything — the box, the
  // hello, the snap's upload. Nothing waits on it now: the line lands when
  // the answer does, or never.
  get('/spend/quota').then(quota => {
    const line = document.getElementById('new-start');
    if (!line || gen !== route.gen || !quota || !quota.next_model) return;
    line.textContent = `Starts on ${modelShort(quota.next_model)}${quota.next_reason ? ' — ' + quota.next_reason : ''}`;
    line.hidden = false;
  }).catch(() => {});
}

// A narrow window shows one pane at a time; the empty chat's ← is the way
// back to the list there (a wide window shows both, and hides the button).
function showList() {
  const list = document.getElementById('list'), chat = document.getElementById('chat');
  if (list) list.classList.remove('hide-narrow');
  if (chat) chat.classList.add('hide-narrow');
}

// The empty chat's box: no card to answer, no route (there is no "this
// session" yet, and "later" is a thing he says in the message), one Send.
function newComposerSpec() {
  return {
    // The phone's NewThreadSheet words: with something attached the words
    // are optional, and say what is attached.
    placeholder: () => {
      if (newAbout) return 'What about this? (or just send)';
      const cs = drafts.new || [];
      if (!cs.length) return 'What do you want done?';
      if (newPlace) return 'About this screen (optional)';
      return cs.some(c => c.url) ? 'About these photos (optional)' : 'What to do with it? (optional)';
    },
    targets: [], when: false,
    sendLabel: 'Start session',
    send: createSession,
  };
}

// ---- new session from anywhere ----
// The toolbar button, on every route (2026-08-26). It does what the
// phone's in-app snap does: whatever he is looking at goes with the message,
// so "this number is wrong" needs no explaining of which number.
let pendingShot = null, pendingPlace = null;
async function startSessionHere() {
  const btn = document.getElementById('navnew');
  // innerHTML, not textContent: the label is "+ New" plus a span the narrow
  // bar hides (app.css .tight), and it has to come back whole.
  const label = btn ? btn.innerHTML : '';
  if (btn) { btn.disabled = true; btn.textContent = 'Snapping…'; }
  // Where he is, in words, read at the same instant as the picture and sent
  // as TEXT above his message (places.js): a screenshot alone made the session
  // guess which file drew the thing he is annoyed about (2026-08-29).
  // Independent of the snap on purpose — the picture is best-effort, this is
  // four lines that always land.
  pendingPlace = placeNow();
  // Capture BEFORE navigating — one frame later this page is gone.
  pendingShot = snapPage().catch(e => { console.warn('snapshot failed', e); return null; });
  pendingShot.finally(() => { if (btn) { btn.disabled = false; btn.innerHTML = label; } });
  // The empty chat is `#/sessions` itself; already there (no session open)
  // means a fresh box and a fresh shot, since the hash would not change.
  const here = location.hash.replace(/^#\/?/, '').replace(/\/+$/, '');
  if (here === 'sessions' || here === '') await newSession();
  else location.hash = '#/sessions';
}

// A picture of the console, taken by the console. There is no camera on a
// laptop tab and `getDisplayMedia` would put an OS picker in front of every
// click, so the page draws ITSELF: the live DOM is cloned into an
// `<svg><foreignObject>`, the stylesheet is inlined (a <link> never loads
// inside an SVG-as-image, and neither does an <img src>, so same-origin
// pictures are refetched as data URLs), and the result is rasterised on a
// canvas at 2×. Best effort by design — a session that starts without the
// picture is still a session, so every failure path returns null.
async function snapPage(crop) {
  // Named for the page being photographed, read now — by the time the canvas
  // has the pixels the router has already moved on to the composer.
  const route = (location.hash.replace(/^#\/?/, '') || 'sessions').replace(/[^a-z0-9]+/gi, '-');
  const w = Math.max(320, Math.min(document.documentElement.clientWidth || 1400, 2000));
  const h = Math.max(240, Math.min(document.documentElement.clientHeight || 900, 2000));
  const clone = document.documentElement.cloneNode(true);
  clone.setAttribute('xmlns', 'http://www.w3.org/1999/xhtml');

  // Scroll offsets do not survive a clone: a list scrolled halfway down would
  // photograph from its top, which is not what he is looking at. Pair the two
  // trees (same order, both static) and slide each scrolled box's contents.
  const orig = document.documentElement.querySelectorAll('*');
  const copies = clone.querySelectorAll('*');
  const pairs = [];
  for (let i = 0; i < orig.length && i < copies.length; i++) pairs.push([orig[i], copies[i]]);

  // A picture keeps the box it has on screen whether or not it loads in the
  // copy — a thumbnail that collapses to nothing moves everything under it.
  for (const [o, c] of pairs) {
    if (o.tagName !== 'IMG') continue;
    const r = o.getBoundingClientRect();
    if (r.width && r.height) { c.style.width = r.width + 'px'; c.style.height = r.height + 'px'; }
  }

  for (const [o, c] of pairs) {
    if (!o.scrollTop && !o.scrollLeft) continue;
    const shift = document.createElement('div');
    let top = -o.scrollTop;
    // The copy never lays out exactly like the page, and `-scrollTop` adds up
    // every difference above the fold: a long chat sat 60,000px down came out
    // as an EMPTY pane, its last bubbles a screen above the frame
    // (2026-09-20). So a block box drops the rows that are off screen and is
    // placed by its first visible row, measured on the live page — nothing
    // above the frame is left to drift, and the SVG is a fraction of the size.
    const kids = [...o.children], ckids = [...c.children];
    if (o.scrollTop && getComputedStyle(o).display === 'block' && kids.length === ckids.length) {
      const box = o.getBoundingClientRect();
      let first = -1, firstTop = 0;
      kids.forEach((k, j) => {
        const r = k.getBoundingClientRect();
        if (!r.height && !r.width) return;
        if (r.bottom < box.top || r.top > box.bottom) ckids[j].remove();
        else if (first < 0) { first = j; firstTop = r.top; }
      });
      if (first >= 0) {
        const cs = getComputedStyle(o);
        const natural = o.clientTop + (parseFloat(cs.paddingTop) || 0) + (parseFloat(getComputedStyle(kids[first]).marginTop) || 0);
        top = firstTop - box.top - natural;
        // flow-root: the row's own margin stays inside, so `natural` is exact.
        shift.style.display = 'flow-root';
      }
    }
    shift.style.marginTop = top + 'px';
    shift.style.marginLeft = -o.scrollLeft + 'px';
    while (c.firstChild) shift.appendChild(c.firstChild);
    c.appendChild(shift);
    c.style.overflow = 'hidden';
  }
  clone.querySelectorAll('script, link, .lightbox, #toast').forEach(n => n.remove());

  // Same-origin pictures (chips, chat attachments) as data URLs; anything
  // that will not come back is drawn as an empty box of the same size rather
  // than a broken icon — removing it would move the rows under it.
  const BLANK = 'data:image/gif;base64,R0lGODlhAQABAAAAACH5BAEKAAEALAAAAAABAAEAAAICTAEAOw==';
  await Promise.all([...clone.querySelectorAll('img')].map(async (im, n) => {
    const src = im.getAttribute('src') || '';
    if (src.startsWith('data:')) return;
    try {
      if (n >= 24) throw new Error('past the cap');
      const r = await fetch(src, { credentials: 'same-origin' });
      if (!r.ok) throw new Error('HTTP ' + r.status);
      const b = await r.blob();
      im.setAttribute('src', await new Promise((res, rej) => {
        const fr = new FileReader(); fr.onload = () => res(fr.result); fr.onerror = rej; fr.readAsDataURL(b);
      }));
    } catch { im.setAttribute('src', BLANK); im.removeAttribute('srcset'); }
  }));

  const css = [...document.styleSheets].map(s => {
    try { return [...s.cssRules].map(r => r.cssText).join('\n'); } catch { return ''; }
  }).join('\n');
  const head = clone.querySelector('head') || clone;
  const style = document.createElement('style');
  style.textContent = css;
  head.appendChild(style);

  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}">` +
    `<foreignObject x="0" y="0" width="${w}" height="${h}">` +
    new XMLSerializer().serializeToString(clone) + '</foreignObject></svg>';
  const img = new Image();
  await new Promise((res, rej) => {
    img.onload = res;
    img.onerror = () => rej(new Error('the page would not render into an image'));
    img.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg);
  });
  const scale = 2;
  const canvas = document.createElement('canvas');
  canvas.width = w * scale; canvas.height = h * scale;
  const ctx = canvas.getContext('2d');
  ctx.scale(scale, scale);
  // The body's own background is painted by the CSS above, but a transparent
  // PNG on a dark viewer would swallow the text.
  ctx.fillStyle = getComputedStyle(document.body).backgroundColor || '#fff';
  ctx.fillRect(0, 0, w, h);
  ctx.drawImage(img, 0, 0, w, h);
  let out = canvas;
  if (crop) {
    // One component (Chat about this): its box with a little air, as the
    // desktop's cropOfScreen does, so the card's own edges show.
    const x = Math.max(0, crop.left - 10), y = Math.max(0, crop.top - 10);
    const cw = Math.min(w, crop.right + 10) - x, ch = Math.min(h, crop.bottom + 10) - y;
    if (cw <= 16 || ch <= 16) return null;
    out = document.createElement('canvas');
    out.width = cw * scale; out.height = ch * scale;
    out.getContext('2d').drawImage(canvas, x * scale, y * scale, cw * scale, ch * scale, 0, 0, cw * scale, ch * scale);
  }
  const blob = await new Promise(res => out.toBlob(res, 'image/png'));
  if (!blob) return null;
  return new File([blob], `console-${route}${crop ? '-component' : ''}.png`, { type: 'image/png' });
}

// The composer's `send` for the empty chat (composer.js checked the words,
// the pictures and that every upload landed). The route, the URL and the
// files that draw it go in ABOVE what he typed, so the session can grep for
// the thing in the picture instead of guessing. Then the chat IS that
// session: the router opens it, and his message is its first bubble.
// newSending = a first message on its way to the hub (Start session), from
// its POST: the empty chat counts "sending · N s" under the greeting until
// the session opens. paintNewSending draws it.
let newSending = 0;
function newSendingSince() {
  return newSending;
}
function paintNewSending() {
  const el = document.getElementById('new-sending');
  if (!el) return;
  sinceWake();
  const since = newSendingSince();
  el.hidden = !since;
  if (since && !el.querySelector('.since')) el.innerHTML = `<span class="dot pulse"></span> sending · ${sinceHTML(since)}`;
}
async function createSession(p) {
  const prompt = newAbout ? aboutPrompt(newAbout, p.text, newPlace)
    : newPlace ? placeBlock(newPlace) + '\n\n' + p.text : p.text;
  newSending = Date.now();
  paintNewSending();
  // via: the hub stamps the message with the minute and the trail query, so
  // the session pulls what he was doing from the log (never pasted here).
  let t;
  try {
    t = await post('/threads', { prompt, attachments: p.refs, via: 'console' });
  } finally {
    newSending = 0;
    paintNewSending();
  }
  // Only once the hub took it: a failed Send keeps what it was about for the
  // retry, as the box keeps its words.
  newAbout = null;
  location.hash = '#/sessions/' + encodeURIComponent(t.id);
}

// ---- one session ----
// `open` remembers which activity blocks and which steps are expanded across
// re-renders: the chat is re-drawn from innerHTML on every change, so any
// state living in the DOM (a <details> the user opened) would snap shut every
// few seconds while a run streams.
// focus = an ask id from the URL to scroll to and flash on the first draw.
// focusAct = that card read on its own when it is an action (see refreshThread).
// send = where the composer's next message goes (prompts engine phase 3):
// this session or a new one, now or at a time — and `re`, the card it
// answers, when Respond armed one (see armReply). It lives here rather than
// in the DOM for the same reason as `open` — the chat redraws every 5s.
// recs = this session's recommendations as last drawn (their cards arm the
// composer by id, and re-reading a rec from the hub for that is a round trip).
// cards = every ask and approval of this session by ref ("ask:<id>"): a
// reply line names an approval by it, and an armed card is redrawn from it.
// sendingSince/sendingAfter = a message of his on its way INTO this chat
// (Send, now): when it left, and the newest
// message id held then — his message landing after it ends the count.
// thread/running = the session as last read, so a Send can repaint the
// working line at once; liveSince = when the turn in flight was started, for
// its "starting · N s" until the first tool call.
// full = the whole conversation is drawn (the toggle is the name); upcoming =
// its Coming up page instead (chatTabsHTML); shown = how many of the newest
// messages the full chat draws (CHAT_WINDOW, more per Show earlier). full
// false, the default every time a chat opens, draws only the cards still open.
// liveRun = the run id of the turn in flight; chain = its tool chain, loaded
// only while open (his click on the working line's count, chainHTML).
const newChain = () => ({ open: false, run: '', evs: [], first: 0, last: 0, loaded: false, all: false, busy: false, me: false, subs: {} });
const chatState = { id: null, lastMsgID: 0, lastAsks: '', lastActs: '', lastPrompts: '', lastRecs: '', recs: [], cards: {}, actIDs: '', open: new Map(), focus: '', focusAct: undefined, send: { target: 'this', when: 'now', at: '', re: null }, sendingSince: 0, sendingAfter: 0, thread: null, running: false, liveSince: 0, liveRun: '', chain: newChain(), costs: {}, full: false };
// Attachment drafts by box: 'chat', 'new', and one 'rec:<id>' per note box
// on the Recs page (2026-08-28: "our normal chat sessions thing is very
// heavily image-based… I already have this, and I want to include a
// screenshot" — the rec box takes a paste or a drop like the composer).
// draftThread names the session an upload is filed against, for boxes that
// are not the chat. Both live in composer.js now — every box on the console
// keeps its pictures the same way.
// A card answered from OUTSIDE its session (the Your-turn stack): Respond
// routes to the session and leaves the ask here for openThread to pick up.
let armedReply = null;

async function openThread(id, focus) {
  // The same session again (a click on one of its card lines in the list):
  // the words and pictures in its box stay.
  const same = chatState.id === id;
  if (!same) chatState.about = null;
  chatState.id = id; chatState.lastMsgID = 0; chatState.lastActs = ''; chatState.open = new Map();
  chatState.focus = focus || ''; chatState.focusAct = undefined; chatState.actIDs = ''; chatState.lastPrompts = ''; chatState.lastRecs = '';
  chatState.lastAsks = ''; chatState.cards = {}; chatState.full = false; chatState.upcoming = false; chatState.shown = 0; chatState.chain = newChain(); chatState.liveRun = '';
  // The chat's composer state IS chatState.send (composer.js keeps it across
  // the 5s redraws); a new session starts it empty.
  chatState.send = same ? composerState('chat') : composerReset('chat');
  // An ask carried over from another page (openRespond), or a ready-made
  // strip entry (openApprove: a calendar row's Approve/Deny).
  if (armedReply && armedReply.thread_id === id) chatState.send.re = armedReply.re;
  armedReply = null;
  if (!same) clearDraft('chat');
  const el = document.getElementById('chat');
  // The board's copy of this session's open cards stands in while the
  // thread's own reads land (the phone's seedCards), so a card he opened the
  // chat to answer is there at once.
  const s = ((board && board.sessions) || []).find(x => x.id === id);
  const seed = s ? (s.actions || []).map(chatActionHTML).join('') + (s.asks || []).map(chatAskHTML).join('') : '';
  el.innerHTML = `<div class="chat-head"><span class="muted">Loading…</span></div><div class="msgs" id="msgs">${seed}</div>`;
  el.dataset.thread = ''; // not drawn yet (refreshThread's anchor)
  await refreshThread(id, true);
  // Opening a chat reads it, as on the phone: its title stops being bold.
  post(`/threads/${id}/read`).catch(() => {});
}

// Conversational order, not timestamp order — same rule as the app
// (ThreadDetail.ordered): a message the owner sends mid-run is stored before that
// run's reply but is really the next turn. Each turn (one run id) draws as one
// piece — starter → cards → reply — and turns follow in the order they
// STARTED (the ts of the run's earliest message), a key that never moves.
// Keying a run by its latest message (until 2026-09-23) put a turn with no
// reply yet above the previous turn whose reply landed a second later.
// The starters of the turn in flight: no reply yet, and no later turn has been
// answered. A turn that died unanswered (a plan limit) stays reply-less for
// good, so "no reply" alone brought Tuesday's relay and limit note back every
// time the session next worked (2026-10-30 13:06: "two of these are
// from Tuesday"). Same rule as the phone's inFlightStarters (ThreadDetail.swift).
function liveStarterMsgs(ordered) {
  const start = {}, replied = new Set();
  for (const m of ordered) {
    if (!m.run_id) continue;
    // As times, not strings: the hub drops a whole second's ".000", and
    // "...:05Z" sorts after "...:05.2Z" as text.
    const ts = +new Date(m.ts);
    if (!(m.run_id in start) || ts < start[m.run_id]) start[m.run_id] = ts;
    if (m.role === 'claude' || m.kind === 'error') replied.add(m.run_id);
  }
  let answered = 0;
  for (const r of replied) if (start[r] > answered) answered = start[r];
  return ordered.filter(m => m.run_id && m.role !== 'claude' && !replied.has(m.run_id) && start[m.run_id] > answered);
}

function orderedMsgs(msgs) {
  const runStart = {};
  for (const m of msgs) if (m.run_id) runStart[m.run_id] = Math.min(runStart[m.run_id] || Infinity, +new Date(m.ts));
  const key = m => (m.run_id && runStart[m.run_id]) || +new Date(m.ts);
  return msgs.slice().sort((a, b) => key(a) - key(b) || +new Date(a.ts) - +new Date(b.ts) || a.id - b.id);
}

async function refreshThread(id, first) {
  if (chatState.id !== id) return;
  const gen = route.gen;
  const [t, msgs, asks, allActs, queued, recPage] = await Promise.all([
    get('/threads/' + id), get(`/threads/${id}/messages?limit=200`),
    get(`/asks?state=all&thread=${id}`).catch(() => []),
    // Every state: a closed proposal folds to its row where it was.
    get(`/actions?state=&thread=${encodeURIComponent(id)}&limit=500`).catch(() => []),
    // This session's own future: what it will be told, and when — by the owner or
    // by itself (a self-prompt checking back on a step). Phase 3 replaced the
    // single "next run" line with the whole queue.
    get(`/prompts?state=queued&thread=${id}`).catch(() => []),
    // The recs this session filed, each with the reply it was filed in
    // (message_id): they are cells of the chat too (2026-08-28).
    get(`/recs?status=all&thread=${id}`).catch(() => ({ recs: [] })),
  ]);
  const recs = (recPage && recPage.recs) || [];
  const el = document.getElementById('chat');
  if (!el || chatState.id !== id || gen !== route.gen) return;
  // This session's approvals, drawn as cards in the conversation like its
  // asks (see actionHTML): pending ones with their buttons, decided and
  // dismissed ones folded to their row (2026-09-30: "where is the
  // approval cell here?"). Deciding one changes its state without a new
  // message, so it is part of "did the structure change".
  const acts = (allActs || []).filter(a => a.thread_id === id);
  // The deep-linked card (#/sessions/<thread>/<id>) is read on its own, once
  // per change of the list: it finds an action the list no longer has
  // (reached from a calendar row), so the chat still shows it. A focus that
  // is an ask id 404s here, and that is the end of it.
  const ids = acts.map(a => a.id).join(',');
  if (ids !== chatState.actIDs) { chatState.actIDs = ids; chatState.focusAct = undefined; }
  if (chatState.focus && chatState.focusAct === undefined) {
    const got = await get('/actions/' + encodeURIComponent(chatState.focus)).catch(() => null);
    // Another session was opened meanwhile: this answer is not its card.
    if (chatState.id !== id || gen !== route.gen) return;
    chatState.focusAct = got;
  }
  const fa = chatState.focusAct;
  if (fa && fa.thread_id === id) {
    const i = acts.findIndex(a => a.id === fa.id);
    if (i >= 0) acts[i] = fa; else acts.push(fa);
  }
  const actKey = acts.map(a => a.id + ':' + (a.state || '') + (a.waiting_to_speak ? ':w' : '') + (a.speaking ? ':s' : '')).join(',');
  chatState.cards = {};
  for (const a of (asks || [])) chatState.cards['ask:' + a.id] = a;
  for (const a of acts) chatState.cards['action:' + a.id] = a;

  const msgsEl = document.getElementById('msgs');
  // No anchor until this chat has been drawn once: openThread's seeded cards
  // have ids too, and holding one in place kept the chat off its newest
  // message.
  const anchor = el.dataset.thread === id ? chatAnchor(msgsEl) : null;
  const ordered = orderedMsgs(msgs);
  const newest = msgs.length ? Math.max(...msgs.map(m => m.id)) : 0;
  const running = t.status === 'running';
  chatState.thread = t; chatState.running = running;
  // The turn in flight = the newest starter whose reply has not landed: its
  // ts is where "starting · N s" counts from.
  const starters = running ? liveStarterMsgs(ordered) : [];
  const live = starters[starters.length - 1] || null;
  chatState.liveSince = live ? Date.parse(live.ts) : 0;
  chatState.liveRun = (live && live.run_id) || '';
  // His message landed: the "sending · N s" count is over (a Send that never
  // lands stops counting after five minutes rather than forever).
  if (chatState.sendingSince && (msgs.some(m => m.role === OWNER && m.id > chatState.sendingAfter) || Date.now() - chatState.sendingSince > 300000)) {
    chatState.sendingSince = 0;
  }
  const promptKey = (queued || []).map(p => p.id).join(',');
  // A card raised mid-turn changes the chat without a new message: it must
  // redraw the moment the hub has it, not when the turn ends.
  // …and so does its "Waiting to speak" mark, which flips with no change of
  // state (2026-09-28: the card kept "Waiting to speak" while its row said
  // speaking, until a reload).
  // updated_at: a tick from the phone or a session (`lifectl ask <id> tick`)
  // only rewrites the detail, and the open console kept the old box.
  const askKey = (asks || []).map(a => a.id + ':' + a.state + ':' + (a.message_id || 0) + ':' + (a.updated_at || '') + (a.waiting_to_speak ? ':w' : '') + (a.speaking ? ':s' : '')).join(',');
  // A rec changes without a message when he decides it (from the Recs page
  // or this card), and moves under its reply when that lands.
  const recKey = recs.map(r => r.id + ':' + r.status + ':' + (r.message_id || 0) + ':' + (r.updated_at || '')).join(',');
  const structural = first || newest !== chatState.lastMsgID || el.dataset.status !== t.status
    || actKey !== chatState.lastActs || promptKey !== chatState.lastPrompts || recKey !== chatState.lastRecs
    || askKey !== chatState.lastAsks;
  chatState.lastMsgID = newest;
  chatState.lastAsks = askKey;
  chatState.lastActs = actKey;
  chatState.lastPrompts = promptKey;
  chatState.queued = queued || [];
  chatState.lastRecs = recKey;
  el.dataset.status = t.status;

  // Nothing new but the turn's count, clock and dollars: repaint those in
  // place, so the composer, its draft and the scroll position survive.
  if (!structural) {
    paintChatPills(t);
    paintWorking(running, t);
    loadChain();
    loadTasks();
    return;
  }

  const askByMsg = {}, askById = {}, headAsks = [], tailAsks = [];
  // A live card OLDER than every loaded message (its own message is past the
  // loaded window) heads the chat, where its time puts it: it used to fall to
  // the tail, so an old open card drew under newer ones. The phone widens its
  // window to the card's row instead.
  const firstTs = ordered.length ? Math.min(...ordered.map(m => +new Date(m.ts))) : Infinity;
  // A dismissed card folds to one grey line where it was, with Reopen inside
  // (2026-09-15: dismiss is "I don't want to reply", "but sometimes I do
  // want to reply" — it used to leave the chat entirely, 2026-08-28).
  //
  // Everything else must land SOMEWHERE. A card with no message_id — raised
  // outside a run (the hub, a calendar item, `lifectl ask add` at a terminal),
  // or raised in a turn whose reply has not landed yet — used to key
  // askByMsg[undefined] and be drawn on no screen at all, so the session read
  // "1 TO READ" with no cell anywhere in the chat (2026-08-28, console
  // screenshot: "where is the 1 to read in the tool chain?"). Same order the
  // phone uses (ThreadDetail.placeAsks): its own message, else the last
  // message written before it, else the end of the chat.
  // Live = not closed (the hub's `closed`, store.AskStanding).
  const activeAsk = a => !a.closed;
  for (const a of [...(asks || [])].sort((x, y) => +new Date(x.created_at) - +new Date(y.created_at))) {
    askById[a.id] = a;
    let host = null;
    if (a.message_id && ordered.some(m => m.id === a.message_id)) host = a.message_id;
    else if (activeAsk(a) || a.folded === 'dismissed') {
      const at = +new Date(a.created_at);
      for (const m of ordered) if (+new Date(m.ts) <= at) host = m.id;
    }
    if (host) (askByMsg[host] ||= []).push(a);
    else if (activeAsk(a) && +new Date(a.created_at) < firstTs) headAsks.push(a);
    else if (activeAsk(a)) tailAsks.push(a); // newer than every message: the turn is still in flight
    // A resolved card with no home stays hidden: it is history, and it was
    // never drawn in this chat anyway.
  }
  // An approval has no message of its own: it goes under the last message
  // written before it was proposed (the turn that proposed it), or at the
  // end if it is newer than everything (the reply has not landed yet). One
  // OLDER than every loaded message is history and is not drawn unless it is
  // still his to decide (same rule as the phone's placeActions): two
  // "DONE Send to the session '…'" rows from Thursday sat under today's
  // cards because the chat loads a newer window (2026-10-26: "what are
  // these Thursday messages… I don't know why these are hanging down here").
  // Oldest first, as the phone does: the hub lists them newest first
  // (11-01 10:25: "these are presented backwards").
  const actByMsg = {}, headActs = [], tail = [];
  for (const a of [...acts].sort((x, y) => +new Date(x.created_at) - +new Date(y.created_at))) {
    const at = +new Date(a.created_at);
    let host = null;
    for (const m of ordered) if (+new Date(m.ts) <= at) host = m;
    if (host) (actByMsg[host.id] ||= []).push(a);
    else if ((a.open || a.id === chatState.focus) && ordered.length) headActs.push(a);
    else if (a.open || !ordered.length || a.id === chatState.focus) tail.push(a);
  }
  // A rec sits under the reply that filed it — the hub names it
  // (message_id: the first reply after the rec was filed) — or at the end
  // while that reply is still being written. Every status is drawn: a
  // decided one is the grey line that says what he chose. One whose reply
  // is older than the loaded messages is not drawn: it sat at the end, an
  // "Accepted" from Oct 15 under the newest message (2026-10-24).
  // An open rec is long-lived, so one filed before the loaded window still
  // shows, at the top with the other older open cards.
  const recByMsg = {}, recById = {}, tailRecs = [], headRecs = [];
  const msgIDs = new Set(ordered.map(m => m.id));
  const newestID = Math.max(0, ...msgIDs);
  for (const r of recs) {
    recById[r.id] = r;
    chatState.cards['rec:' + r.id] = r;
    // An open rec the owner hid (its Hide) is drawn nowhere in the chat,
    // full or not; it stays open on Recs.
    if (!r.closed && r.hidden_at) continue;
    if (r.message_id && msgIDs.has(r.message_id)) (recByMsg[r.message_id] ||= []).push(r);
    else if (!r.message_id || r.message_id > newestID) tailRecs.push(r);
    else if (!r.closed) headRecs.push(r);
  }
  // A reply can land while the owner is mid-sentence; the composer keeps what he
  // has typed in its own state (composer.js), so the redraw restores it — an
  // approval's note too, since its card arms the composer (2026-09-17).
  chatState.title = t.title || t.id;
  chatState.costs = {};
  // OPEN CARDS ONLY (2026-10-26 22:48: "I only want to see the
  // open messages for me… the opened cards are the open UI elements… these
  // messages should only be available by toggle on… put a little button here
  // to be like show full chat"): a chat opens on what is his to act on — the
  // asks, approvals and recs still open, under nothing — and the working
  // line; every message row and every closed card is behind the session's
  // name in the head (chatTabsHTML). A message that started the turn in
  // flight stays while the session works on it (the owner's, another
  // session's relay or a check-in), so the working line says why. A deep
  // link to a closed card flips the full chat on, so the card is there to
  // land on.
  if (focusNeedsFull(chatState.focus, askById, acts, recById)) chatState.full = true;
  const full = chatState.full;
  const liveIDs = new Set(full ? [] : starters.map(m => m.id));
  // The rows in groups, one per message (its row and the cards under it) and
  // one per card at the end, each keyed so a redraw can keep what did not
  // change (chatPatch).
  const upcoming = full && (chatState.upcoming || false);
  const groups = [];
  // Approvals, then asks, then recs: the order of the row's lines in the
  // list (sessionCards), so a card is where its line said.
  const tails = (as, cs, rs) => {
    for (const a of cs) groups.push(['action:' + a.id, chatActionHTML(a)]);
    for (const a of as) groups.push(['ask:' + a.id, chatAskHTML(a)]);
    for (const r of rs) groups.push(['rec:' + r.id, chatRecHTML(r)]);
  };
  if (upcoming === 'todo') groups.push(['todo', todosHTML(t.todos)]);
  else if (upcoming) groups.push(['upcoming', queuedHTML(queued)]);
  else tails(headAsks, headActs, headRecs);
  if (upcoming) {
    // Coming up in place of the chat.
  } else if (full) {
    // The newest CHAT_WINDOW, then CHAT_MORE a click; a message still holding
    // an open card pulls the window back to it.
    let from = Math.max(0, ordered.length - (chatState.shown || CHAT_WINDOW));
    for (let i = 0; i < from; i++) {
      if (openCards(askByMsg[ordered[i].id], actByMsg[ordered[i].id], recByMsg[ordered[i].id]).some(x => x.length)) { from = i; break; }
    }
    if (from > 0) groups.push(['earlier:' + from, `<button class="link small muted chat-earlier" onclick="chatEarlier(${ordered.length - from})">Show ${Math.min(CHAT_MORE, from)} earlier of ${ordered.length}</button>`]);
    for (const m of ordered.slice(from)) groups.push(['msg:' + m.id, msgHTML(m, askByMsg[m.id], actByMsg[m.id], recByMsg[m.id], askById, recById)]);
    tails(tailAsks, tail, tailRecs);
  } else {
    for (const m of ordered) {
      const [ka, kc, kr] = openCards(askByMsg[m.id], actByMsg[m.id], recByMsg[m.id]);
      let h;
      // Its row unboxed on the full chat's grey line.
      if (liveIDs.has(m.id)) h = `<div class="openrun">${msgHTML(m, ka, kc, [], askById, recById)}</div>` + kr.map(chatRecHTML).join('');
      else {
        noteLeadCost(m, ka, kc);
        h = kc.map(a => chatActionHTML(a)).join('') + ka.map(a => chatAskHTML(a)).join('') + kr.map(chatRecHTML).join('');
      }
      if (h) groups.push(['msg:' + m.id, h]);
    }
    tails(...openCards(tailAsks, tail, tailRecs));
    if (!groups.length && !running && !sendingSince()) groups.push(['none', '<div class="small muted">Nothing open</div>']);
  }
  // Everything around the rows. When none of it changed and this chat is
  // already drawn, only the groups that changed are redrawn, in place: the
  // whole chat used to be rebuilt on every new message or card change, the
  // composer with it, which made a click on a long session slow (#160).
  const tabs = chatTabsHTML(full, upcoming, (queued || []).filter(p => p.state === 'queued').length, (t.todos || []).length);
  const head = `<button class="sm narrow-only" onclick="showList()">←</button>
      <div class="grow" style="min-width:0">
        <div class="trunc"><button type="button" class="chat-name" title="${full ? 'Open cards only' : 'Full chat'}" onclick="toggleFullChat()"><strong>${mdInline(t.title || t.id)}</strong></button>${tabs}</div>
      </div>
      <div class="head-id">
        <span id="chat-pills">${headPills(board, t)}</span>${t.model ? `<span class="pill" title="${esc(t.model)}">${esc(t.model_label || modelShort(t.model))}</span>` : ''}
      </div>`;
  const frame = `${t.title}|${t.model}|${t.model_label}|${full}|${upcoming}|${tabs}|${aboutTagHTML(chatState.about)}${composerHTML('chat', chatComposerSpec(running))}`;
  if (frame === chatState.frame && el.dataset.thread === id && chatPatch(document.getElementById('msgs'), groups)) {
    paintChatPills(t);
    paintWorking(running, t);
    paintSoon(queued);
    paintChain();
    loadChain();
    loadTasks();
    const box = document.getElementById('msgs');
    if (anchor && anchor.id) restoreChatAnchor(box, anchor);
    if (chatState.focus && focusAsk(chatState.focus)) chatState.focus = '';
    return;
  }
  chatState.frame = frame;
  el.dataset.thread = id;
  el.innerHTML = `
    <div class="chat-head">
      ${head}
    </div>
    <div class="msgs${full && !upcoming ? ' history' : ''}" id="msgs">
      ${groups.map(([k, h]) => `<!--k:${esc(k)}-->${h}`).join('')}
      <div class="working small muted" id="run-working" hidden></div>
      <div class="tasks small" id="run-tasks" hidden></div>
      <div class="chain small" id="run-chain" hidden></div>
      <div class="small muted" id="run-actions" hidden></div>
    </div>
    <div class="composer-wrap"><div id="chat-soon"></div>${aboutTagHTML(chatState.about)}${composerHTML('chat', chatComposerSpec(running))}</div>`;
  chatState.drawn = new Map(groups);

  paintWorking(running, t);
  paintSoon(queued);
  paintChain();
  loadChain();
  loadTasks();
  const box = document.getElementById('msgs');
  // Opening a chat places him on the newest message; after that the chat
  // never scrolls for him — a redraw puts back what he was reading. `first`
  // is not "opening": every card click, Stop and cancel pass it to force a
  // full redraw, and they must all stay put. Opening = nothing drawn yet.
  if (!anchor || !anchor.id) box.scrollTop = box.scrollHeight; else restoreChatAnchor(box, anchor);
  // The deep-linked ask wins over "open on the newest", once.
  if (chatState.focus && focusAsk(chatState.focus)) chatState.focus = '';
  wireChat();
}

// The chat's rows redrawn by group (refreshThread): each group starts at its
// <!--k:key--> mark. One whose HTML is what was drawn last time keeps its
// nodes (no parse, an audio player keeps playing); a changed one is replaced,
// a new one inserted, a gone one removed, and none is moved unless the order
// changed. False when the box is not the one drawn (the caller redraws all).
function chatPatch(box, groups) {
  const drawn = chatState.drawn, end = box && document.getElementById('run-working');
  if (!drawn || !end || end.parentNode !== box) return false;
  const have = new Map();
  let k = null;
  for (let n = box.firstChild; n && n !== end; n = n.nextSibling) {
    if (n.nodeType === 8 && n.data.startsWith('k:')) have.set(k = n.data.slice(2), [n]);
    else if (k !== null) have.get(k).push(n);
  }
  const keep = new Set(groups.filter(([key, h]) => have.has(esc(key)) && drawn.get(key) === h).map(([key]) => esc(key)));
  for (const [key, nodes] of have) if (!keep.has(key)) for (const n of nodes) n.remove();
  // From the first mark: the template's whitespace before it is no group's.
  let at = box.firstChild;
  while (at && at !== end && !(at.nodeType === 8 && at.data.startsWith('k:'))) at = at.nextSibling;
  const tpl = document.createElement('template');
  for (const [key, h] of groups) {
    let nodes = have.get(esc(key));
    if (!keep.has(esc(key))) {
      tpl.innerHTML = `<!--k:${esc(key)}-->${h}`;
      nodes = [...tpl.content.childNodes];
    }
    for (const n of nodes) {
      if (n === at) at = at.nextSibling;
      else box.insertBefore(n, at);
    }
  }
  chatState.drawn = new Map(groups);
  return true;
}

// The session's name in the head is the switch, as on the desktop: the open
// cards, or the whole conversation, drawn on demand, never by default. Open,
// two smaller grey words follow the name, Chat first, then Coming up, the
// page of this session's wakes; the box stays under it. To do is the third
// word: the session's own list, the thread's `todos`. `upcoming` is false for
// the chat, true for Coming up, 'todo' for the list.
const chatTabsHTML = (full, upcoming, n, todo) => full ? `<span class="chat-tabs">
    <button type="button" class="${upcoming ? '' : 'on'}" onclick="chatTab(false)">Chat</button>
    <button type="button" class="${upcoming === true ? 'on' : ''}" onclick="chatTab(true)">Coming up${n ? ' ' + n : ''}</button>
    <button type="button" class="${upcoming === 'todo' ? 'on' : ''}" onclick="chatTab('todo')">To do${todo ? ' ' + todo : ''}</button>
  </span>` : '';
// The list's page: one tight row each inside the grey line, as Coming up
// draws. The hub hands them open first, then waiting; a waiting row says what
// it waits on (its `note`).
function todosHTML(todos) {
  if (!(todos || []).length) return '<div class="qpage small muted">Nothing to do</div>';
  return `<div class="qpage">${todos.map(d => `<div class="row qrow">
      ${d.state === 'waiting' ? '<span class="pill">waiting</span>' : ''}
      <span class="grow small">${mdInline(d.text || '')} <span class="muted">· from ${d.asked_by === OWNER ? 'you' : esc(d.asked_by || 'this session')}${d.state === 'waiting' && d.note ? ' · ' + esc(d.note) : ''}</span></span>
    </div>`).join('')}</div>`;
}
function toggleFullChat() {
  chatState.full = !chatState.full;
  chatState.upcoming = false;
  refreshThread(chatState.id, true);
}
function chatTab(upcoming) {
  chatState.upcoming = upcoming;
  refreshThread(chatState.id, true);
}
// The full chat draws the newest CHAT_WINDOW messages; each Show earlier
// adds CHAT_MORE.
const CHAT_WINDOW = 20, CHAT_MORE = 50;
function chatEarlier(drawn) {
  chatState.shown = drawn + CHAT_MORE;
  refreshThread(chatState.id, true);
}
// The cards still his to act on, of each kind: an ask not closed, an approval
// still open (ui.js askHTML / actionHTML's own open rules), a rec not closed
// (ui.js recHTML — the violet card, long-lived: it stays until the owner
// answers or hides it).
const openCards = (asks, acts, recs) => [(asks || []).filter(a => !a.closed), (acts || []).filter(a => a.open), (recs || []).filter(r => !r.closed)];
// A deep link (#/sessions/<thread>/<id>) to a card the open-cards view does
// not draw — a closed ask, a decided approval or rec.
function focusNeedsFull(focus, askById, acts, recById) {
  if (!focus) return false;
  if (((recById || {})[focus] || {}).closed) return true;
  const ask = (askById || {})[focus], act = (acts || []).find(a => a.id === focus);
  return !!((ask && ask.closed) || (act && !act.open));
}

// Where he is reading, so a redraw puts it back (2026-09-18: "when I hit
// one of the buttons, like dismiss… the chat goes all the way to the newest
// message… I wish it would just stay in place… We don't ever need to scroll
// in the chat for the user. Sometimes this can even happen when tool calls
// are running"). Before 09-18 a redraw stuck to the bottom whenever he was
// within 80 px of it — which is where the card he just answered was. The
// anchor is the first element with an id still on screen (msg-N, ask-card-X,
// ids survive a redraw) and how far below the top edge it sits: a plain
// scrollTop would drift, because a row that opens above moves everything
// under it. No id on screen = the chat is not drawn yet (openThread's empty
// #msgs): that is the one placement on the newest message. The working
// line (run-working) is skipped: it is not part of the conversation.
function chatAnchor(msgsEl) {
  if (!msgsEl) return null;
  const top = msgsEl.getBoundingClientRect().top;
  for (const el of msgsEl.querySelectorAll('[id]')) {
    if (/^run-/.test(el.id)) continue;
    const r = el.getBoundingClientRect();
    if (r.bottom > top) return { id: el.id, offset: r.top - top };
  }
  return { id: '', offset: msgsEl.scrollTop };
}
function restoreChatAnchor(msgsEl, a) {
  if (!msgsEl || !a || !a.id) return;
  const el = document.getElementById(a.id);
  if (!el) return;
  msgsEl.scrollTop += el.getBoundingClientRect().top - msgsEl.getBoundingClientRect().top - a.offset;
}

// What an owner's message answered, and the pick that rode with it: "↩ Got it ·
// <card>". Without this line the chat showed his words alone, and the chip
// looked like it did nothing (2026-08-27: "I type 'looks great' and say
// 'got it,' but it doesn't seem like that goes into the prompt at all").
// The label is the hub's (m.replies[].label, store.ReplyLabel): an ask's is
// the card's own button word, a rec's the Recs page's — a decision made THERE
// lands here as "↩ Accepted · <rec>" over his note, and one made on the card
// reads the same; the chat is the one record of both. One ↩ line per card the
// message answered (m.replies, 2026-09-17).
function replyLineHTML(m, askById, recById) {
  const list = Array.isArray(m.replies) && m.replies.length ? m.replies : [{ ref: m.in_reply_to || '', outcome: m.outcome || '' }];
  return list.map(r => replyOneHTML(m.thread_id, r.ref || '', r.label || r.outcome || '', askById, recById)).join('');
}
function replyOneHTML(threadID, ref, label, askById, recById) {
  if (!ref) return '';
  const [type, id] = ref.split(':');
  if (type === 'ask') {
    const a = (askById || {})[id];
    const title = a ? mdInline(a.title, false) : esc(id);
    return `<div class="re small muted">↩ <b>${esc(label)}</b> · <a href="#/sessions/${esc(threadID)}/${esc(id)}" onclick="focusAsk('${escJS(id)}');return false">${title}</a></div>`;
  }
  if (type === 'rec') {
    const r = (recById || {})[id];
    const title = r ? mdInline(r.title, false) : esc(id);
    return `<div class="re small muted">↩ <b>${esc(label)}</b> · 💡 <a href="#/recs/${esc(id)}">${title}</a></div>`;
  }
  if (type === 'action') {
    // The proposal's title when the chat holds it (still open, or the
    // deep-linked one); the id otherwise — the link reads the card either way.
    const a = chatState.cards['action:' + id];
    const title = a ? mdInline(a.title, false) : esc(id);
    return `<div class="re small muted">↩ <b>${esc(label)}</b> · <a href="#/sessions/${esc(threadID)}/${esc(id)}" onclick="focusAsk('${escJS(id)}');return false">${title}</a></div>`;
  }
  if (type === 'cal' || type === 'step') {
    // The step's name, not its id (2026-09-26: a session started from a
    // row had "nothing there that tells you that that's what you're talking
    // about"). One GET per item, cached; the line fills in when it lands. A
    // `step:<item>.<n>` (2026-10-23) is one row of that item: its own name.
    const [item, n] = calRefItem(ref);
    const known = calTitle(ref);
    if (calItemCache[item] === undefined) {
      calItemCache[item] = null;
      get('/calendar/' + encodeURIComponent(item)).then(i => {
        calItemCache[item] = i || {};
        for (const el of document.querySelectorAll('[data-calref]')) if (calRefItem(el.dataset.calref)[0] === item) el.innerHTML = mdInline(calTitle(el.dataset.calref) || item, false);
      }).catch(() => { calItemCache[item] = {}; });
    }
    const href = refHref('cal:' + item) || '#/calendar';
    return `<div class="re small muted">↩ <b>${esc(label)}</b> · 📅 <a href="${href}" data-calref="${esc(ref)}">${known ? mdInline(known, false) : esc(n ? `step ${n}` : id)}</a></div>`;
  }
  return `<div class="re small muted">↩ <b>${esc(label)}</b> · ${esc(type)} ${esc(id)}</div>`;
}
// Item by id, from /calendar/{id}: null while the GET is out, {} if it failed.
const calItemCache = {};
// cal:<item> → [item, 0]; step:<item>.<n> → [item, n].
function calRefItem(ref) {
  const [type, id = ''] = ref.split(':'), dot = id.lastIndexOf('.');
  return type === 'step' && dot > 0 ? [id.slice(0, dot), +id.slice(dot + 1)] : [id, 0];
}
// A cal:/step: ref's name: the item's title, or the step's own.
function calTitle(ref) {
  const [item, n] = calRefItem(ref), i = calItemCache[item];
  if (!i) return '';
  if (!n) return i.title || '';
  const s = (i.steps || []).find(x => x.n === n);
  return s ? s.title : '';
}

// Every message is a row (ui.js rowHTML, mock B3 — 2026-10-25: "yea
// b3!!! this is exactly what i wanted"): his own in grey, the rest white,
// one line each that opens in place. A session's reply draws nothing of its
// own: the cards the turn raised ARE the reply (2026-09-13: "anytime it
// wants me to read something or do something, it needs to be in one of our
// special cells"), and its dollars ride on the first of them. A reply that
// still carries text (before 09-13) is a "Reply" row. An error is a red
// row; a session limit a paused one, its card under it saying when. The
// phone draws the same rows (ThreadDetail.ChatRow).
// A reply's dollars ride on the first card it raised (chatState.costs), so
// the turn is one row, not a reply row and a card. Returns the cards' refs.
function noteLeadCost(m, asks, acts) {
  const cards = [...(acts || []).map(a => 'action:' + a.id), ...(asks || []).map(a => 'ask:' + a.id)];
  if (m.role === 'claude' && m.cost_usd && cards.length) chatState.costs[cards[0]] = m.cost_usd;
  return cards;
}
// A message's words never change, so each is set once (#160: every redraw
// re-ran md over the whole list). Emptied past 1000.
const mdDone = new Map();
function mdKept(s) {
  let h = mdDone.get(s);
  if (h === undefined) {
    if (mdDone.size > 1000) mdDone.clear();
    mdDone.set(s, h = md(s));
  }
  return h;
}
function msgHTML(m, asks, acts, recs, askById, recById) {
  const cards = noteLeadCost(m, asks, acts);
  const html = (acts || []).map(a => chatActionHTML(a)).join('') + (asks || []).map(a => chatAskHTML(a)).join('') + (recs || []).map(chatRecHTML).join('');
  const atts = (m.attachments || []).map(r => attachHTML(r)).join('');
  const text = m.shown ?? m.text ?? '';
  const row = (k, cls, title, body) => rowHTML({ id: 'msg-' + m.id, key: 'msg:' + m.id, opened: chatState.open.get('msg:' + m.id) === true,
    cls, k, title, when: dayWhen(m.ts) + (m.role === 'claude' && m.cost_usd && !cards.length ? ' · ' + usd(m.cost_usd) : ''),
    body: body + (atts ? `<div class="atts">${atts}</div>` : '') });
  const line = mdInline(firstLine(text), false);
  if (m.kind === 'error') return (isPauseText(text) ? row('⏸ Paused', 'paused', 'session limit', mdKept(text)) : row('⚠ Error', 'error', line, mdKept(text))) + html;
  if (m.kind === 'schedule') {
    // The agent set (or cleared) its check-in: when it comes back, then the
    // instructions it left itself.
    const cut = text.indexOf('\n\n');
    return row('⏰ Check-in', 'sched', esc(cut < 0 ? text : text.slice(0, cut)), cut < 0 ? '' : mdKept(text.slice(cut + 2))) + html;
  }
  if (m.role === 'claude') return (text.trim() || atts ? row('Reply', '', line, mdKept(text)) : '') + html;
  if (m.kind === 'checkin') return row('⏰ Check-in', 'sched', line, mdKept(text)) + html;
  // Another session's words, the hub's frame folded off (threads/shown.go,
  // tags relay | sub): its name is the row's label, in the accent
  // (2026-10-28 23:39: "remove this and then put a tag for the other session").
  const from = (m.tags || []).includes('relay') || (m.tags || []).includes('sub');
  if (m.role === 'system') return row(from ? esc(m.author_title || 'Session') : 'Note', from ? 'from' : '', line, mdKept(text)) + html;
  // His message, or one another session or the hub sent in his place: the
  // card it answered leads the title ("↩ Got it · …"), whole in the body.
  const a = m.author || OWNER;
  const k = a === OWNER ? 'You' : a === 'hub' ? 'Hub' : esc(m.author_title || 'Session');
  // With no words of his own, the title is the card he answered.
  const re = (m.replies || []).find(r => r.label || r.outcome) || (m.outcome ? { outcome: m.outcome, ref: m.in_reply_to } : null);
  const what = line || (re && esc(refTitle(re.ref || '', askById, recById))) || (atts ? '📎' : '');
  const title = re ? `↩ ${esc(re.label || re.outcome)}${what ? ' · ' + what : ''}` : what;
  const foot = noteTagsHTML(m) + (a === OWNER ? '' : sentByHTML(m));
  return row(k, 'me', title, replyLineHTML(m, askById, recById) + mdKept(text) + (foot ? `<div class="small muted">${foot}</div>` : '')) + html;
}
const firstLine = s => String(s || '').split('\n').find(l => l.trim()) || '';
// The title of the card a ref names, when the chat holds it ('' otherwise).
function refTitle(ref, askById, recById) {
  const [type, id = ''] = ref.split(':');
  const c = type === 'ask' ? (askById || {})[id] : type === 'rec' ? (recById || {})[id] : type === 'action' ? chatState.cards[ref] : null;
  return c ? plainText(c.title) : type === 'cal' || type === 'step' ? calTitle(ref) : '';
}

// The hub folds its notes to the session out of his message (threads/shown.go:
// the router's "[Routed here: …]", the screenshot header) into `shown`, and
// names each in `tags`; the chat draws his words and one small tag per note
// (2026-10-18: "the agents should still see those parts… mainly for me to
// have a decluttered ui"). The app's ThreadDetail.NoteTags draws the same.
const NOTE_TAGS = {
  routed: ['Routed', 'Started as a new session; the router sent it here'],
};
function noteTagsHTML(m) {
  return (m.tags || []).filter(t => NOTE_TAGS[t]).map(t =>
    `<span class="note-tag ${t}" title="${NOTE_TAGS[t][1]}">${NOTE_TAGS[t][0]}</span> `).join('');
}

// Who wrote a row of his that he did not (2026-09-13: "sent by me or
// sent by system or sent by session… so that i could figure out where blue
// messages come from"). A session is a link to it. The phone draws the same
// words (ThreadDetail.sentBy).
function sentByHTML(m) {
  const a = m.author || '';
  if (!a) return '';
  let who;
  if (a === OWNER) who = 'you';
  else if (a === 'hub') who = 'the hub';
  else if (a.startsWith('claude:thread:')) {
    const id = a.slice('claude:thread:'.length);
    who = id === m.thread_id ? 'this session'
      : `<a href="#/sessions/${esc(id)}">${esc(m.author_title || id)}</a>`;
  } else who = esc(a);
  return `<span class="by">sent by ${who}</span>`;
}

// (attachHTML, the picture-or-file of a blob, lives in ui.js since
// 2026-10-10: md() draws one for a line that links a hub file.)

// ---------- lightbox ----------
// One overlay, as big as the window allows, click anywhere or Esc to close.
// Returns true so an <a> can cancel its own navigation with it.
// Opened from a picture in a card (`from`, the clicked link), the left and
// right arrow keys step through every picture in that card's text, stopping
// at the ends (ui.js lightStep). A picture shown twice is one stop, so the
// box never starts at the wrong copy. The Swift twin is MacLightbox.
let lightSet = [], lightAt = -1;
function openImage(url, name, from) {
  if (from !== true) {
    const scope = from?.closest?.('.md-files')?.parentElement;
    lightSet = scope ? [...new Set([...scope.querySelectorAll('.md-files a.att')].map(a => a.href))] : [];
    lightAt = lightSet.indexOf(new URL(url, location.href).href);
  }
  closeImage();
  name = name || decodeURIComponent(String(url).split('/').pop() || '');
  const box = document.createElement('div');
  box.className = 'lightbox';
  box.id = 'lightbox';
  box.innerHTML = `<img src="${esc(url)}" alt="${esc(name || '')}">
    <div class="cap"><span>${esc(name || '')}</span>
      <a href="${esc(url)}" target="_blank" rel="noopener">open the file</a></div>`;
  box.addEventListener('click', e => { if (e.target.tagName !== 'A') closeImage(); });
  document.body.appendChild(box);
  return true;
}
function closeImage() { document.getElementById('lightbox')?.remove(); }
document.addEventListener('keydown', e => {
  if (e.key === 'Escape') closeImage();
  const d = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
  if (!d || !document.getElementById('lightbox') || lightAt < 0) return;
  e.preventDefault();
  const next = lightStep(lightSet, lightAt, d);
  if (next < 0) return;
  lightAt = next;
  openImage(lightSet[next], '', true);
});

// THE working line, same on both surfaces (the phone spells it out in
// ThreadDetail.swift — keep them in step): while a turn runs the chat ends
// in "working · 23 tool calls · today 10:09 PM · $1.12", the clock being the
// turn's last output, so a hung turn shows an old time (2026-10-07
// 22:12: "I really preferred it when it says tool calls, the time, the
// date, and then the number of dollars"). The tool calls themselves are not
// drawn any more (2026-10-25: "the ability to dive super deep into
// their tool calls… is no longer a necessity worth keeping"). A line left on
// a stopped session reads as one that never finished (2026-08-28).
//
// Before any of that, "sending · N s" from the moment his message left this
// box until it is in the chat — then "starting · N s" until the first tool call
// (2026-10-14 23:12: "sending should have a timer that times up, one, then
// two, then three, until the user's message is sent, then it should say
// starting for some number of seconds"). The seconds tick on the console's
// own clock (tickSince), not the poll. A message on its way into a session
// already at work says both on the one line, "sending · N s · working"
// (2026-10-24 01:46 circled "6 tool calls" over "sending · 29 s").
function sendingSince() {
  return chatState.sendingSince || 0;
}
const sinceHTML = since => `<span class="since" data-since="${since}">${Math.max(0, Math.floor((Date.now() - since) / 1000))} s</span>`;
// startingSince: where "starting · N s" counts from. A message queued while
// the previous turn was still working (a relay, a fired step) is filed
// minutes before its turn opens; counting from its ts read "starting · 548 s"
// the moment the previous reply landed (2026-10-28 02:08: "it's
// starting for 10 minutes… [it] has been hung here"). The hub's turn_at is
// the turn's start until its first tool call, so the later of the two.
const startingSince = t => Math.max(chatState.liveSince, (t && t.turn_at && Date.parse(t.turn_at)) || 0);
function paintWorking(running, t) {
  const el = document.getElementById('run-working');
  if (!el) return;
  sinceWake();
  const since = sendingSince();
  el.hidden = !running && !since;
  if (el.hidden) return;
  const dot = '<span class="dot pulse"></span> ';
  // What the hub runs for the turn is a step in the opened chain (paintChain);
  // with the chain shut it is words on this line, so it is never drawn nowhere.
  const ch = chatState.chain, shut = !(running && ch.open && chainLive(ch));
  const hub = shut ? ((t && t.running_actions) || []).map(k => ' · the hub is running: ' + esc(k.description || 'action')).join('') : '';
  // A turn with no call of its own but a helper still running is waiting on
  // it, not starting: the working line and its "1 subagent running".
  const begun = !!(t && (t.turn_tools || taskHelpers(t)));
  // "starting" only until the hub has the turn on a process: from then
  // (turn_at is there) a turn with no call yet is reading and writing, so
  // "thinking". A long answer written with no tool call read as 90 seconds
  // of starting. ThreadDetail.swift the same.
  const idle = t && t.turn_at ? 'thinking' : 'starting';
  if (since) el.innerHTML = `${dot}sending · ${sinceHTML(since)}${running ? ' · ' + (begun ? 'working' : idle) : ''}${hub}`;
  else if (!begun && chatState.liveSince) el.innerHTML = `${dot}${idle} · ${sinceHTML(startingSince(t))}${hub}`;
  else {
    // The count is the way into the tool chain (paintChain), and the
    // helpers the turn has running ride on the line, opened or not.
    const n = (t && t.turn_tools) || 0, c = chatState.chain;
    const helpers = chainLive(c) ? toolChain(c.evs, t && t.turn_tasks).helpers.length : taskHelpers(t);
    // "<session> is working · 4 steps", the desktop's words.
    const words = [n ? `${n} step${n === 1 ? '' : 's'}` : '', helpersWords(helpers)].filter(Boolean).join(' · ');
    const link = words ? `<a href="#" class="chain-link${c.open ? ' on' : ''}" onclick="event.preventDefault();toggleChain()">${esc(words)}</a>` : '';
    const who = t && t.title ? esc(t.title) + ' is working' : 'working';
    el.innerHTML = dot + '<span>' + [who, link, esc(turnFacts(t, false))].filter(Boolean).join(' · ') + hub + '</span>';
  }
}

// THE TOOL CHAIN under the working line (ui.js toolChain). With no helper it
// is the turn's calls, newest last, the ones still waiting drawn darker.
// With helpers it is one row per worker, each opening its own calls on a
// second click (2026-10-27 23:11, drawn on a role's chain: "one
// sub agent running at the top level… [the role] working, 13 tool calls as a
// 2nd click in… click into the subagent and see its session"); a helper
// opens once the hub serves its transcript (/threads/{id}/tasks/{task}/events).
// No dot inside the chain: the working line's is the one live mark ("these
// blinky dots on the 2 sides of the line"). Only the last CHAIN_ROWS calls
// until he asks for the earlier ones. It lives exactly as long as the turn:
// when the turn ends, the working line and the chain go together and the
// chat is its open cards again ("I'll just deal with the cards going
// forward").
const CHAIN_ROWS = 12;
function callsHTML(steps, all, total, earlierFn) {
  const calls = steps.filter(s => !s.agent);
  const shown = all ? calls : calls.slice(-CHAIN_ROWS);
  const earlier = Math.max(calls.length, total) - shown.length;
  const more = earlier > 0 ? `<a href="#" class="chain-more muted" onclick="event.preventDefault();${earlierFn}">${earlier} earlier</a>` : '';
  return more + shown.map(s => `<div class="chain-row${s.open ? ' live' : s.error ? ' err' : ''}">${esc(s.label)}</div>`).join('');
}
const callsWord = n => `${n} tool call${n === 1 ? '' : 's'}`;
// o: {name, me (his own calls open), subs: {[task id]: {ok, open, evs}}, tasks}.
function chainHTML(ch, all, total, o = {}) {
  const agents = ch.steps.filter(s => s.agent).length;
  const own = callsHTML(ch.steps, all, Math.max(0, total - agents), 'chainEarlier()');
  if (!ch.helpers.length) return own;
  const subs = o.subs || {}, tasks = o.tasks || [];
  const mine = Math.max(ch.steps.length - agents, total - agents);
  const row = (open, words, click) => click
    ? `<a href="#" class="chain-w${open ? ' on' : ''}" onclick="event.preventDefault();${click}"><span class="caret">›</span>${words}</a>`
    : `<div class="chain-w"><span class="caret"></span>${words}</div>`;
  let html = row(o.me, `${esc(o.name || 'Working')} · ${callsWord(mine)}`, 'toggleChainMe()');
  if (o.me) html += `<div class="chain-calls">${own}</div>`;
  for (const d of ch.helpers) {
    const task = tasks.find(k => k.type === 'local_agent' && k.description === d);
    const s = task && subs[task.id];
    if (s && s.ok) {
      const sc = toolChain(s.evs);
      html += row(s.open, `${esc(d)} · ${callsWord(sc.steps.filter(x => !x.agent).length)}`, `toggleChainSub('${escJS(task.id)}')`);
      if (s.open) html += `<div class="chain-calls">${callsHTML(sc.steps, true, 0, '')}</div>`;
    } else html += row(false, `${esc(d)} · subagent`, '');
  }
  return html;
}
const chainLive = c => c.loaded && !!c.run;
function paintChain() {
  const el = document.getElementById('run-chain');
  if (!el) return;
  const c = chatState.chain, t = chatState.thread;
  el.hidden = !(chatState.running && c.open && chainLive(c));
  // What the hub runs for the turn is one more step in here, not a second dot
  // under the line.
  if (!el.hidden) el.innerHTML = chainHTML(toolChain(c.evs, t && t.turn_tasks), c.all, (t && t.turn_tools) || 0,
    { name: t && t.title, me: c.me, subs: c.subs, tasks: (t && t.turn_tasks) || [] })
    + ((t && t.running_actions) || []).map(actionStepHTML).join('');
}
// THE HELPERS UNDER THE WORKING LINE (ui.js taskRowHTML), open or not: each
// row opens its log — a shell's newest lines (/tasks/{task}/output), an Agent
// helper's calls (/tasks/{task}/events) — re-read on every refresh while open.
// The newest TASK_LINES lines until he asks for the rest; never a scroll box.
const TASK_LINES = 30;
const taskState = { id: null, open: {}, logs: {} };
function taskLogHTML(k) {
  const g = taskState.logs[k.id];
  if (!g) return '<div class="task-log muted">reading…</div>';
  if (!g.ok) return '<div class="task-log muted">no log to read</div>';
  const shown = g.all ? g.lines : g.lines.slice(-TASK_LINES);
  const earlier = g.lines.length - shown.length;
  return `<div class="task-log">${earlier || g.cut ? `<a href="#" class="chain-more muted" onclick="event.preventDefault();taskAll('${escJS(k.id)}')">${earlier ? earlier + ' earlier' : 'older lines are cut'}</a>` : ''}${shown.map(l => `<div>${esc(l)}</div>`).join('')}</div>`;
}
function paintTasks() {
  const el = document.getElementById('run-tasks'), t = chatState.thread;
  if (!el) return;
  if (taskState.id !== chatState.id) Object.assign(taskState, { id: chatState.id, open: {}, logs: {} });
  // An action the hub runs with no turn at work is the one working line
  // (ui.js actionRunHTML); during a turn it is a step in the chain
  // (paintChain), so one dot blinks, never two. The turn's helpers are the
  // boxes under the session's own line, each wearing the session's name.
  const acts = chatState.running || sendingSince() ? [] : (t && t.running_actions) || [], tasks = (t && t.turn_tasks) || [];
  const ra = document.getElementById('run-actions');
  if (ra) { ra.hidden = !acts.length; ra.innerHTML = acts.map(actionRunHTML).join(''); }
  paintChain();
  el.hidden = !tasks.length;
  el.innerHTML = tasks.map(k => taskRowHTML(k, { who: (t && t.title) || '', open: taskState.open[k.id], click: `toggleTask('${escJS(k.id)}')`,
    log: taskState.open[k.id] ? taskLogHTML(k) : '' })).join('');
}
function toggleTask(id) {
  taskState.open[id] = !taskState.open[id];
  paintTasks();
  if (taskState.open[id]) loadTasks();
}
function taskAll(id) { const g = taskState.logs[id]; if (g) { g.all = true; paintTasks(); } }
async function loadTasks() {
  const id = chatState.id, t = chatState.thread;
  paintTasks();
  for (const k of ((chatState.running && t && t.turn_tasks) || []).filter(k => taskState.open[k.id])) {
    const q = `/threads/${encodeURIComponent(id)}/tasks/${encodeURIComponent(k.id)}/`;
    let lines = null, cut = false;
    if (k.type === 'local_agent') {
      const evs = await get(q + 'events?limit=2000').catch(() => null);
      if (Array.isArray(evs)) lines = toolChain(evs).steps.filter(s => !s.agent).map(s => s.label);
    } else {
      const out = await get(q + 'output').catch(() => null);
      if (out && Array.isArray(out.lines)) ({ lines, cut } = out);
    }
    if (chatState.id !== id) return;
    const was = taskState.logs[k.id];
    taskState.logs[k.id] = { ok: !!lines, lines: lines || [], cut, all: !!(was && was.all) };
  }
  paintTasks();
}
function toggleChainMe() { chatState.chain.me = !chatState.chain.me; paintChain(); }
function toggleChainSub(id) {
  const s = chatState.chain.subs[id];
  if (s) { s.open = !s.open; paintChain(); }
}
// A helper's own steps, read from its transcript while the turn runs; a
// helper the hub cannot read stays a plain row.
async function loadSubs() {
  const c = chatState.chain, id = chatState.id, t = chatState.thread;
  for (const k of ((t && t.turn_tasks) || []).filter(k => k.type === 'local_agent' && k.id)) {
    const s = c.subs[k.id] || (c.subs[k.id] = { ok: false, open: false, evs: [], last: 0, tried: false });
    if (s.tried && !s.ok) continue;
    s.tried = true;
    const page = await get(`/threads/${id}/tasks/${encodeURIComponent(k.id)}/events?` + (s.last ? `since=${s.last}&limit=500` : 'limit=500')).catch(() => null);
    if (chatState.chain !== c) return;
    if (!Array.isArray(page)) continue;
    s.ok = true;
    for (const e of page) { if (e.id > s.last) s.last = e.id; s.evs.push(e); }
  }
}
// The turn's events, read once and then only added to (since=), the hub's
// rule for a moving window (threads.Events).
// The turn is the newest event's run: a turn a helper's end woke has no
// message of its own, and an unanswered relay hours back is not this turn
// (a role's -t6 drew no calls, 2026-10-27 23:16). Only a message newer than
// every event (his send, before its first call) names the run instead.
async function loadChain() {
  const c = chatState.chain, id = chatState.id;
  if (!c.open || !chatState.running || c.busy) { paintChain(); return; }
  c.busy = true;
  try {
    const page = (await get(`/threads/${id}/events?` + (c.last ? `since=${c.last}&limit=500` : 'limit=300'))) || [];
    if (chatState.id !== id || chatState.chain !== c) return;
    const newest = page[page.length - 1];
    const run = chatState.liveRun && chatState.liveSince > (newest ? Date.parse(newest.ts) : 0) ? chatState.liveRun
      : newest ? newest.run_id : c.run;
    if (run !== c.run) Object.assign(c, { run, evs: [], first: 0, all: false, subs: {} });
    for (const e of page) {
      if (e.id > c.last) c.last = e.id;
      if (!c.first || e.id < c.first) c.first = e.id;
      if (e.run_id === run) c.evs.push(e);
    }
    c.loaded = true;
    await loadSubs();
  } catch { /* the next change tries again */ } finally { c.busy = false; }
  paintChain();
  paintWorking(chatState.running, chatState.thread);
}
function toggleChain() {
  const c = chatState.chain;
  c.open = !c.open;
  for (const s of Object.values(c.subs)) if (!s.ok) s.tried = false;
  paintWorking(chatState.running, chatState.thread);
  if (c.open) loadChain(); else paintChain();
}
// "N earlier": walk back (before=) to the start of the turn.
async function chainEarlier() {
  const c = chatState.chain, id = chatState.id, run = c.run;
  c.all = true;
  while (c.first > 1) {
    const page = await get(`/threads/${id}/events?before=${c.first}&limit=1000`).catch(() => null);
    if (!page || !page.length || chatState.chain !== c) break;
    c.first = Math.min(c.first, ...page.map(e => e.id));
    c.evs = page.filter(e => e.run_id === run).concat(c.evs);
    if (page.some(e => e.run_id !== run)) break;
  }
  paintChain();
}
// Every "N s" on the page, once a second — and the two sending lines come
// and go here too. The clock runs only while the tab is seen and the page has
// a counter or a sending line to move: it ran every second on every page, a
// hidden tab too (#160). A paint that draws a counter or a sending line winds
// it again (sinceWake), and so does the tab coming back.
let sinceTimer = 0;
function sinceWake() {
  if (sinceTimer || typeof document === 'undefined' || document.hidden) return;
  sinceTimer = setInterval(tickSince, 1000);
}
function tickSince() {
  const el = document.getElementById('run-working');
  if (document.hidden || (!el && !document.getElementById('new-sending') && !document.querySelectorAll('[data-since]').length)) {
    clearInterval(sinceTimer);
    sinceTimer = 0;
    return;
  }
  if (el && chatState.thread && !!sendingSince() !== el.textContent.includes('sending')) paintWorking(chatState.running, chatState.thread);
  paintNewSending();
  for (const s of document.querySelectorAll('[data-since]')) {
    s.textContent = Math.max(0, Math.floor((Date.now() - +s.dataset.since) / 1000)) + ' s';
  }
}
if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => { if (!document.hidden) { tickSince(); sinceWake(); } });
  sinceWake();
}

// A folded card's row remembers his click across the redraw (cardHTML).
const chatOpened = (ref, id) => chatState.open.get(ref + ':' + id) === true;
// The pick a card has on this chat's composer ('' = Reply), undefined when
// none: its row draws that one filled (ui.js outcomeBtns).
const chatArmed = (ref, id) => { const c = composerCards('chat').find(x => x.ref === ref && x.id === id); return c ? (c.outcome || '') : undefined; };
// chatState.costs = a turn's dollars by the ref of the first card it raised
// (msgHTML), so a card redrawn on its own keeps them.
const chatAskHTML = a => askHTML(a, chatOpened('ask', a.id), chatArmed('ask', a.id), chatState.costs['ask:' + a.id]);
const chatRecHTML = r => recHTML(r, chatOpened('rec', r.id), chatArmed('rec', r.id));
const chatActionHTML = a => actionHTML(a, chatOpened('action', a.id), chatArmed('action', a.id), chatState.costs['action:' + a.id]);

// The cards' rows follow the bar (2026-10-11: "if I am responding to a
// thing with a button then that option should accent or change color when
// active, where active is equivalent to being on the bar with the selected
// category"): whenever the strip changes — a button armed, a chip switched, a
// × — every card that was or is on it is redrawn in place, so its filled
// button is the bar's pick. Only those cards: the rest are untouched.
let chatArmedWas = new Set();
function chatPaintArmed() {
  // A step's strip repaints the card its row is on (`card`).
  const now = new Set(composerCards('chat').map(c => c.card || c.ref + ':' + c.id));
  for (const ref of new Set([...chatArmedWas, ...now])) {
    const i = ref.indexOf(':'), kind = ref.slice(0, i), id = ref.slice(i + 1);
    const el = document.getElementById('ask-card-' + id);
    const c = chatState.cards[ref];
    if (!el || !c) continue;
    el.outerHTML = kind === 'rec' ? chatRecHTML(c) : kind === 'action' ? chatActionHTML(c) : chatAskHTML(c);
  }
  chatArmedWas = now;
}

// The chat head's Stop is its "running" pill, hovered (headPills). Check in
// and Archive were taken off it (2026-09-28: "remove checkin… the button its dumb…
// you can remove the archive button tbf… they arent necessary here").
async function threadAct(what) {
  const id = chatState.id;
  const said = { stop: 'Stopped' }[what] || what;
  try { await post(`/threads/${id}/${what}`); toast(said); await refreshThread(id, true); }
  // A refusal means the page is behind the hub (Stop on a turn that already
  // ended): redraw so the buttons match the session.
  catch (e) { toast(e.message); refreshThread(id, true).catch(() => {}); }
}

// ---- this session's future (prompts engine phase 3, 2026-08-27) ----
// A session used to show one line, "next run". It can now be woken by several
// things — the owner's answer aimed at tomorrow morning, its own check-back on a
// step it started (2026-08-27: "the agent can also create a message that
// responds to itself in 30 minutes and checks to see if some step has been
// done") — so the queue is listed, with the cost said out loud, because each
// one re-reads the whole session.
// A standing row (one clock, 2026-08-28) is the session's check-in itself:
// `repeat` is its cadence, its pill reads "daily 09:00" like the session card,
// and its button says Turn off, because cancelling it IS the schedule going
// off (the hub posts the same green "cleared" card that Settings → off does).
// The row's words are the prompt's TITLE, not its text (2026-08-29: "there
// are a lot and the ui makes it difficult"): a calendar wake's text is its title,
// a blank line, and the whole instruction, so the row printed the title twice and
// then a paragraph. Full text is the hover title; the words live on the item.
//
// The wakes are the page behind "Coming up" by the session's name, every wake
// listed, one tight row each. A wake due within 15 minutes also sits on the
// bar over the box (queuedSoonHTML). Rows are sorted by fire time: the API
// hands prompts back newest-CREATED first, which printed Sep 28 above Sep 19.
// The phone keeps its folding ComingUpStrip.
const promptWords = p => p.title || p.text || (p.repeat ? 'the default check-in' : '(no words)');
// A wake's clock: the console's `when`, with the year once it differs (a
// Nov 2027 wake read "Nov 5 10:30 AM" at the foot of a list that ended in
// March — a screenshot, 2026-10-21).
const wakeWhen = (iso, now) => {
  if (!iso) return 'now';
  const d = new Date(iso); now = now || new Date();
  return d.toDateString() === now.toDateString() ? clock(d) : dayWords(d, now) + ' ' + clock(d);
};
const queuedSorted = prompts => (prompts || []).filter(p => p.state === 'queued')
  .sort((a, b) => (a.not_before ? +new Date(a.not_before) : 0) - (b.not_before ? +new Date(b.not_before) : 0));
function queuedHTML(prompts) {
  const ps = queuedSorted(prompts);
  if (!ps.length) return '<div class="qpage small muted">Nothing coming up</div>';
  return `<div class="qpage">${ps.map(qrowHTML).join('')}</div>`;
}
// Wakes within 15 minutes go back on the bar over the box, unless the Coming
// up page is open. Prompt.isSoon in Swift.
const QUEUED_SOON = 15 * 60e3;
function queuedSoonHTML(prompts, now) {
  now = now || Date.now();
  const ps = queuedSorted(prompts).filter(p => !p.not_before || +new Date(p.not_before) - now <= QUEUED_SOON);
  return ps.length ? `<div class="qsoon">${ps.map(qrowHTML).join('')}</div>` : '';
}
function paintSoon(prompts) {
  const el = document.getElementById('chat-soon');
  if (!el) return;
  const h = chatState.full && chatState.upcoming === true ? '' : queuedSoonHTML(prompts);
  if (el.innerHTML !== h) el.innerHTML = h;
}
function qrowHTML(p) {
  const mine = p => p.author === OWNER ? 'you' : p.author === 'hub' ? 'the hub' : 'this session';
  return `<div class="row qrow">
      ${p.repeat ? `<span class="pill done" title="standing check-in: ${esc(cadenceWords(p.repeat))}">${esc(cadenceNext(p.repeat, wakeWhen(p.not_before)))}</span>`
        : `<span class="pill">${esc(wakeWhen(p.not_before))}</span>`}
      ${p.target === 'new' ? '<span class="pill">new session</span>' : ''}
      ${p.outcome ? pill(p.outcome) : ''}
      <span class="grow trunc small" title="${esc(p.text || '')}">${esc(promptWords(p))} <span class="muted">· from ${esc(mine(p))}</span></span>
      <button class="sm" onclick="cancelPrompt('${escJS(p.id)}')">${p.repeat ? 'Turn off' : 'Cancel'}</button>
    </div>`;
}

async function cancelPrompt(id) {
  return act(() => post(`/prompts/${id}/cancel`), 'cancelled', () => refreshThread(chatState.id, true));
}

// ---- composer: answering a card (Respond, 2026-08-28) ----
// The box itself is composer.js — the same one the Recs page and the calendar
// draw (2026-08-29: "model all of the prompt boxes in the same way with a
// maximal set of features"). What is here is only what a CHAT's box answers
// and where its Send posts.
//
// Respond used to open a <dialog> with its own thin text box. "I hate
// the respond to action item UI… it's too thin, it obscures the new sessions
// thing… it doesn't let me send messages in the normal way with figures." So
// Respond now ARMS THE COMPOSER instead: one short strip above the box names
// the card being answered and carries its outcome chips; the words, the
// attachments (paste, drop, Attach — they sit ABOVE the strip, so a pasted
// screenshot never lands between the card's name and his answer), and
// send-to / when are the ordinary composer's. Send posts one prompt
// referencing the card, exactly what the dialog posted. The strip lives in
// chatState.send.re — which IS the composer's own state — so the 5 s redraw
// keeps it, and × puts the composer back to plain messages.
//
// The chips are the HUB's words in the HUB's order (ask.outcomes, per kind,
// decisive first and "Reply" last — store/close.go AskOutcomes), the
// order the card's own row draws (2026-09-18: "Buttons are in a
// different order on the bar than on the card"): a read card says "Read it", a decision
// "Decided", an access ask "Granted". 2026-08-27, shown "Just replying /
// I did this" on a finding: "you didn't really tell me to do anything here…
// this is really more like a read". A card with none (a crash) is words only.
// What each pick does, in words, under the chips — the composer draws this for
// every box, so an ask says it the same way a rec and a calendar step do. A
// read card has one pick and no way to keep it open: it closes whether or not
// he types (2026-08-29: "replying should also close the read ask if I
// reply directly to that cell").
const askMeans = (outcomes, kind) => Object.fromEntries(outcomes.map(o =>
  [o.value, kind === 'read' ? 'the card closes when you send — your words go to the session'
    : o.value ? 'the card leaves your board when you send' : 'the card stays open — the agent has the ball']));
// `outcome` is the card button's pick (2026-09-18: each of the hub's words
// is a button on the card); undefined = no pick yet: "Reply" (value "")
// where the card offers it, wherever the hub lists it, else the first.
const replyOf = (a, outcome) => {
  const outcomes = Array.isArray(a.outcomes) && a.outcomes.length ? a.outcomes : [{ value: '', label: 'Reply' }];
  const start = outcomes.find(o => !o.value) || outcomes[0];
  return {
    ref: 'ask', id: a.id, title: a.title || '', kind: a.kind || '', outcomes, outcome: outcome === undefined ? start.value : outcome,
    label: a.kind === 'read' ? 'Replying to' : 'Answering', means: askMeans(outcomes, a.kind),
    // A read closes either way, so the strip is only the banner (no chip to
    // pick), and an empty Send asks "Are you sure?" first (2026-09-13).
    bare: a.kind === 'read', confirmEmpty: a.kind === 'read',
    href: `#/sessions/${a.thread_id || chatState.id}/${a.id}`, focus: 'focusAsk',
  };
};

// Arming ADDS to the strip (composerArm): a read and a rec pressed one after
// the other are both on the bar, and one Send answers both (2026-09-17).
function armReply(ask, outcome) {
  composerArm('chat', replyOf(ask, outcome));
  focusAsk(ask.id);
}

// One step of an item's card, staged as its own strip on the bar
// (2026-10-23: "it's like send message to do"): Send names it `step:<item>.<n>`
// with the pick, the hub closes it then; nothing moves before.
function armStepReply(askID, n, outcome) {
  const a = chatState.cards['ask:' + askID];
  const s = a && (a.steps || []).find(x => x.n === n);
  if (!s) return;
  composerArm('chat', stepReplyOf(a, s, outcome));
  focusAsk(a.id);
}
function stepReplyOf(a, s, outcome) {
  const outcomes = [{ value: 'done', label: 'Did it' }, { value: 'wont', label: 'Skip' }, { value: '', label: 'Reply' }];
  return {
    ref: 'step', id: (a.cal_id || a.id) + '.' + s.n, card: 'ask:' + a.id, title: s.title || '', kind: 'step', label: 'Step',
    outcomes, outcome: outcome || '',
    means: { done: 'ticked off when you send', wont: 'skipped when you send', '': 'the step stays open — your words go to the session' },
    href: `#/sessions/${a.thread_id || chatState.id}/${a.id}`,
  };
}

// A rec card's three buttons arm the chat's composer, as an ask's do. Send
// goes through the Recs page's own /decide or /reply (chatSendNow), so the
// row is the same either place.
function armRecReply(id, outcome) {
  const r = chatState.cards['rec:' + id];
  if (!r) return;
  composerArm('chat', recReplyOf(r, outcome));
  focusAsk(r.id);
}

// The card a rec is answered through — the chat's bar and the Recs page's
// box, one shape. `fixed`: the Recs page's box sits ON the rec, so its title
// and × are not repeated inside it.
function recReplyOf(r, outcome, fixed) {
  return {
    ref: 'rec', id: r.id, title: r.title || '', kind: 'rec', label: '💡 Rec',
    outcomes: r.outcomes || [], outcome: outcome || '', means: outcomeMeans(r.outcomes),
    fixed: !!fixed, href: `#/recs/${r.id}`,
  };
}

// outcomeMeans (what each pick does when sent) lives in composer.js, which
// draws the line and must load without this file (the calendar's boxes).

// An approval card's three buttons arm the same composer (2026-09-17:
// "the buttons really just allow you to send a message in the box… this could
// just fit naturally into the way that the other cells work"). Send posts one
// prompt naming action:<id> with the pick; the hub decides the row from it
// (an approved one starts running) and the session wakes with the frame —
// the same row /actions/{id}/approve writes, the same decider code it needs
// (chatSend asks for it once). The chips and their lines are the hub's
// (action.outcomes, each with its hint).
function armActionReply(id, outcome) {
  const a = chatState.cards['action:' + id];
  if (!a) return;
  composerArm('chat', actionReplyOf(a, outcome));
  focusAsk(a.id);
}
function actionReplyOf(a, outcome) {
  return {
    ref: 'action', id: a.id, title: a.title || '', kind: 'action', label: '🔴 Approval',
    outcomes: a.outcomes || [], outcome: outcome || '', means: outcomeMeans(a.outcomes),
    href: `#/sessions/${a.thread_id || chatState.id}/${a.id}`, focus: 'focusAsk',
  };
}
// A calendar row's Approve/Deny (views/calendar.js) opens the session at the
// card with that pick armed — the composer is there, not on the calendar.
async function openApprove(a, outcome) {
  if (!a.thread_id) return;
  // Re-read from the hub, as openRespond does: the row carries only the id,
  // the card's words (outcomes) are the hub's.
  const full = await get('/actions/' + encodeURIComponent(a.id)).catch(() => a);
  armedReply = { thread_id: a.thread_id, re: actionReplyOf(full, outcome) };
  location.hash = `#/sessions/${a.thread_id}/${a.id}`;
}

// ---- the chat's spec: what its box says, and where Send posts ----
function chatComposerSpec(running) {
  return {
    placeholder: st => {
      const re = st.re;
      // Several strips: the box says where its words go (#269).
      if (re && st.also.length) return `One message to ${chatState.title || 'this session'}, sent with ${st.also.length === 1 ? 'both answers' : `all ${st.also.length + 1} answers`} (optional)`;
      if (re && re.ref === 'rec') return re.outcome ? 'Your note to the session (optional)' : 'Your line — it goes to the session, the rec stays open';
      if (re && re.ref === 'action') return re.outcome ? 'Your note to the session (optional)' : 'Your line — it goes to the session, the proposal stays open';
      if (re) return re.outcome ? 'Anything to add (optional)' : 'Your answer…';
      return running ? 'Steer it while it works…' : 'Message…';
    },
    // Everything typed here goes now, to this session — no "which session",
    // no "when" (2026-09-28: "we don't need these dropdowns because
    // they're never going to be used"). A new session is + New session.
    targets: [], when: false,
    // No `check`: the one rule a rec answer had was Later's date, and Later is
    // gone (2026-09-09). Anything else here is a prompt, which the hub queues
    // to the minute whichever session it names.
    send: chatSend,
    after: () => (chatState.id ? refreshThread(chatState.id, true) : null),
    // The cards' rows follow the strip (chatPaintArmed).
    armed: chatPaintArmed,
  };
}

// Three roads out of one box, by what is armed above it.
async function chatSend(p) {
  if (chatState.about) p = { ...p, text: aboutWrap(p.text) };
  const re = p.re;
  // Anything going into THIS chat now counts "sending · N s" under the chat
  // until it lands (refreshThread ends it); a send the hub refused ends it
  // here.
  // A pick sent with no words leaves no message of the owner's to wait for.
  const intoThisChat = p.when === 'now' && p.target !== 'new' && !!((p.text || '').trim() || (p.refs || []).length);
  if (intoThisChat) {
    chatState.sendingSince = Date.now(); chatState.sendingAfter = chatState.lastMsgID;
    paintWorking(chatState.running, chatState.thread);
  }
  try {
    await chatSendNow(p, re);
  } catch (e) {
    if (intoThisChat) { chatState.sendingSince = 0; paintWorking(chatState.running, chatState.thread); }
    throw e;
  }
}

async function chatSendNow(p, re) {
  if (re && p.also && p.also.length) {
    // Several cards, one message (2026-09-17): ONE prompt naming every
    // card with its pick — the hub closes each by its own rule (a read
    // closes, done/wont claims the ask, accepted/declined is written on the
    // rec's ledger row exactly as /recs/{id}/decide would) and the session
    // gets one frame per card over his words. Always now, this session.
    const replies = [re, ...p.also].map(r => ({ ref: r.ref + ':' + r.id, outcome: r.outcome || '' }));
    await withDecider(d => post('/prompts?via=web', { target: 'new-or:' + chatState.id, text: p.text, attachments: p.refs, replies }, d));
    toast(`sent — ${replies.length} cards`);
    refreshBadges();
    return;
  }
  if (re && re.ref === 'rec') {
    // The Recs page's own calls (recs.js recSend): the hub records the
    // decision and relays it into the rec's session as a prompt answering
    // rec:<id>, so either surface leaves the same "↩ Accepted · <rec>" line.
    const body = { by: OWNER, note: p.text, deliver: p.target === 'new' ? 'new' : 'source', attachments: p.refs };
    let out;
    if (p.outcome) {
      body.status = p.outcome;
      out = await post(`/recs/${re.id}/decide`, body);
    } else {
      out = await post(`/recs/${re.id}/reply`, body);
    }
    toast(out && out.delivery_error ? `${p.outcome || 'sent'}, but: ${out.delivery_error}` : p.outcome || 'sent');
    refreshBadges();
    return;
  }
  if (!re && p.target === 'this' && p.when === 'now') {
    await post(`/threads/${chatState.id}/messages`, { text: p.text, attachments: p.refs, via: 'console' });
    // His own message lands in view, as on the desktop: Send is the one time
    // the chat scrolls for him.
    const box = document.getElementById('msgs');
    if (box) box.scrollTop = box.scrollHeight;
    return;
  }
  // `new-or:<id>` and not the bare id: an ended session must not swallow words
  // meant for tomorrow — the hub starts a fresh one instead. An answer to a
  // card always goes this way: the reference and the outcome travel as data
  // (`in_reply_to`), and the outcome closes the card at POST time even when
  // the words are aimed at tomorrow. An approval (`action:`) with a pick
  // decides the row at POST time too, and the hub wants the decider code for
  // that — withDecider asks once and remembers it.
  const body = composerTiming({ target: p.target === 'new' ? 'new' : 'new-or:' + chatState.id, text: p.text, attachments: p.refs }, p);
  if (re) { body.in_reply_to = re.ref + ':' + re.id; body.outcome = p.outcome; if (p.target === 'new') body.title = re.title.slice(0, 80); }
  await withDecider(d => post('/prompts?via=web', body, d));
  toast(p.when !== 'now' ? 'queued' : p.target === 'new' ? 'sent to a new session' : re && re.ref === 'action' && p.outcome ? p.outcome : 'sent');
  refreshBadges();
}

// The card buttons that do NOT go through the composer: the silent closes
// (Dismiss; a read's Read) and their undo (Reopen). One POST, nothing
// relayed, nobody told, then the chat redraws with the card folded or back.
// `note` is the resolution written on an ask: the read card's white Read
// button sends the hub's own word for its one outcome ("Read it"), so the
// closed card says what he did and the hub folds it like a dismissed one.
async function cardMove(path, body, word, id) {
  const ok = await act(() => post(path, body), word, async () => { await refreshThread(chatState.id, true); refreshBadges(); });
  // A refused close: the redraw may keep the same node, so the grey comes off here.
  if (!ok && id) document.getElementById('ask-card-' + id)?.classList.remove('closing');
  return ok;
}
// The card folds at the press, like the desktop's, not after the thread's
// seven reads come back; a refused close redraws it open again.
const resolveAsk = (id, state, note) => {
  const el = document.getElementById('ask-card-' + id);
  if (el && state !== 'open') el.classList.add('closing');
  if (state !== 'open') composerForget('chat', 'ask', id);
  return cardMove(`/asks/${id}/resolve`, note ? { state, note } : { state }, note || 'ask ' + state, id);
};
// cardFold: THE Dismiss (back=false) and Reopen (back=true) of every chat
// card — one call, the endpoint per card kind in this one table (three
// hand-written pairs until review-primitives step 7). A rec's dismiss is the
// hub's `expired` with the note "dismissed" (store.RecDismissed).
const CARD_FOLD = {
  ask: (id, back) => [`/asks/${id}/resolve`, { state: back ? 'open' : 'dismissed' }, back ? 'ask open' : 'ask dismissed'],
  action: (id, back) => [`/actions/${id}/${back ? 'reopen' : 'dismiss'}?via=web`, {}, back ? 'reopened' : 'dismissed'],
  rec: (id, back) => [`/recs/${id}/decide`, back ? { status: 'proposed' } : { status: 'expired', note: 'dismissed' }, back ? 'reopened' : 'dismissed'],
};
const cardFold = (ref, id, back) => {
  const el = document.getElementById('ask-card-' + id);
  if (el && !back) el.classList.add('closing');
  if (!back) composerForget('chat', ref, id);
  return cardMove(...CARD_FOLD[ref](id, back), id);
};
// recHide: a rec's Hide in its chat (hidden=true) and Show in chat on Recs
// (false). Only hidden_at moves: the rec stays open on Recs.
const recHide = (id, hidden) => {
  const el = document.getElementById('ask-card-' + id);
  if (el && hidden) el.classList.add('closing');
  if (hidden) composerForget('chat', 'rec', id);
  return cardMove(`/recs/${id}/hide`, { hidden }, hidden ? 'hidden from its chat' : 'back in its chat', id);
};

// ---- the chat's own wiring ----
// The box itself is wireComposer (composer.js). What is only the chat's: the
// whole transcript is a drop zone too, and a run's <details> remember what he
// opened across the 5 s redraw.
function wireChat() {
  wireComposer('chat');
  const msgs = document.getElementById('msgs');
  if (!msgs) return;
  wireDrop(msgs, 'chat');
  // <details> toggles do not bubble; capture them so an opened row stays
  // open when the chat redraws. A row is shut by default (data-def), so only
  // an open one is remembered.
  msgs.addEventListener('toggle', e => {
    const el = e.target, k = el.dataset && el.dataset.k;
    if (!k) return;
    if (String(+el.open) === el.dataset.def) chatState.open.delete(k);
    else chatState.open.set(k, el.open);
  }, true);
  const draft = document.getElementById(cdom('chat') + '-draft');
  if (draft) draft.focus();
}

