'use strict';

// Temp Reader web app: the live progress of the session and starting new
// ones. The state comes from the /api/v2/events stream.
(() => {
  const API = 'api/v2';
  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s).replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

  let state = null; // The session view, or null.
  let stateAt = 0; // When the state was received (ms).
  let points = []; // The session history as [ms, temp, stage].
  let historyId = null; // The session ID the history belongs to.
  let liveTemp = null; // The latest reading of the sensor.
  let showStart = false; // The start panel was requested explicitly.
  let connected = false;

  // Formatting.
  const clock = (ms) => new Date(ms).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  const dur = (s) => {
    const m = Math.round(s / 60);
    if (s < 60) return `${Math.max(0, Math.round(s))} s`;
    return m < 60 ? `${m} min` : `${Math.floor(m / 60)} h ${m % 60} min`;
  };
  const mmss = (s) => {
    s = Math.max(0, Math.round(s));
    const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), r = String(s % 60).padStart(2, '0');
    return h ? `${h}:${String(m).padStart(2, '0')}:${r}` : `${m}:${r}`;
  };
  const eta = (s) => (s < 60 ? 'under 1 min' : `~${dur(s)}`);
  const fmtT = (v) => (Number.isInteger(v) ? String(v) : String(+v.toFixed(2)));
  const ms = (t) => (t ? Date.parse(t) : null);
  // Parses a Go duration string (e.g. 1h30m0s) into seconds.
  const goDur = (d) => {
    if (typeof d === 'number') return d;
    let s = 0;
    for (const [, n, u] of String(d || '').matchAll(/([\d.]+)(h|ms|m|s|us|µs|ns)/g)) {
      s += +n * { h: 3600, m: 60, s: 1, ms: 1e-3, us: 1e-6, 'µs': 1e-6, ns: 1e-9 }[u];
    }
    return s;
  };
  const summary = (s) => {
    if (s.type === 'reach') return `to ${fmtT(s.target)} °C`;
    if (s.type === 'hold') return `${fmtT(s.min)}–${fmtT(s.max)} °C for ${dur(goDur(s.duration))}`;
    return `for ${dur(goDur(s.duration))}`;
  };

  // The colour of a stage: heating, holding, cooling or a timer.
  function color(i) {
    const st = state.profile.stages[i];
    if (st.type === 'hold') return 'hold';
    if (st.type === 'timer') return 'time';
    const rs = state.stages[i];
    if (rs.direction) return rs.direction > 0 ? 'heat' : 'cool';
    // A future stage: compare with the temperature it starts from.
    let from = state.temp ?? st.target;
    for (let j = i - 1; j >= 0; j--) {
      const p = state.profile.stages[j];
      if (p.type === 'reach') { from = p.target; break; }
      if (p.type === 'hold') { from = (p.min + p.max) / 2; break; }
    }
    return st.target > from ? 'heat' : 'cool';
  }

  // Live elapsed seconds of the current hold or timer stage.
  function elapsed() {
    const st = state.profile.stages[state.stage], rs = state.stages[state.stage];
    let e = rs.elapsed;
    const counting = state.status === 'running' && (st.type === 'timer' ||
      (st.type === 'hold' && rs.bandEntered && (rs.inBand || st.onExit === 'continue')));
    if (counting) e += (Date.now() - stateAt) / 1000;
    return Math.min(e, goDur(st.duration));
  }

  let tt;
  function toast(msg) {
    const e = $('toast');
    e.textContent = msg;
    e.classList.add('on');
    clearTimeout(tt);
    tt = setTimeout(() => e.classList.remove('on'), 3000);
  }

  async function call(method, path, body) {
    try {
      const r = await fetch(`${API}/${path}`, {
        method,
        headers: body ? { 'Content-Type': 'application/json' } : {},
        body: body ? JSON.stringify(body) : undefined,
      });
      const data = await r.json().catch(() => null);
      if (!r.ok) throw new Error(data?.error || r.statusText);
      return data;
    } catch (e) {
      toast(`Failed: ${e.message}`);
      return null;
    }
  }

  async function loadHistory() {
    if (!state) return;
    const id = state.id;
    const data = await call('GET', 'session/history');
    if (data && state?.id === id) {
      points = data.points;
      historyId = id;
      schedule();
    }
  }

  async function loadProfiles() {
    const data = await call('GET', 'profiles');
    const list = data?.profiles || [];
    $('profiles').innerHTML = list.length ? list.map((p) => p.error
      ? `<li><button disabled><b>${esc(p.id)}</b><span class="err">${esc(p.error)}</span></button></li>`
      : `<li><button data-profile="${esc(p.id)}"><b>${esc(p.name)}</b><span>${esc(p.description || '')}</span>
         <span>${p.stages} stage${p.stages === 1 ? '' : 's'}</span></button></li>`).join('')
      : '<li class="mute">No profiles in /etc/tempreader/profiles.</li>';
  }

  async function start(body) {
    const v = await call('POST', 'session', body);
    if (v) {
      showStart = false;
      setState(v);
    }
  }

  function setState(v) {
    const changed = v?.id !== state?.id;
    state = v;
    stateAt = Date.now();
    if (state?.temp != null) liveTemp = state.temp;
    if (changed) {
      points = [];
      historyId = null;
      if (state) loadHistory();
    }
    schedule();
  }

  // Events.
  function connect() {
    const es = new EventSource(`${API}/events`);
    es.addEventListener('open', () => {
      connected = true;
      // Fill the gap while disconnected.
      loadHistory();
      schedule();
    });
    es.addEventListener('error', () => {
      connected = false;
      schedule();
    });
    es.addEventListener('state', (e) => setState(JSON.parse(e.data)));
    es.addEventListener('point', (e) => {
      const p = JSON.parse(e.data);
      if (state && historyId === state.id && (!points.length || p[0] > points[points.length - 1][0])) {
        points.push(p);
        schedule();
      }
    });
    es.addEventListener('reading', (e) => {
      const r = JSON.parse(e.data);
      if (!state || r.id === state.sensor) {
        liveTemp = r.temp;
        if (!state || !isActive()) schedule();
      }
    });
  }

  const isActive = () => state && (state.status === 'running' || state.status === 'waiting');

  let pending = false;
  function schedule() {
    if (!pending) {
      pending = true;
      requestAnimationFrame(() => { pending = false; render(); });
    }
  }

  function render() {
    $('live').classList.toggle('on', connected);
    $('livetext').textContent = connected
      ? `Live · ${location.hostname}${state ? ` · sensor ${state.sensor}` : ''}`
      : 'Reconnecting…';

    const startView = !state || showStart;
    $('start').hidden = !startView;
    $('run').hidden = startView;
    $('back').hidden = !state;

    if (startView) {
      document.documentElement.style.setProperty('--acc', 'var(--cool)');
      $('starttemp').textContent = liveTemp != null ? `The sensor reads ${liveTemp.toFixed(1)} °C.` : 'Waiting for the sensor…';
      if (state && isActive()) {
        showStart = false;
        schedule();
      }
      return;
    }

    renderRun();
  }

  function renderRun() {
    const P = state.profile, si = state.stage, s = P.stages[si], rs = state.stages[si];
    const now = Date.now(), active = isActive(), waiting = state.status === 'waiting';
    const v = state.temp;
    const acc = state.status === 'finished' ? 'ok' : state.status === 'stopped' ? 'mute' : color(si);
    document.documentElement.style.setProperty('--acc', `var(--${acc})`);
    document.title = `${v != null ? `${v.toFixed(1)} °C · ` : ''}${P.name}`;

    $('pname').textContent = P.name;
    $('pdesc').textContent = P.description || '';
    $('chip').textContent = {
      finished: 'Finished', stopped: 'Stopped',
      waiting: `Waiting · ${s.name} done`,
      running: `Stage ${si + 1} of ${P.stages.length} · ${s.name}`,
    }[state.status];
    $('temp').textContent = v != null ? v.toFixed(1) : '--.-';
    const tr = state.trend;
    $('trend').textContent = tr == null ? '' : Math.abs(tr) < 0.15 ? 'Steady'
      : `${tr > 0 ? 'Rising' : 'Falling'} ${Math.abs(tr).toFixed(1)} °C/min`;

    // Actions.
    $('ack').hidden = !state.needsAck;
    $('next').hidden = !active;
    $('next').textContent = waiting ? 'Next stage' : 'Skip stage';
    $('next').className = waiting ? 'primary' : '';
    $('stop').hidden = !active;
    $('new').hidden = active;

    $('focus').innerHTML = focus(s, rs, now);

    const started = ms(state.started), finish = ms(state.finish), end = ms(state.ended);
    const facts = [['Started', clock(started)], ['Elapsed', dur(((end || now) - started) / 1000)]];
    if (state.status === 'finished') facts.push(['Finished', clock(end)]);
    else if (state.status === 'stopped') facts.push(['Stopped', clock(end)]);
    else facts.push(['Expected finish', finish ? `~${clock(finish)}` : 'estimating…']);
    if (active && P.stages.slice(si).some((x, i) => x.type === 'reach' && color(si + i) === 'cool')) {
      const c = state.cooling;
      facts.push(['Cooling to', `${c.ambient.toFixed(1)} °C ${c.fitted ? '(measured)' : '(assumed)'}`]);
    }
    $('facts').innerHTML = facts.map(([a, b]) => `<dt>${a}</dt><dd class="num">${b}</dd>`).join('');

    renderSteps(now);
    renderLog();
    $('c').setAttribute('aria-label', `${s.name}: ${v != null ? v.toFixed(1) : 'no reading'} °C`);
    draw();
  }

  function focus(s, rs, now) {
    if (state.status === 'finished') {
      return `<div class="row"><span class="big good">Done</span><span class="lbl">at ${clock(ms(state.ended))}</span></div>`;
    }
    if (state.status === 'stopped') {
      return `<div class="row"><span class="big">Stopped</span><span class="lbl">at ${clock(ms(state.ended))}</span></div>`;
    }

    let h = '';
    if (state.sensorLost) h += '<p class="warn-t">No reading from the sensor.</p>';

    if (state.status === 'waiting') {
      const w = [...state.log].reverse().find((e) => e.kind === 'wait');
      return `${h}<div class="row"><span class="big">Your turn</span></div><p>${esc(w?.message || '')}</p>`;
    }

    const v = state.temp;
    const plan = state.plan[state.stage];

    if (s.type === 'reach') {
      const t0 = rs.startTemp ?? v, endAt = ms(plan?.end);
      const pct = v == null || t0 == null || t0 === s.target ? 0 : ((v - t0) / (s.target - t0)) * 100;
      h += `<div class="row"><span class="lbl">To ${fmtT(s.target)} °C</span><span class="big">${endAt ? eta((endAt - now) / 1000) : 'estimating…'}</span></div>
        <div class="bar"><i style="width:${Math.min(100, Math.max(0, pct))}%"></i></div>`;
      if (endAt) h += `<p class="lbl">Expected at ${clock(endAt)}</p>`;
      (s.alerts || []).forEach((a, i) => {
        const at = ms(state.alertEtas?.[i]);
        if (a.at != null && at) {
          h += `<p><b>${fmtT(a.at)} °C</b> ${esc(a.message.replace(/\.$/, ''))} in ${eta((at - now) / 1000).replace('~', 'about ')}</p>`;
        }
      });
      return h;
    }

    const total = goDur(s.duration), el = elapsed();

    if (s.type === 'timer') {
      return `${h}<div class="row"><span class="big">${mmss(total - el)}</span><span class="lbl">left of ${mmss(total)}</span></div>
        <div class="bar" style="--c:var(--time)"><i style="width:${(el / total) * 100}%"></i></div>
        <p class="lbl">Ends ${clock(now + (total - el) * 1000)}</p>`;
    }

    // Hold.
    const lo = s.min - 3, hi = s.max + 3, pc = (x) => Math.min(100, Math.max(0, ((x - lo) / (hi - lo)) * 100));
    let status;
    if (!rs.bandEntered) status = `<span class="lbl">The timer starts at ${fmtT(s.min)}–${fmtT(s.max)} °C</span>`;
    else if (v < s.min) status = `<span class="warn-t">Below ${fmtT(s.min)} °C, turn the heat up</span>`;
    else if (v > s.max) status = `<span class="warn-t">Above ${fmtT(s.max)} °C, turn the heat down</span>`;
    else status = '<span class="good">In the band</span>';
    const paused = rs.bandEntered && !rs.inBand && s.onExit !== 'continue';
    h += `<div class="row"><span class="big">${mmss(total - el)}</span><span class="lbl">left of ${mmss(total)}${paused ? ' · paused' : ''}</span></div>
      <div class="bar" style="--c:var(--hold)"><i style="width:${(el / total) * 100}%"></i></div>
      <div class="row">${status}${rs.bandEntered && !paused ? `<span class="lbl">ends ${clock(now + (total - el) * 1000)}</span>` : ''}</div>`;
    if (v != null) {
      h += `<div class="meterwrap"><div class="meter"><div class="band" style="left:${pc(s.min)}%;width:${pc(s.max) - pc(s.min)}%"></div>
        <div class="needle" style="left:${pc(v)}%"></div>
        <span class="tk" style="left:${pc(s.min)}%">${fmtT(s.min)}</span><span class="tk" style="left:${pc(s.max)}%">${fmtT(s.max)}</span></div></div>`;
    }
    return h;
  }

  function renderSteps(now) {
    const P = state.profile;
    $('steps').style.setProperty('--n', Math.min(P.stages.length, 4));
    $('steps').innerHTML = P.stages.map((x, i) => {
      const rs = state.stages[i], plan = state.plan[i] || {};
      const st = rs.ended ? 'done' : i === state.stage && isActive() ? 'active' : 'next';
      let pct = 0, meta = '';
      const ps = ms(plan.start), pe = ms(plan.end);
      if (st === 'done') {
        pct = 100;
        meta = `${clock(ms(rs.started))}–${clock(ms(rs.ended))} · ${dur((ms(rs.ended) - ms(rs.started)) / 1000)}`;
      } else if (st === 'active') {
        if (x.type === 'reach') {
          const t0 = rs.startTemp ?? state.temp;
          pct = state.temp == null || t0 === x.target ? 0 : ((state.temp - t0) / (x.target - t0)) * 100;
          meta = `Since ${clock(ms(rs.started))}${pe ? ` · ${eta((pe - now) / 1000)} left` : ''}`;
        } else {
          const total = goDur(x.duration), el = elapsed();
          pct = (el / total) * 100;
          meta = `${mmss(total - el)} left${pe ? ` · ends ${clock(pe)}` : ''}`;
        }
      } else if (rs.started) {
        meta = 'Not finished';
      } else if (ps && isActive()) {
        meta = `Starts ~${clock(ps)}${pe ? ` · ~${dur((pe - ps) / 1000)}` : ''}`;
      } else {
        meta = isActive() ? 'Planned' : 'Not started';
      }
      pct = Math.min(100, Math.max(0, pct));
      return `<li class="step ${st}" style="--c:var(--${color(i)})"><div class="sh"><span class="mk"></span><b>${esc(x.name)}</b>
        <span class="rule">${summary(x)}</span></div><div class="bar"><i style="width:${pct}%"></i></div><p class="meta num">${meta}</p></li>`;
    }).join('');
  }

  const kindClass = (e) => {
    if (e.kind === 'alert' || (e.kind === 'sensor' && e.priority === 'urgent')) return 'warn';
    if (e.kind === 'return' || e.kind === 'done') return 'ok';
    if (e.kind === 'info') return 'info';
    if (e.kind === 'stage' || e.kind === 'start' || e.kind === 'advance') return 'stage';
    return 'info';
  };

  function renderLog() {
    $('events').innerHTML = [...state.log].reverse().map((e) => `<li><time class="num">${clock(ms(e.time))}</time>
      <span class="ed k-${kindClass(e)}"></span><span>${esc(e.message)}</span>
      <span class="pr">${e.notify ? esc(e.priority) : 'app only'}</span></li>`).join('');
  }

  // The chart.
  function draw() {
    const svg = $('c');
    if (!state || $('run').hidden) return;
    const W = svg.clientWidth, H = svg.clientHeight;
    if (!W) return;

    const P = state.profile, now = Date.now(), active = isActive();
    const L = 34, Rm = 8, T = 30, B = 26, pw = W - L - Rm, ph = H - T - B;
    const t0 = ms(state.started);
    const last = points.length ? points[points.length - 1][0] : t0;
    const end = active ? Math.max(ms(state.finish) || 0, now, t0 + 10 * 60000) : Math.max(ms(state.ended) || 0, last);
    const xmax = end + (end - t0) * 0.04;

    // The temperature range of everything drawn.
    const vals = points.map((p) => p[1]).concat(state.forecast.map((p) => p[1]));
    P.stages.forEach((s) => {
      if (s.type === 'reach') vals.push(s.target);
      if (s.type === 'hold') vals.push(s.min, s.max);
      (s.alerts || []).forEach((a) => { if (a.at != null) vals.push(a.at); });
    });
    if (state.temp != null) vals.push(state.temp);
    let ymin = Math.floor((Math.min(...vals) - 3) / 10) * 10, ymax = Math.ceil((Math.max(...vals) + 3) / 10) * 10;
    if (!Number.isFinite(ymin)) { ymin = 0; ymax = 100; }
    const ystep = ymax - ymin > 40 ? 10 : 5;

    const x = (t) => L + ((t - t0) / (xmax - t0)) * pw;
    const y = (v) => T + (1 - (v - ymin) / (ymax - ymin)) * ph;
    const f1 = (n) => n.toFixed(1);
    let o = '';

    for (let v = ymin; v <= ymax; v += ystep) {
      o += `<line x1="${L}" x2="${W - Rm}" y1="${f1(y(v))}" y2="${f1(y(v))}" style="stroke:var(--line)"/><text x="${L - 6}" y="${f1(y(v) + 4)}" text-anchor="end">${v}</text>`;
    }
    const span = (xmax - t0) / 60000;
    const step = [1, 2, 5, 10, 15, 20, 30, 60, 120, 240].find((m) => (m / span) * pw >= 64) || 480;
    for (let t = Math.ceil(t0 / (step * 60000)) * step * 60000; t <= xmax; t += step * 60000) {
      o += `<text x="${f1(x(t))}" y="${H - 6}" text-anchor="middle">${clock(t)}</text>`;
    }

    const hline = (v, x0, x1, c, lab, dot, left, below) => `<line x1="${f1(x0)}" x2="${f1(x1)}" y1="${f1(y(v))}" y2="${f1(y(v))}" style="stroke:${c};stroke-width:1.5;stroke-dasharray:${dot ? '2 4' : '6 4'}"/>` +
      (x1 - x0 > 110 ? `<text x="${f1(left ? x0 + 6 : x1 - 6)}" y="${f1(y(v) + (below ? 16 : -5))}" text-anchor="${left ? 'start' : 'end'}">${lab}</text>` : '');

    P.stages.forEach((s, i) => {
      const rs = state.stages[i], plan = state.plan[i] || {};
      let a = ms(plan.start), b = ms(plan.end);
      if (!a) return;
      if (!b) b = i === state.stage && active ? now : a;
      const fut = !rs.started, c = `var(--${color(i)})`, x0 = x(a), x1 = x(b), w = Math.max(0, x1 - x0);
      o += `<rect x="${f1(x0)}" y="${T}" width="${f1(w)}" height="${f1(ph)}" style="fill:${c};opacity:${fut ? 0.035 : 0.07}"/>`;
      o += `<line x1="${f1(x0)}" x2="${f1(x1)}" y1="${T}" y2="${T}" style="stroke:${c};stroke-width:4;${fut ? 'stroke-dasharray:5 4;' : ''}"/>`;
      if (w > 58) o += `<text x="${f1(x0 + 4)}" y="${T - 9}" class="sl" style="fill:${c}">${esc(s.name)}</text>`;
      if (s.type === 'hold') {
        o += `<rect x="${f1(x0)}" y="${f1(y(s.max))}" width="${f1(w)}" height="${f1(y(s.min) - y(s.max))}" style="fill:${c};opacity:${fut ? 0.16 : 0.32}"/>`;
        if (w > 110) o += `<text x="${f1(x0 + 6)}" y="${f1(y(s.max) - 6)}">${fmtT(s.min)}–${fmtT(s.max)} °C</text>`;
      } else if (s.type === 'reach') {
        const down = color(i) === 'cool';
        o += hline(s.target, x0, x1, c, `target ${fmtT(s.target)} °C`, false, down, down);
        (s.alerts || []).forEach((al) => {
          const v = al.at ?? al.above ?? al.below;
          if (v != null) o += hline(v, x0, x1, 'var(--mute)', `alert ${fmtT(v)} °C`, true, true);
        });
      }
    });

    // The measured temperature, a polyline per stage.
    let seg = [], segStage = null;
    const flush = () => {
      if (seg.length > 1) o += `<polyline points="${seg.join(' ')}" style="fill:none;stroke:var(--${color(segStage)});stroke-width:2.5;stroke-linejoin:round"/>`;
    };
    for (const p of points) {
      if (p[2] !== segStage) {
        flush();
        // Join the segments.
        seg = seg.length ? [seg[seg.length - 1]] : [];
        segStage = p[2];
      }
      seg.push(`${f1(x(p[0]))},${f1(y(p[1]))}`);
    }
    flush();

    if (state.forecast.length > 1) {
      o += `<polyline points="${state.forecast.map((p) => `${f1(x(p[0]))},${f1(y(p[1]))}`).join(' ')}" style="fill:none;stroke:var(--mute);stroke-width:2;stroke-dasharray:3 5"/>`;
    }

    for (const e of state.log) {
      if (e.kind === 'start' || e.temp == null) continue;
      o += `<circle cx="${f1(x(ms(e.time)))}" cy="${f1(y(e.temp))}" r="4.5" class="k-${kindClass(e)}" style="stroke:var(--bg);stroke-width:1.5"><title>${clock(ms(e.time))} ${esc(e.message)}</title></circle>`;
    }

    const fin = ms(state.finish);
    if (active && fin && state.forecast.length) {
      const fx = x(fin), fy = y(state.forecast[state.forecast.length - 1][1]);
      o += `<circle cx="${f1(fx)}" cy="${f1(fy)}" r="5" style="fill:var(--bg);stroke:var(--mute);stroke-width:2"/><text x="${f1(fx)}" y="${f1(fy + 20)}" text-anchor="end">done ~${clock(fin)}</text>`;
    }

    if (state.temp != null) {
      const nx = x(active ? now : last), ny = y(state.temp), right = nx + 70 < W;
      if (active) o += `<line x1="${f1(nx)}" x2="${f1(nx)}" y1="${T}" y2="${T + ph}" style="stroke:var(--ink);opacity:.35;stroke-dasharray:2 3"/>`;
      o += `<circle cx="${f1(nx)}" cy="${f1(ny)}" r="6.5" style="fill:var(--acc);stroke:var(--bg);stroke-width:2.5"/>`;
      o += `<text x="${f1(right ? nx + 10 : nx - 10)}" y="${f1(ny - 10)}" class="nl" text-anchor="${right ? 'start' : 'end'}">${state.temp.toFixed(1)}°</text>`;
    }
    svg.innerHTML = o;
  }

  // Wiring.
  $('profiles').addEventListener('click', (e) => {
    const b = e.target.closest('button[data-profile]');
    if (b) start({ profile: b.dataset.profile });
  });
  $('quick').addEventListener('submit', (e) => {
    e.preventDefault();
    start({ threshold: +$('threshold').value });
  });
  $('stop').addEventListener('click', () => {
    if (confirm(`Stop ${state.profile.name}?`)) call('DELETE', 'session').then((v) => v && setState(v));
  });
  $('next').addEventListener('click', () => {
    if (state.status === 'waiting' || confirm(`Skip ${state.profile.stages[state.stage].name}?`)) {
      call('POST', 'session/advance').then((v) => v && setState(v));
    }
  });
  $('ack').addEventListener('click', () => call('POST', 'session/ack').then((v) => v && setState(v)));
  $('new').addEventListener('click', () => { showStart = true; loadProfiles(); schedule(); });
  $('back').addEventListener('click', () => { showStart = false; schedule(); });

  new ResizeObserver(() => draw()).observe($('c'));
  // Tick the countdowns between the updates.
  setInterval(() => { if (isActive()) schedule(); }, 1000);

  loadProfiles();
  connect();
})();
