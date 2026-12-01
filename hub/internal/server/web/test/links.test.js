// views/links.js, a link (the owner's seat in another hub's chat): its row
// on the Sessions list, its pane's cards and messages, and its box's Send.
// Everything in the pane is the other hub's words, so the fixtures carry
// markup that must come out escaped. The page's fetches are stubbed; the
// fixtures hold no personal data.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const els = {};
const el = id => els[id] || (els[id] = { id, hidden: false, innerHTML: '', textContent: '', dataset: {}, scrollTop: 0, scrollHeight: 0, clientHeight: 0,
  querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, classList: { add() {}, remove() {}, toggle() {} } });
globalThis.document = { getElementById: el, querySelectorAll: () => [], addEventListener() {} };
globalThis.window = globalThis;
globalThis.location = { hash: '' };
globalThis.setInterval = () => 0;
globalThis.setTimeout = () => 0;
vm.runInThisContext(fs.readFileSync(path.join(__dirname, '..', 'ui.js'), 'utf8'), { filename: 'ui.js' });
globalThis.route = { gen: 0 };
globalThis.onLeave = globalThis.onLeave || [];
vm.runInThisContext(fs.readFileSync(path.join(__dirname, '..', 'composer.js'), 'utf8'), { filename: 'composer.js' });
vm.runInThisContext(fs.readFileSync(path.join(__dirname, '..', 'views', 'threads.js'), 'utf8'), { filename: 'threads.js' });
vm.runInThisContext(fs.readFileSync(path.join(__dirname, '..', 'views', 'links.js'), 'utf8'), { filename: 'links.js' });

const EMPTY = { count: 0, for_you: {}, first: {}, home: {}, open: {}, todo: {}, section: {}, pills: {}, sessions: [] };
globalThis.board = null;
globalThis.EMPTY_BOARD = EMPTY;
globalThis.loadBoard = async () => EMPTY;
globalThis.setBadge = () => {};
let links = [];
const chat = {
  cards: [{ title: 'Pick a <b>venue</b>', say: 'Two are free <i>that</i> weekend.', day: '2026-12-04' }, { title: 'Send the list', say: '' }],
  messages: [
    { id: 2, ts: new Date().toISOString(), from: 'you', text: 'Works for me <script>x()</script>' },
    { id: 1, ts: new Date().toISOString(), from: 'them', text: 'The call is at 2.\n<img src=x onerror=y()>' },
  ],
};
const posts = [];
const reads = [];
globalThis.get = async u => {
  reads.push(u);
  if (u.startsWith('/threads')) return [];
  if (u === '/recs') return { recs: [] };
  if (u === '/links') return { links };
  if (u.startsWith('/links/planner/chat')) return chat;
  throw new Error('unexpected ' + u);
};
globalThis.post = async (u, b) => { posts.push([u, b]); return { ok: true }; };

test('a link is one row on the Sessions list, titled by its title; none draws nothing', async () => {
  links = [];
  await drawList('');
  assert.doesNotMatch(el('list').innerHTML, /links/);
  links = [{ name: 'planner', title: 'Planner <3' }];
  await drawList('');
  const html = el('list').innerHTML;
  assert.equal(html.match(/class="side-row st-link"/g).length, 1);
  assert.match(html, /<a class="side-t" href="#\/links\/planner">Planner &lt;3<\/a>/);
  assert.doesNotMatch(html, /No sessions yet/);
  // Its pane open: the row is lit.
  await drawList('link:planner');
  assert.match(el('list').innerHTML, /class="side-row st-link on"/);
});

test('the pane draws the cards first, then both sides of the chat, every word escaped', async () => {
  Object.assign(linkState, { name: 'planner', msgs: [], cards: [], err: '' });
  await refreshLink('planner');
  const html = el('link-body').innerHTML;
  // Cards: title, its line when it has one, its day; no button without close.
  assert.match(html, /^<div class="ask read link-card">\s*<div class="t">Pick a &lt;b&gt;venue&lt;\/b&gt;<\/div>\s*<p class="said">Two are free &lt;i&gt;that&lt;\/i&gt; weekend.<\/p>\s*<div class="small muted">Fri, Dec 4<\/div>/);
  assert.match(html, /<div class="t">Send the list<\/div>\s*<\/div>/);
  assert.doesNotMatch(html, /<button/);
  assert.ok(html.indexOf('link-card') < html.indexOf('link-msgs'), 'cards before the messages');
  // Messages oldest first: theirs on the left, his (`you`) on his side.
  assert.match(html, /<div class="link-msg"><div class="link-text">The call is at 2.\n&lt;img src=x onerror=y\(\)&gt;<\/div>[^]*<div class="link-msg me"><div class="link-text">Works for me &lt;script&gt;x\(\)&lt;\/script&gt;<\/div>/);
  assert.doesNotMatch(html, /<script|<img|<b>|<i>/);
  // The next read asks only for what is newer; the cards are replaced whole.
  chat.cards = [];
  await refreshLink('planner');
  assert.equal(reads[reads.length - 1], '/links/planner/chat?after=2');
  assert.equal(linkState.msgs.length, 2, 'a repeated message is held once');
  assert.doesNotMatch(el('link-body').innerHTML, /link-card/);
});

