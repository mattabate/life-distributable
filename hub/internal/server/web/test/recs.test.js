// views/recs.js, the Recs page's lines (2026-12-25): each open rec is its
// name on one line, a click unfolds that one's whole card in place, its title
// folds it back, one open at a time. A click with a modifier key held is the
// browser's own (a new tab on the rec's page). The fixtures hold no personal
// data.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

globalThis.document = { getElementById: () => null, querySelectorAll: () => [], addEventListener() {} };
globalThis.window = globalThis;
globalThis.location = { hash: '' };
globalThis.localStorage = { getItem: () => null, setItem() {} };
let draws = 0;
globalThis.route = {};
globalThis.render = () => { draws++; };
const web = path.join(__dirname, '..');
vm.runInThisContext(fs.readFileSync(path.join(web, 'ui.js'), 'utf8'), { filename: 'ui.js' });
vm.runInThisContext(fs.readFileSync(path.join(web, 'views', 'recs.js'), 'utf8'), { filename: 'recs.js' });
// The unfolded card's answer box is the composer's (sending.test.js has it);
// the fold is what is under test here.
globalThis.recDecideBox = () => '';

const list = [
  { id: 'rec-a', title: 'Try the first thing', status: 'open', domain: 'tools', kind: 'try' },
  { id: 'rec-b', title: 'Try the second thing', status: 'open', domain: 'tools', kind: 'try' },
];
const lines = () => (recListHTML(list).match(/class="rec-line"/g) || []).length;

test('recs lines: a click unfolds one, another click moves it, its own folds it', () => {
  assert.equal(lines(), 2);
  assert.equal(recUnfold('rec-a', {}), false);
  assert.equal(lines(), 1);
  assert.match(recListHTML(list), /Fold it back to its name[^>]*recUnfold\('rec-a', event\)/);
  assert.equal(recUnfold('rec-b', {}), false);
  assert.equal(lines(), 1);
  assert.match(recListHTML(list), /class="rec-line" href="#\/recs\/rec-a"/);
  assert.equal(recUnfold('rec-b'), false);
  assert.equal(lines(), 2);
  assert.equal(draws, 3);
});

test('recs lines: a click with a modifier key is left to the browser', () => {
  const before = draws;
  for (const key of ['metaKey', 'ctrlKey', 'shiftKey', 'altKey']) {
    assert.equal(recUnfold('rec-a', { [key]: true }), true, key);
    assert.equal(lines(), 2, key);
  }
  assert.equal(draws, before);
});
