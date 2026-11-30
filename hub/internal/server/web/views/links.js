// life hub — laptop console: one link, the owner's seat in another hub's chat.
// views.links — the Sessions list beside it is threads.js's drawList.
'use strict';
// ================= links =================
// A LINK IS ONE ROW ON THE SESSIONS LIST (shared/api.md, "Doors and links"):
// the owner is a guest in a role's chat on another hub, and `#/links/<name>`
// is that chat in the chat pane, the list beside it. The other hub decides
// what its door shows; this hub only passes it on. Everything in it is that
// hub's words, so every string is escaped and none goes through md().
// The pane: the open cards that hub shows its guest (one close button on
// those that carry `close`, nothing else),
// then the messages, his own (`from: you`) on his side, then the box. The
// chat is read every 10 s while the pane is open, only what is newer than
// the last message held; the cards come whole with each answer.
views.links = { draw: drawLink, redraw: () => render() };
registerPlace('links', { label: 'Link', view: 'views/links.js', phone: 'LinkView.swift', tab: 'sessions' });

// name/title = the open link; msgs = every message read so far, oldest
// first; cards = the last answer's; err = the last failed call's {error};
// timer = the poll, cleared when the route moves on; reads counts the reads
// started, and one started before the last close (below fresh) is dropped,
// so a slow poll cannot bring a closed card back.
const linkState = { name: '', title: '', msgs: [], cards: [], err: '', timer: 0, reads: 0, fresh: 0 };
const LINK_POLL = 10000;
onLeave.push(() => { clearInterval(linkState.timer); linkState.timer = 0; linkState.name = ''; });

// The links' rows on the Sessions list: GET /links, one row each, after the
// people with a status and before the idle grid. None = nothing drawn.
listRows.push(async activeID => {
  const r = await get('/links');
  return ((r && r.links) || []).map(l => linkRowHTML(l, activeID === 'link:' + l.name)).join('');
});

// One link on the list: the session row's markup, its name and no role or
// pill (the other hub's state is read only while its pane is open).
function linkRowHTML(l, on) {
  const href = '#/links/' + encodeURIComponent(l.name);
  return `
    <div class="side-row st-link${on ? ' on' : ''}" onclick="if(!event.target.closest('a'))location.hash='${escJS(href)}'">
      <div class="side-g3 norole"><a class="side-t" href="${esc(href)}">${esc(l.title || l.name)}</a><span class="side-st"></span></div>
    </div>`;
}

async function drawLink(view, rest) {
  const name = decodeURIComponent(rest[0] || '');
  if (!name) { location.replace('#/sessions'); return; }
  view.innerHTML = `
    <div class="pane list hide-narrow" id="list"></div>
    <div class="pane chat" id="chat"></div>`;
  Object.assign(linkState, { name, title: name, msgs: [], cards: [], err: '' });
  composerReset('link');
  clearDraft('link');
  await Promise.all([drawList('link:' + name), openLink(name)]);
  setRedraw(() => drawList('link:' + name, true), view, { typing: true });
  // Headless Chrome waits for the network to go quiet (ui.js HEADLESS).
  if (!HEADLESS) linkState.timer = setInterval(() => { if (!document.hidden) refreshLink(name).catch(() => {}); }, LINK_POLL);
}

// The pane's frame once (the head, the transcript, the box), then its title
// from GET /links and the first read of the chat.
async function openLink(name) {
  const el = document.getElementById('chat');
  if (!el) return;
  el.innerHTML = `
    <div class="chat-head">
      <button class="sm narrow-only" onclick="showList()">←</button>
      <div class="grow" style="min-width:0"><div class="trunc"><strong id="link-title">${esc(name)}</strong></div></div>
    </div>
    <div class="msgs" id="msgs"><div id="link-body"></div></div>
    <div class="composer-wrap">${composerHTML('link', linkComposerSpec(name))}</div>`;
  wireComposer('link');
  const gen = route.gen;
  get('/links').then(r => {
    const l = ((r && r.links) || []).find(x => x.name === name);
    const t = document.getElementById('link-title');
    if (!l || !t || gen !== route.gen || linkState.name !== name) return;
    linkState.title = l.title || name;
    t.textContent = linkState.title;
  }).catch(() => {});
  await refreshLink(name);
}

