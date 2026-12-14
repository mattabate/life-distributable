// life hub — laptop console: the home's bulbs and plugs, `#/lights`.
// views.lights, opened from the Lights card under the data sources on
// Configuration (views/config.js cfgLightsHTML). They belong to another hub,
// the one the lights link reaches (shared/api.md, "Lights through a link"):
// every read and switch goes to this hub's /lights and /plugs, which pass it
// on. The phone's twin is LightsView.swift. The day schedules are shown, not
// edited here: a session sets them from words (`lifectl lights schedule`).
'use strict';
// ================= lights =================

// The last switch's trouble, one line at the top; '' when it went.
const lightsState = { failed: '' };
onLeave.push(() => { lightsState.failed = ''; });

function lightsBulbLine(b) {
  if (b.online === false) return [b.room, 'offline'].filter(Boolean).join(' · ');
  const bits = [b.room];
  if (b.on) {
    bits.push(b.scene_name || (b.scene ? 'scene ' + b.scene : '') || b.color || (b.temp ? b.temp + 'K' : ''));
    if (b.dimming != null) bits.push(b.dimming + '%');
  } else bits.push('off');
  return bits.filter(Boolean).join(' · ');
}

function lightsSwatch(b) {
  if (!b.on || b.online === false) return 'var(--line)';
  return /^#[0-9a-f]{6}$/i.test(b.color || '') ? b.color : '#f5c542';
}

function lightsSlotLine(s) {
  const bits = [s.days, `${s.from}–${s.to}`, s.power,
    s.scene ? s.scene + (s.speed != null ? ' at ' + s.speed : '') : '', s.color,
    s.temp ? s.temp + 'K' : '', s.dimming != null ? s.dimming + '%' : ''];
  return bits.filter(Boolean).join(' · ');
}

// One bulb: its dot, name and state, its switch; lit, a dimming slider
// (sent on release) and the colour words the other hub takes.
function lightsBulbHTML(b, colors) {
  const off = b.online === false, n = esc(b.name);
  const lit = b.on && !off ? `<div class="lt-more">
      <input type="range" min="10" max="100" step="5" value="${Number(b.dimming) || 100}" data-which="${n}" onchange="lightsSet(this.dataset.which, { dimming: Number(this.value) })" title="Brightness">
      ${colors.length ? `<select data-which="${n}" onchange="if(this.value)lightsSet(this.dataset.which, { color: this.value })"><option value="">Colour…</option>${colors.map(c => `<option>${esc(c)}</option>`).join('')}</select>` : ''}
    </div>` : '';
  return `<div class="lt-row">
    <div class="spread"><span><span class="dot" style="background:${esc(lightsSwatch(b))}"></span> <strong>${n}</strong>
      <span class="small muted">${esc(lightsBulbLine(b))}</span></span>
      <label class="switch"><input type="checkbox" ${b.on ? 'checked' : ''} ${off ? 'disabled' : ''} data-which="${n}" onchange="lightsSet(this.dataset.which, this.checked ? {} : { off: true })"><span></span></label></div>
    ${lit}</div>`;
}

function lightsPlugHTML(p) {
  const off = p.online === false, n = esc(p.name);
  return `<div class="lt-row"><div class="spread"><span><strong>${n}</strong>
      <span class="small muted">${esc([p.room, off ? 'offline' : ''].filter(Boolean).join(' · '))}</span></span>
      <label class="switch"><input type="checkbox" ${p.on ? 'checked' : ''} ${off ? 'disabled' : ''} data-which="${n}" onchange="lightsPlug(this.dataset.which, this.checked)"><span></span></label></div></div>`;
}

function lightsDayHTML(d) {
  return `<div class="lt-row"><strong>${esc(d.which)}</strong>${(d.slots || []).map(s => `<div class="small muted">${esc(lightsSlotLine(s))}</div>`).join('')}</div>`;
}

function lightsPageHTML(l, p, ld, pd) {
  const bulbs = l.bulbs || [], plugs = p ? p.plugs || [] : [];
  const days = [...((ld && ld.schedules) || []), ...((pd && pd.schedules) || [])];
  return `<div class="pane wide">
    <div class="spread"><h2><a href="#/config">Configuration</a> / Lights</h2></div>
    ${lightsState.failed ? `<div class="small err">${esc(lightsState.failed)}</div>` : ''}
    <section class="card"><h3>Bulbs</h3>${bulbs.length ? bulbs.map(b => lightsBulbHTML(b, l.colors || [])).join('') : emptyHTML('No bulbs shared.')}</section>
    <section class="card"><h3>Plugs</h3>${plugs.length ? plugs.map(lightsPlugHTML).join('') : emptyHTML(p ? 'No plugs shared.' : 'Plugs are not shared.')}</section>
    <section class="card"><h3>The day</h3>${days.length ? days.map(lightsDayHTML).join('') : emptyHTML('Nothing on a schedule.')}
      <div class="small muted mt6">Ask in a session to change one, such as "the heater on from six to eight".</div></section>
  </div>`;
}

// The bulbs are required (no lights link is the page's error); the plugs and
// both days are that hub's, and may not be shared yet.
async function drawLights(view) {
  let l;
  try { l = await get('/lights'); } catch (e) {
    paint(view, `<div class="pane wide"><h2><a href="#/config">Configuration</a> / Lights</h2>${failHTML('the lights', 'pageRedraw()')}<div class="small muted">${esc(e.message)}</div></div>`);
    setRedraw(() => drawLights(view), view);
    return;
  }
  const [p, ld, pd] = await Promise.all([get('/plugs').catch(() => null), get('/lights/schedule').catch(() => null), get('/plugs/schedule').catch(() => null)]);
  setRedraw(() => drawLights(view), view, { every: 30000 });
  paint(view, lightsPageHTML(l, p, ld, pd));
}

// One switch, then the page read again (the bulbs say what took); a refusal,
// or a bulb that did not answer, is the line at the top.
async function lightsSend(path, body) {
  try {
    const r = await post(path, body);
    const bad = ((r && r.results) || []).filter(x => !x.ok);
    lightsState.failed = bad.map(x => `${x.name}: ${x.error || 'did not take'}`).join(' · ');
  } catch (e) { lightsState.failed = e.message; }
  await pageRedraw();
}
function lightsSet(which, set) { return lightsSend('/lights', { which, ...set }); }
function lightsPlug(which, on) { return lightsSend('/plugs', { which, on }); }

views.lights = { draw: drawLights, redraw: () => (route.redraw ? pageRedraw() : render()) };
registerPlace('lights', { label: 'Lights', view: 'views/lights.js', phone: 'LightsView.swift', tab: 'config' });
