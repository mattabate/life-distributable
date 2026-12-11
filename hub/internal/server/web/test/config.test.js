// Tests for views/config.js's Team card, the org chart: the owner on top, a
// card per role that reports to the owner, its own reports listed inside a
// step in per level, the emblems of the goals it owns on its top line.
// `ops/webcheck.sh` runs these (node --test). The roles and goals below are
// invented and hold no personal data.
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

const st = {};
const goals = [
  { id: 'get-fit', title: 'Get fit', status: 'active', emblem: { symbol: 'goal', hue: 20 } },
  { id: 'eat-well', title: 'Eat well', status: 'active', emblem: { symbol: 'goal', hue: 140 } },
];
const personas = [
  { key: 'staff', role: 'Chief of staff', reports_to: '', goals: [], session: 'calendar' },
  { key: 'coach', role: 'Fitness coach', reports_to: 'staff', goals: ['get-fit', 'eat-well'], session: 'sam-1' },
  { key: 'chef', role: 'Chef', reports_to: 'coach', goals: ['eat-well', 'gone'], session: '' },
  { key: 'scout', role: 'Researcher', reports_to: 'ghost', goals: [], session: 'kim-2' },
];
const sessions = [
  { id: 'calendar', persona: 'staff', title: 'Alex' },
  { id: 'sam-1', persona: 'coach', title: 'Sam' },
  { id: 'kim-2', persona: 'scout', title: 'Kim' },
];
const cards = html => html.split('<div class="cfg-ocard">').slice(1);

test('team: the owner on top, a card per role under the owner, reports inside', () => {
  const html = cfgTeamHTML(st, personas, sessions, goals);
  assert.match(html, /<div class="cfg-me">You<\/div>/);
  assert.match(cfgTeamHTML({ owner_name: 'Robin' }, personas, sessions, goals), /<div class="cfg-me">Robin<\/div>/, "hub.json's owner_name on top");
  assert.match(cfgTeamHTML({ owner_name: '  ' }, personas, sessions, goals), /<div class="cfg-me">You<\/div>/);
  assert.match(cfgTeamHTML({ owner_name: '<b>' }, personas, sessions, goals), /<div class="cfg-me">&lt;b&gt;<\/div>/);
  assert.match(cfgTeamHTML(null, personas, sessions, goals), /<div class="cfg-me">You<\/div>/, 'no settings: the chart still draws');
  assert.ok(!html.includes('switch') && !html.includes('team_mode'), 'no switches (#259)');
  const cs = cards(html);
  assert.equal(cs.length, 2, 'Alex, and Kim whose boss is no role');
  assert.match(cs[0], /class="nm" href="#\/sessions\/calendar">Alex</);
  assert.match(cs[0], /class="role muted"[^>]*>Chief of staff</);
  assert.match(cs[1], />Kim</);
  // Sam reports to Alex (a row in Alex's card), the chef to Sam (a step in).
  const reps = cs[0].split('<div class="cfg-orep"').slice(1);
  assert.equal(reps.length, 2);
  assert.match(reps[0], /^>/, 'Sam is the first level: no indent');
  assert.match(reps[0], /<strong>Sam<\/strong><span class="muted">Fitness coach<\/span>/);
  assert.match(reps[1], /^ style="padding-left:10px"/, 'the chef a step in');
  assert.match(reps[1], /<span class="cfg-who"><strong>Chef<\/strong>/, 'no session: a name, not a link');
});

test('team: a role carries the emblems of the goals it owns, unknown ids dropped', () => {
  const html = cfgTeamHTML(st, personas, sessions, goals);
  const sam = html.split('<strong>Sam</strong>')[1].split('<div class="cfg-orep"')[0];
  assert.equal((sam.match(/href="#\/goals\//g) || []).length, 2);
  // The name is the console's own tip card, not the browser's tooltip.
  assert.match(sam, /aria-label="Get fit" data-tip="\{&quot;title&quot;:&quot;Get fit&quot;\}"/);
  assert.doesNotMatch(sam, / title="/);
  const chef = html.split('<strong>Chef</strong>')[1];
  assert.equal((chef.split('</div>')[0].match(/href="#\/goals\//g) || []).length, 1, 'eat-well only');
});

test('team: biggest teams first, ties in their order', () => {
  const n = { a: 2, b: 3, c: 1, d: 5, e: 3, f: 0 };
  assert.deepEqual(cfgOrgBySize(Object.keys(n), k => n[k]), ['d', 'b', 'e', 'a', 'c', 'f']);
  // Drawn as one grid, no columns: the team of two comes first.
  const many = ['a', 'b', 'c', 'd'].map(k => ({ key: k, role: k.toUpperCase(), reports_to: '', goals: [] }));
  many.push({ key: 'e', role: 'E', reports_to: 'c', goals: [] }, { key: 'f', role: 'F', reports_to: 'c', goals: [] });
  const html = cfgTeamHTML(st, many, [], goals);
  assert.ok(!html.includes('cfg-ocol'));
  assert.deepEqual([...html.matchAll(/class="nm">([A-Z])</g)].map(m => m[1]), ['C', 'A', 'B', 'D']);
});

test('team: no roles, the empty line; a failed load, the retry', () => {
  assert.match(cfgTeamHTML(st, [], [], goals), /No roles yet/);
  assert.match(cfgTeamHTML(st, null, [], goals), /the team/);
});

test('devices: a Mac draws Audio then its switch on the name line, no Stop, even mid-line', () => {
  const html = cfgDevicesHTML({ uptime_s: 7200, time_zone: 'UTC' }, { devices: [
    { device: 'studio', kind: 'mac', hub: true, audio: true, saying: true, line: 'ear-1' },
    { device: 'macbook-pro', kind: 'mac', audio: false, ears: 'speakers' },
  ] });
  const macs = html.split('<label class="cfg-setting cfg-mac">').slice(1);
  assert.equal(macs.length, 2);
  assert.match(macs[0], /<strong>studio · hub<\/strong><span class="cfg-vol"><span class="small muted">Audio<\/span><span class="switch"><input type="checkbox" checked onchange="setMacAudio\(&quot;studio&quot;, this.checked\)">/);
  assert.match(macs[0], /saying a card · up 2h · UTC/);
  assert.match(macs[1], /<strong>MacBook<\/strong><span class="cfg-vol">[^]*<input type="checkbox" onchange=/, 'off: unchecked');
  assert.ok(!/Stop|stopMacLine/.test(html), 'no Stop button');
  assert.match(html, /<strong>Phone<\/strong>/);
});