test('a failed read says the hub\'s {error} on one line and keeps the chat', async () => {
  const saved = globalThis.get;
  globalThis.get = async () => { throw new Error('the other hub <did not answer>'); };
  await refreshLink('planner');
  globalThis.get = saved;
  const html = el('link-body').innerHTML;
  assert.match(html, /<div class="small err">the other hub &lt;did not answer&gt;<\/div>/);
  assert.match(html, /The call is at 2/);
});

test('Send posts {text} to the link\'s /say and reads the chat again', async () => {
  const spec = linkComposerSpec('planner');
  assert.equal(spec.check({ text: 'hi', refs: [] }), '');
  assert.notEqual(spec.check({ text: 'x'.repeat(4001), refs: [] }), '');
  const n = reads.length;
  await spec.send({ text: 'See you at 2.', refs: [] });
  assert.deepEqual(posts.pop(), ['/links/planner/say', { text: 'See you at 2.' }]);
  await spec.after();
  assert.ok(reads.slice(n).some(u => u.startsWith('/links/planner/chat')));
});

test('a picture goes as base64 with or without words, and his own comes back in his bubble from this browser\'s copy', async () => {
  const store = {};
  globalThis.localStorage = { getItem: k => store[k] ?? null, setItem: (k, v) => { store[k] = String(v); } };
  Object.assign(linkPicCache, { name: null, s: null });
  Object.assign(linkState, { name: 'planner', msgs: [], cards: [], err: '', picks: [] });
  chat.cards = [];
  chat.messages = [{ id: 1, ts: new Date().toISOString(), from: 'them', text: 'Send me the room.' }];
  await refreshLink('planner');
  const spec = linkComposerSpec('planner');
  assert.equal(spec.extra(), 0, 'nothing picked: an empty box stays empty');
  linkState.picks = [{ b64: 'AAAA', thumb: 'data:image/jpeg;base64,TTTT' }];
  assert.equal(spec.extra(), 1, 'a picked picture is a message');
  linkState.picking = 1;
  assert.equal(spec.check({ refs: [], text: '' }), 'Still making the pictures ready, a moment.', 'a box still loading says so');
  linkState.picking = 0;
  assert.match(spec.barHTML('link'), />Picture<\/button>[^]*accept="image\/\*"/);
  assert.notEqual(spec.check({ text: '', refs: ['sha256/x.png'] }), '', 'Attach\'s refs never go through a link');
  await spec.send({ text: '', refs: [] });
  assert.deepEqual(posts.pop(), ['/links/planner/say', { text: '', pictures: ['AAAA'] }]);
  assert.equal(linkState.picks.length, 0, 'the box is empty again');
  // The chat brings his message back with no picture: the copy fills it in.
  chat.messages = [{ id: 4, ts: new Date().toISOString(), from: 'you', text: '' }, { id: 5, ts: new Date().toISOString(), from: 'you', text: '' }];
  await refreshLink('planner');
  const html = el('link-body').innerHTML;
  assert.match(html, /<div class="link-msg me"><div class="link-pics"><img src="data:image\/jpeg;base64,TTTT" alt=""><\/div><span class="when">/);
  // One sent from elsewhere, with no copy here, says so.
  assert.match(html, /<div class="link-msg me"><div class="link-text muted">Picture<\/div>/);
  // Words only: no pictures key.
  await spec.send({ text: 'Thanks', refs: [] });
  assert.deepEqual(posts.pop(), ['/links/planner/say', { text: 'Thanks' }]);
  // Only a JPEG data URL from the store is drawn.
  linkPicCache.s.by[5] = ['javascript:alert(1)'];
  assert.doesNotMatch(linkBodyHTML(linkState), /javascript:/);
});

test('a picture shrinks until it is under 3.75 MB, or says it cannot', async () => {
  const saved = { linkDecode, linkJPEG, linkDataURL };
  const sides = [];
  globalThis.linkDecode = async () => ({ width: 4032, height: 3024 });
  globalThis.linkJPEG = async (img, side) => { sides.push(side); return { size: side > 1200 ? 5 << 20 : 1 << 20 }; };
  globalThis.linkDataURL = async () => 'data:image/jpeg;base64,QUJD';
  const p = await linkPicture({ name: 'IMG_1.HEIC' });
  assert.equal(p.b64, 'QUJD');
  assert.deepEqual(sides, [2048, 1536, 1152, 360], 'smaller until it fits, then the thumbnail');
  globalThis.linkJPEG = async () => ({ size: 5 << 20 });
  await assert.rejects(linkPicture({ name: 'x' }), /3.75 MB/);
  Object.assign(globalThis, saved);
});