// One read of the chat: `after` the newest message held, so a poll carries
// only what is new; the cards are replaced whole. A failed read keeps what
// was drawn and says why on one line.
async function refreshLink(name) {
  if (linkState.name !== name) return;
  const gen = route.gen, n = ++linkState.reads;
  const last = linkState.msgs.length ? linkState.msgs[linkState.msgs.length - 1].id : 0;
  let r;
  try {
    r = await get(`/links/${encodeURIComponent(name)}/chat${last ? '?after=' + encodeURIComponent(last) : ''}`);
    linkState.err = '';
  } catch (e) {
    r = null;
    linkState.err = e.message;
  }
  if (linkState.name !== name || gen !== route.gen || n < linkState.fresh) return;
  if (r) {
    linkState.msgs = linkMerge(linkState.msgs, r.messages);
    linkState.cards = Array.isArray(r.cards) ? r.cards : [];
  }
  paintLink();
}

// Messages by id, each once, oldest first: a poll's answer may repeat one.
function linkMerge(have, got) {
  const by = new Map(have.map(m => [m.id, m]));
  for (const m of got || []) if (m && m.id != null) by.set(m.id, m);
  return [...by.values()].sort((a, b) => Number(a.id) - Number(b.id));
}

// The transcript, repainted in place (paint skips an unchanged one); the
// box under it is never redrawn, so his words stay. At the bottom before,
// at the bottom after.
function paintLink() {
  const box = document.getElementById('msgs'), body = document.getElementById('link-body');
  if (!box || !body) return;
  const end = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
  if (paint(body, linkBodyHTML(linkState)) && end) box.scrollTop = box.scrollHeight;
}

function linkBodyHTML(s) {
  return s.cards.map(linkCardHTML).join('')
    + `<div class="link-msgs">${s.msgs.map(linkMsgHTML).join('')}</div>`
    + (s.err ? `<div class="small err">${esc(s.err)}</div>` : '');
}

// A card the other hub shows its guest: its title, the line it says under
// it, its day. One button only when the card carries `close` (done on a thing
// to do, read on a read card) and its `key`; a decision has neither and stays
// that hub's owner's.
const LINK_CLOSE = { done: 'Done', read: 'Read it' };
function linkCardHTML(c) {
  const btn = c.key && Object.hasOwn(LINK_CLOSE, c.close)
    ? `<div class="row"><button class="sm" data-key="${esc(c.key)}" data-verb="${esc(c.close)}" onclick="linkClose(this)">${LINK_CLOSE[c.close]}</button></div>`
    : '';
  return `<div class="ask read link-card">
      <div class="t">${esc(c.title)}</div>
      ${c.say ? `<p class="said">${esc(c.say)}</p>` : ''}
      ${c.day ? `<div class="small muted">${esc(weekDay(c.day))}</div>` : ''}
      ${btn}
    </div>`;
}

// Close one card by that hub's handle. Closed (204, a second tap too) drops it
// at once; a card that changed or went (409) is just read again, no error;
// anything else says the hub's {error} on the pane's one line.
async function linkClose(btn) {
  const name = linkState.name, key = btn.dataset.key, verb = btn.dataset.verb;
  btn.disabled = true;
  try {
    await post(`/links/${encodeURIComponent(name)}/cards/close`, { key, verb });
    if (linkState.name === name) {
      linkState.cards = linkState.cards.filter(c => c.key !== key);
      linkState.fresh = linkState.reads + 1;
    }
  } catch (e) {
    if (e.status !== 409 && linkState.name === name) { linkState.err = e.message; paintLink(); btn.disabled = false; return; }
  }
  await refreshLink(name).catch(() => {});
}

// One message: his (`from: you`) on the right in his grey, theirs on the
// left; the text as written, line breaks kept.
function linkMsgHTML(m) {
  return `<div class="link-msg${m.from === 'you' ? ' me' : ''}"><div class="link-text">${esc(m.text)}</div><span class="when">${esc(dayWhen(m.ts))}</span></div>`;
}

// The box: words only (the other hub's door takes text), no route, no time.
function linkComposerSpec(name) {
  return {
    targets: [], when: false, attach: false, mic: false,
    check: p => p.refs.length ? 'Words only.' : p.text.length > 4000 ? 'Too long: 4000 characters at most.' : '',
    send: p => post(`/links/${encodeURIComponent(name)}/say`, { text: p.text }),
    after: () => refreshLink(name),
  };
}
