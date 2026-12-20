// Tests for views/cats.js and the Cats card on Configuration: the card only
// when a link says "cats", the page's cats and robots, its empty states, and
// that every word from the other hub is escaped. `ops/webcheck.sh` runs these
// (node --test). The cats and the robot below are invented.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

globalThis.document = { addEventListener() {}, querySelector: () => null, querySelectorAll: () => [], getElementById: () => null };
globalThis.window = { addEventListener() {} };
const load = f => vm.runInThisContext(fs.readFileSync(path.join(__dirname, '..', f), 'utf8'), { filename: f });
load('ui.js');
load('tip.js');
load('views/goals.js');
load('views/config.js');
globalThis.views = globalThis.views || {};
globalThis.registerPlace = globalThis.registerPlace || (() => {});
load('views/cats.js');

test('the Cats card only when a link shares them, beside Lights under one Home', () => {
  assert.equal(cfgCatsHTML(null), '');
  assert.equal(cfgHomeHTML(null), '');
  assert.equal(cfgCatsHTML({ links: [{ name: 'home', title: 'Home', lights: true }] }), '');
  const html = cfgCatsHTML({ links: [{ name: 'planner', title: 'Planner' }, { name: 'home', title: 'Home <b>', cats: true }] });
  assert.match(html, /href="#\/cats"/);
  assert.match(html, /Shared by Home &lt;b&gt;/);
  const both = cfgHomeHTML({ links: [{ name: 'home', title: 'Home', lights: true, cats: true }] });
  assert.match(both, /href="#\/lights"/);
  assert.match(both, /href="#\/cats"/);
  assert.equal((both.match(/<h4>Home<\/h4>/g) || []).length, 1);
});

test('the page: each cat, then each robot', () => {
  const now = Date.now();
  const days = [3, 4, 2, 5, 3, 4, 3, 2, 4, 0].map((visits, i) => ({ day: `2026-12-${String(11 + i).padStart(2, '0')}`, visits }));
  const html = catsPageHTML({
    configured: true, rows: 40,
    robots: [{ serial: 'R1-0001', name: 'Hall box', model: 'R1', online: true, state: 'ready', litter_pct: 72.4, drawer_pct: 91, drawer_full: true, clean_cycles: 1310, at: new Date(now - 5 * 60000).toISOString() },
      { serial: 'R1-0002', name: 'Upstairs', online: false, state: 'ready', litter_pct: 50, drawer_pct: 10, clean_cycles: 12, at: new Date(now - 3 * 3600000).toISOString() }],
    cats: [{ pet: 'p1', name: 'Mochi', visits: 34, visits_per_day: 3.4, pounds: 9.42, last_visit: new Date(now - 2 * 3600000).toISOString(), days },
      { pet: 'p2', name: 'Pepper', visits: 21, visits_per_day: 2, last_visit: new Date(now - 30 * 60000).toISOString(), days: [] }],
  });
  assert.match(html, /Configuration<\/a> \/ Cats/);
  assert.match(html, /Mochi<\/strong>/);
  assert.match(html, /9\.4 lb · 3\.4 visits a day · last visit 2h ago/);
  assert.match(html, /Pepper<\/strong>\s*<span class="small muted">2\.0 visits a day · last visit 30m ago/);
  assert.equal((html.match(/<i style="height:/g) || []).length, 10);
  assert.match(html, /height:100%" title="2026-12-14: 5 visits"/);
  assert.match(html, /height:0%" title="2026-12-20: 0 visits"/);
  assert.match(html, /Hall box<\/strong>/);
  assert.match(html, /online · ready/);
  assert.match(html, /Litter 72% · Drawer 91% · <span class="err">drawer full<\/span>/);
  assert.match(html, /1,310 clean cycles/);
  assert.match(html, /as of 5m ago/);
  assert.match(html, /Upstairs<\/strong>\s*<span class="small muted">offline<\/span>/);
});

test('empty states and their words escaped', () => {
  assert.match(catsPageHTML({ configured: false }), /No litter robots set up on that hub yet\./);
  const none = catsPageHTML({ configured: true, rows: 0, robots: [], cats: [] });
  assert.match(none, /No cats shared\./);
  assert.match(none, /No robots shared\./);
  const bad = catsPageHTML({ configured: true, cats: [{ pet: 'x', name: '<img src=x>', visits: 1, visits_per_day: 1, days: [{ day: '<b>', visits: 1 }] }], robots: [{ name: '<script>', online: true, state: '<i>', litter_pct: 1, drawer_pct: 1, clean_cycles: 1 }] });
  assert.ok(!bad.includes('<img src=x>'));
  assert.ok(!bad.includes('<script>'));
  assert.ok(!bad.includes('title="<b>'));
  assert.match(bad, /title="&lt;b&gt;: 1 visit"/);
  assert.ok(!bad.includes('online · <i>'));
  assert.match(bad, /online · &lt;i&gt;/);
});

test('a shape that is not a list draws as nothing, never throws', () => {
  const html = catsPageHTML({ configured: true, cats: { name: 'Mochi' }, robots: 'Hall box' });
  assert.match(html, /No cats shared\./);
  assert.match(html, /No robots shared\./);
  const odd = catsPageHTML({ configured: true, cats: [null, 3, { pet: 'p1', name: 'Mochi', visits_per_day: 1, days: 'many' }], robots: [null] });
  assert.match(odd, /Mochi<\/strong>/);
  assert.ok(!odd.includes('cat-bars'));
  assert.match(odd, /No robots shared\./);
  assert.match(catsPageHTML(null), /No cats shared\./);
});
