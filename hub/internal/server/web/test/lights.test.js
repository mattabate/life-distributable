// Tests for views/lights.js and the Lights card on Configuration: the card
// only when a link says "lights", the page's bulbs, plugs and days, and
// that every word from the other hub is escaped. `ops/webcheck.sh` runs these
// (node --test). The bulbs and plugs below are invented.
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
load('views/lights.js');

test('the Lights card only when a link shares them', () => {
  assert.equal(cfgLightsHTML(null), '');
  assert.equal(cfgLightsHTML({ links: [{ name: 'planner', title: 'Planner' }] }), '');
  const html = cfgLightsHTML({ links: [{ name: 'planner', title: 'Planner' }, { name: 'home', title: 'Home <b>', lights: true }] });
  assert.match(html, /href="#\/lights"/);
  assert.match(html, /Shared by Home &lt;b&gt;/);
});

test('the page: bulbs with their state, plugs, the day', () => {
  const html = lightsPageHTML(
    { bulbs: [{ name: 'Lamp', room: 'Bedroom', online: true, on: true, dimming: 40, color: '#ff8800' }, { name: 'Porch', online: false }], colors: ['red', 'blue'] },
    { plugs: [{ name: 'Heater', room: 'Living room', online: true, on: false }] },
    { schedules: [{ which: 'Bathroom', slots: [{ days: 'mon-fri', from: '09:00', to: '10:00', color: 'red', dimming: 100 }] }] },
    { schedules: [{ which: 'Heater', slots: [{ from: '17:00', to: '23:00', power: 'on' }] }] });
  assert.match(html, /Bedroom · #ff8800 · 40%/);
  assert.match(html, /background:#ff8800/);
  assert.match(html, /<option>blue<\/option>/);
  assert.match(html, /offline/);
  assert.match(html, /Heater<\/strong>/);
  assert.match(html, /mon-fri · 09:00–10:00 · red · 100%/);
  assert.match(html, /17:00–23:00 · on/);
});

test('no plugs shared, nothing scheduled, and their words escaped', () => {
  const html = lightsPageHTML({ bulbs: [{ name: '<img src=x>', on: true, color: 'red;}' }] }, null, null, null);
  assert.ok(!html.includes('<img src=x>'));
  assert.match(html, /Plugs are not shared\./);
  assert.match(html, /Nothing on a schedule\./);
  assert.match(html, /background:#f5c542/);
});
