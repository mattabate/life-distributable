// life hub, laptop console: the home's litter robots and cats, `#/cats`.
// views.cats, opened from the Cats card under the data sources on
// Configuration (views/config.js cfgCatsHTML). They belong to another hub,
// the one the cats link reaches (shared/api.md, "Cats through a link"): the
// one read goes to this hub's /cats, which passes it on. Read-only: nothing
// here writes. The phone's twin is CatsView.swift.
'use strict';
// ================= cats =================

const catsOne = n => (Number(n) || 0).toFixed(1);
const catsPct = n => Math.round(Number(n) || 0) + '%';
// Every shape is the other hub's: a list that is not a list, or an entry that
// is not an object, draws as nothing rather than throwing.
const catsList = x => (Array.isArray(x) ? x : []).filter(e => e && typeof e === 'object');

// The last 10 days of visits as a tiny bar strip, oldest first, each bar's
// height against the busiest day; a day's count on hover.
function catsBarsHTML(days) {
  const ds = catsList(days).slice(-10);
  if (!ds.length) return '';
  const top = Math.max(1, ...ds.map(d => Number(d.visits) || 0));
  return `<span class="cat-bars" aria-label="Visits, last ${ds.length} days">${ds.map(d => {
    const v = Number(d.visits) || 0;
    return `<i style="height:${v ? Math.max(8, Math.round(v / top * 100)) : 0}%" title="${esc(`${d.day}: ${v} ${v === 1 ? 'visit' : 'visits'}`)}"></i>`;
  }).join('')}</span>`;
}

function catsCatLine(c) {
  return [c.pounds != null ? catsOne(c.pounds) + ' lb' : '', catsOne(c.visits_per_day) + ' visits a day',
    c.last_visit ? 'last visit ' + ago(c.last_visit) : ''].filter(Boolean).join(' · ');
}

function catsCatHTML(c) {
  return `<div class="lt-row"><div class="spread"><span><strong>${esc(c.name || c.pet)}</strong>
      <span class="small muted">${esc(catsCatLine(c))}</span></span>${catsBarsHTML(c.days)}</div></div>`;
}

function catsRobotHTML(r) {
  const off = r.online === false;
  const bits = [`Litter ${catsPct(r.litter_pct)}`, `Drawer ${catsPct(r.drawer_pct)}`];
  return `<div class="lt-row"><div class="spread"><span><strong>${esc(r.name || r.serial)}</strong>
      <span class="small muted">${esc([off ? 'offline' : 'online', off ? '' : r.state].filter(Boolean).join(' · '))}</span></span>
      <span class="small muted">${r.at ? 'as of ' + esc(ago(r.at)) : ''}</span></div>
    <div class="small">${esc(bits.join(' · '))}${r.drawer_full ? ' · <span class="err">drawer full</span>' : ''}
      <span class="muted"> · ${esc(num(r.clean_cycles))} clean cycles</span></div></div>`;
}

function catsPageHTML(c) {
  const head = `<div class="spread"><h2><a href="#/config">Configuration</a> / Cats</h2></div>`;
  if (c && c.configured === false) {
    return `<div class="pane wide">${head}<section class="card">${emptyHTML('No litter robots set up on that hub yet.')}</section></div>`;
  }
  const cats = catsList(c && c.cats), robots = catsList(c && c.robots);
  return `<div class="pane wide">${head}
    <section class="card"><h3>Cats</h3>${cats.length ? cats.map(catsCatHTML).join('') : emptyHTML('No cats shared.')}
      <div class="small muted mt6">Visits a day over the last 10 days; the bars are each day, oldest first.</div></section>
    <section class="card"><h3>Robots</h3>${robots.length ? robots.map(catsRobotHTML).join('') : emptyHTML('No robots shared.')}</section>
  </div>`;
}

// One read; no cats link (or the other hub not answering) is the page's error.
async function drawCats(view) {
  let c;
  try { c = await get('/cats'); } catch (e) {
    paint(view, `<div class="pane wide"><h2><a href="#/config">Configuration</a> / Cats</h2>${failHTML('the cats', 'pageRedraw()')}<div class="small muted">${esc(e.message)}</div></div>`);
    setRedraw(() => drawCats(view), view);
    return;
  }
  // Every 5 minutes: the other hub's door caps the reads.
  setRedraw(() => drawCats(view), view, { every: 300000 });
  paint(view, catsPageHTML(c));
}

views.cats = { draw: drawCats, redraw: () => (route.redraw ? pageRedraw() : render()) };
registerPlace('cats', { label: 'Cats', view: 'views/cats.js', phone: 'CatsView.swift', tab: 'config' });
