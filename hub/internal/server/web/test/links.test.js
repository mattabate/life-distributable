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
  // Cards: title, its line when it has one, its day; no buttons.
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