test('a picture picked during a send stays in the box, and one still loading never lands in another link', async () => {
  const saved = { linkPicture, post };
  Object.assign(linkState, { name: 'planner', msgs: [], cards: [], err: '', picks: [{ b64: 'AAAA', thumb: 't1' }], picking: 0 });
  let answer;
  globalThis.post = (u, b) => { posts.push([u, b]); return new Promise(r => { answer = r; }); };
  const sending = linkComposerSpec('planner').send({ text: '', refs: [] });
  globalThis.linkPicture = async () => ({ b64: 'BBBB', thumb: 't2' });
  await linkPick({ files: [{ name: 'b.jpg' }], value: '' });
  answer({ ok: true });
  await sending;
  posts.pop();
  assert.deepEqual(linkState.picks.map(p => p.b64), ['BBBB'], 'only the sent one left the box');
  // Picked here, then he opens another link before it is ready.
  let ready;
  globalThis.linkPicture = () => new Promise(r => { ready = r; });
  linkState.picks = [];
  const picking = linkPick({ files: [{ name: 'c.jpg' }], value: '' });
  Object.assign(linkState, { name: 'other', picks: [], picking: 0 });
  globalThis.linkPicture = () => new Promise(() => {});
  linkPick({ files: [{ name: 'd.jpg' }], value: '' });
  ready({ b64: 'CCCC', thumb: 't3' });
  await picking;
  assert.equal(linkState.picks.length, 0, 'the other link\'s box stays empty');
  assert.equal(linkState.picking, 1, 'the first link\'s pick does not count down this link\'s own');
  Object.assign(globalThis, saved);
  Object.assign(linkState, { name: 'planner', picks: [], picking: 0 });
});

test('a card that carries close gets one button; it closes by key, a 409 just reads again', async () => {
  Object.assign(linkState, { name: 'planner', msgs: [], cards: [], err: '' });
  chat.cards = [
    { key: 'k"1', title: 'Bring the list', close: 'done' },
    { key: 'k2', title: 'The menu is set', close: 'read' },
    { key: 'k3', title: 'Pick a venue' },
    { key: 'k4', title: 'Odd one', close: 'approve' },
    { key: 'k5', title: 'Odder one', close: 'constructor' },
  ];
  await refreshLink('planner');
  const html = el('link-body').innerHTML;
  assert.equal((html.match(/onclick="linkClose\(this\)">(Done|Read it)</g) || []).length, 2, 'a decision and an unknown verb get no close');
  assert.equal((html.match(/data-verb="hide"/g) || []).length, 5, 'every card can be hidden, a decision too');
  // A poll started before a close answers after it: its cards are dropped.
  const all = chat.cards.slice(), real = globalThis.get;
  let answer;
  globalThis.get = () => { globalThis.get = real; return new Promise(r => { answer = r; }); };
  const slow = refreshLink('planner');
  chat.cards = all.filter(c => c.key !== 'k2');
  await linkClose({ dataset: { key: 'k2', verb: 'read' }, disabled: false });
  answer({ messages: [], cards: all });
  await slow;
  assert.ok(!linkState.cards.some(c => c.key === 'k2'), 'a stale read cannot bring a closed card back');
  posts.pop();
  chat.cards = all;
  assert.match(html, /data-key="k&quot;1" data-verb="done" onclick="linkClose\(this\)">Done<\/button>/);
  assert.match(html, /data-key="k2" data-verb="read" onclick="linkClose\(this\)">Read it<\/button>/);
  // Closed: the card goes at once, then the chat is read again.
  chat.cards = chat.cards.slice(1);
  const n = reads.length;
  await linkClose({ dataset: { key: 'k"1', verb: 'done' }, disabled: false });
  assert.deepEqual(posts.pop(), ['/links/planner/cards/close', { key: 'k"1', verb: 'done' }]);
  assert.ok(reads.slice(n).some(u => u.startsWith('/links/planner/chat')));
  assert.ok(!linkState.cards.some(c => c.key === 'k"1'));
  // Hide: the handle alone goes to cards/hide, and the card goes at once.
  const before = chat.cards;
  chat.cards = before.filter(c => c.key !== 'k3');
  await linkClose({ dataset: { key: 'k3', verb: 'hide' }, disabled: false });
  assert.deepEqual(posts.pop(), ['/links/planner/cards/hide', { key: 'k3' }]);
  assert.ok(!linkState.cards.some(c => c.key === 'k3'), 'a hidden card is gone');
  chat.cards = before;
  // 409: no error line, just a fresh read. Another failure says its {error}.
  const saved = globalThis.post;
  globalThis.post = async () => { const e = new Error('that card changed'); e.status = 409; throw e; };
  await linkClose({ dataset: { key: 'k2', verb: 'read' }, disabled: false });
  assert.equal(linkState.err, '');
  await linkClose({ dataset: { key: 'k2', verb: 'hide' }, disabled: false });
  assert.equal(linkState.err, '', 'a stale hide reads again too');
  globalThis.post = async () => { const e = new Error('too many <today>'); e.status = 429; throw e; };
  const b = { dataset: { key: 'k2', verb: 'read' }, disabled: false };
  await linkClose(b);
  globalThis.post = saved;
  assert.match(el('link-body').innerHTML, /<div class="small err">too many &lt;today&gt;<\/div>/);
  assert.equal(b.disabled, false, 'it can be tapped again');
});
