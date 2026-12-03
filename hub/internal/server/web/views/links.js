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
  Object.assign(linkState, { name, title: name, msgs: [], cards: [], err: '', picks: [], picking: 0 });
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
    <div class="composer-wrap"><div class="link-pics picks" id="link-picks" hidden></div>${composerHTML('link', linkComposerSpec(name))}</div>`;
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
    linkPicsClaim(name, linkState.msgs);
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
// it, its day. Its close button only when the card carries `close` (done on a
// thing to do, read on a read card); a decision has none and is answered in
// words. Any card with a `key` can be hidden: it leaves this view and stays
// open for that hub's owner.
const LINK_CLOSE = { done: 'Done', read: 'Read it' };
function linkCardHTML(c) {
  const close = Object.hasOwn(LINK_CLOSE, c.close)
    ? `<button class="sm" data-key="${esc(c.key)}" data-verb="${esc(c.close)}" onclick="linkClose(this)">${LINK_CLOSE[c.close]}</button>` : '';
  const btn = c.key
    ? `<div class="row">${close}<button class="sm" data-key="${esc(c.key)}" data-verb="hide" onclick="linkClose(this)" title="Take it off your view; it stays open for them">Hide</button></div>`
    : '';
  return `<div class="ask read link-card">
      <div class="t">${esc(c.title)}</div>
      ${c.say ? `<p class="said">${esc(c.say)}</p>` : ''}
      ${c.day ? `<div class="small muted">${esc(weekDay(c.day))}</div>` : ''}
      ${btn}
    </div>`;
}

// Close or hide one card by that hub's handle. Done (204, a second tap too)
// drops it at once; a card that changed or went (409) is just read again, no
// error; anything else says the hub's {error} on the pane's one line.
async function linkClose(btn) {
  const name = linkState.name, key = btn.dataset.key, verb = btn.dataset.verb;
  btn.disabled = true;
  try {
    const at = `/links/${encodeURIComponent(name)}/cards/`;
    await (verb === 'hide' ? post(at + 'hide', { key }) : post(at + 'close', { key, verb }));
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
// left; the text as written, line breaks kept. His own pictures sit above
// his words, from this browser's copy (the other hub's chat carries text
// only); one sent from elsewhere has no copy here and says "Picture".
function linkMsgHTML(m) {
  const pics = m.from === 'you' ? linkPicsOf(linkState.name, m.id) : [];
  const text = m.text ? `<div class="link-text">${esc(m.text)}</div>`
    : pics.length ? '' : `<div class="link-text muted">${m.from === 'you' ? 'Picture' : ''}</div>`;
  return `<div class="link-msg${m.from === 'you' ? ' me' : ''}">${pics.length ? `<div class="link-pics">${pics.map(src => `<img src="${esc(src)}" alt="">`).join('')}</div>` : ''}${text}<span class="when">${esc(dayWhen(m.ts))}</span></div>`;
}

// The box: words and up to four pictures, no route, no time. A picture
// goes through Picture only, never Attach: Attach would store it on this hub.
function linkComposerSpec(name) {
  return {
    targets: [], when: false, attach: false, mic: false,
    barHTML: () => `<button class="sm" onclick="document.getElementById('link-pic-file').click()">Picture</button>
      <input type="file" id="link-pic-file" accept="image/*" multiple hidden onchange="linkPick(this)">`,
    extra: () => linkState.picks.length || linkState.picking,
    check: p => p.refs.length ? 'Add pictures with the Picture button.' : p.text.length > 4000 ? 'Too long: 4000 characters at most.'
      : linkState.picking ? 'Still making the pictures ready, a moment.' : '',
    send: async p => {
      const picks = linkState.picks.slice(), last = linkState.msgs.length ? linkState.msgs[linkState.msgs.length - 1].id : 0;
      const body = { text: p.text };
      if (picks.length) body.pictures = picks.map(x => x.b64);
      await post(`/links/${encodeURIComponent(name)}/say`, body);
      if (picks.length) linkPicsSent(name, last, p.text, picks.map(x => x.thumb));
      // Only the sent ones: a picture picked while this one was on its way stays.
      for (const x of picks) { const i = linkState.picks.indexOf(x); if (i >= 0) linkState.picks.splice(i, 1); }
      paintPicks();
    },
    after: () => refreshLink(name),
  };
}

// ---------- pictures ----------
// The door takes a JPEG, PNG, GIF or WebP of at most 3.75 MB, four a message,
// and refuses an iPhone's HEIC. So every picture is drawn here at most 2048
// px on its long side and sent as a JPEG, smaller again until it fits.
// picks = [{b64, thumb}] waiting in the box; thumb is a small JPEG data URL,
// kept in this browser once sent, since the other hub's chat brings back his
// words but never his pictures.
const LINK_PICS = 4, LINK_PIC_BYTES = 15 << 18, LINK_PIC_SIDE = 2048, LINK_THUMB_SIDE = 360, LINK_KEPT = 40;
Object.assign(linkState, { picks: [], picking: 0 });
onLeave.push(() => { linkState.picks = []; linkState.picking = 0; });

async function linkPick(input) {
  const files = [...(input.files || [])], name = linkState.name, picks = linkState.picks;
  input.value = '';
  const room = LINK_PICS - picks.length;
  if (files.length > room) composerShowErr('link', 'Four pictures a message at most.');
  linkState.picking++;
  try {
    for (const f of files.slice(0, Math.max(room, 0))) {
      let got;
      try { got = await linkPicture(f); } catch (e) { if (linkState.name === name) composerShowErr('link', e.message); }
      // He may have left this link meanwhile: its picture never joins another's box.
      if (linkState.name !== name || linkState.picks !== picks) return;
      if (got) picks.push(got);
      paintPicks();
    }
  } finally { if (linkState.picks === picks) linkState.picking = Math.max(0, linkState.picking - 1); }
}

// One file → {b64, thumb}: a JPEG under LINK_PIC_BYTES, or an error saying why.
async function linkPicture(file) {
  let img;
  try { img = await linkDecode(file); } catch { throw new Error(`${file.name || 'That file'} is not a picture this browser can open.`); }
  try {
    let side = LINK_PIC_SIDE, q = 0.85;
    for (let i = 0; i < 6; i++, side = Math.round(side * 0.75), q = Math.max(0.6, q - 0.1)) {
      const blob = await linkJPEG(img, side, q);
      if (blob && blob.size <= LINK_PIC_BYTES) {
        const thumb = await linkJPEG(img, LINK_THUMB_SIDE, 0.7);
        return { b64: (await linkDataURL(blob)).split(',')[1], thumb: await linkDataURL(thumb) };
      }
    }
    throw new Error('That picture would not fit under 3.75 MB.');
  } finally { if (typeof img.close === 'function') img.close(); }
}

async function linkDecode(file) {
  if (typeof createImageBitmap === 'function') {
    try { return await createImageBitmap(file); } catch { /* an <img> may still read it (Safari's HEIC) */ }
  }
  const url = URL.createObjectURL(file);
  try {
    const img = new Image();
    await new Promise((ok, bad) => { img.onload = ok; img.onerror = bad; img.src = url; });
    return img;
  } finally { URL.revokeObjectURL(url); }
}

// A white-backed JPEG of the picture, at most `side` px on its long side.
function linkJPEG(img, side, q) {
  const w = img.naturalWidth || img.width, h = img.naturalHeight || img.height;
  const k = Math.min(1, side / Math.max(w, h));
  const c = document.createElement('canvas');
  c.width = Math.max(1, Math.round(w * k)); c.height = Math.max(1, Math.round(h * k));
  const g = c.getContext('2d');
  g.fillStyle = '#fff';
  g.fillRect(0, 0, c.width, c.height);
  g.drawImage(img, 0, 0, c.width, c.height);
  return new Promise(ok => c.toBlob(ok, 'image/jpeg', q));
}

function linkDataURL(blob) {
  return new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = bad; r.readAsDataURL(blob); });
}

// The strip of picked pictures above the box, each with its ×.
function paintPicks() {
  const strip = document.getElementById('link-picks');
  if (!strip) return;
  strip.innerHTML = linkState.picks.map((p, i) =>
    `<span class="pick"><img src="${esc(p.thumb)}" alt=""><button class="sm" title="Remove" onclick="linkUnpick(${i})">×</button></span>`).join('');
  strip.hidden = !linkState.picks.length;
}

function linkUnpick(i) { linkState.picks.splice(i, 1); paintPicks(); }

// His sent pictures, kept in this browser per link: `sent` waits for its
// message to come back in the chat (the first of his after `after` with the
// same words), then is filed under that message's id. The newest LINK_KEPT
// messages' pictures are kept; a full store drops the oldest.
// The store is read once per link and held (a poll repaints every 10 s).
const linkPicCache = { name: null, s: null };
function linkPicStore(name) {
  if (linkPicCache.name === name) return linkPicCache.s;
  let s = null;
  try { s = JSON.parse(localStorage.getItem('link-pics:' + name)); } catch { /* none, or no storage */ }
  if (!s || !Array.isArray(s.sent) || !s.by || typeof s.by !== 'object') s = { sent: [], by: {} };
  Object.assign(linkPicCache, { name, s });
  return s;
}

function linkPicSave(name, s) {
  const ids = () => Object.keys(s.by).map(Number).sort((a, b) => a - b);
  for (const id of ids().slice(0, -LINK_KEPT)) delete s.by[id];
  s.sent = s.sent.slice(-8);
  for (;;) {
    try { localStorage.setItem('link-pics:' + name, JSON.stringify(s)); return; } catch {
      const old = ids();
      if (!old.length) return;
      for (const id of old.slice(0, Math.ceil(old.length / 2))) delete s.by[id];
    }
  }
}

function linkPicsSent(name, after, text, thumbs) {
  const s = linkPicStore(name);
  s.sent.push({ after, text: (text || '').trim(), thumbs });
  linkPicSave(name, s);
}

// File each waiting `sent` under its message, once the chat has it.
function linkPicsClaim(name, msgs) {
  const s = linkPicStore(name);
  if (!s.sent.length) return;
  const left = [];
  for (const p of s.sent) {
    const m = msgs.find(m => m.from === 'you' && Number(m.id) > Number(p.after) && !s.by[m.id] && (m.text || '').trim() === p.text);
    if (m) s.by[m.id] = p.thumbs; else left.push(p);
  }
  if (left.length === s.sent.length) return;
  s.sent = left;
  linkPicSave(name, s);
}

function linkPicsOf(name, id) {
  const got = linkPicStore(name).by[id];
  return Array.isArray(got) ? got.filter(x => typeof x === 'string' && x.startsWith('data:image/jpeg;base64,')) : [];
}
