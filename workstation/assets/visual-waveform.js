function visualWaveform(panel, api) {
  'use strict';
  const field = name => panel.querySelector(`[data-wave-field="${name}"]`);
  const action = name => panel.querySelector(`[data-wave-action="${name}"]`);
  const controls = panel.querySelector('[data-wave-controls]');
  const loopFields = panel.querySelector('[data-wave-loop-fields]');
  const status = panel.querySelector('[data-wave-status]');
  const picture = panel.querySelector('.visual-wave-picture');
  const canvas = picture.querySelector('canvas');
  const paint = canvas.getContext('2d');
  const markers = [...picture.querySelectorAll('[data-wave-marker]')];
  const numeric = ['Start', 'End', 'LoopStart', 'LoopEnd', 'Crossfade'];
  const clamp = (n, lo, hi) => Math.min(hi, Math.max(lo, n));
  let map, zone, asset, selected, cut, key, windowStart, windowEnd, zoomed;
  let capture, request, peaks, peakKey = '';

  function message(text, error = false) {
    status.textContent = text;
    status.toggleAttribute('data-error', error);
  }

  function time(frame) { return `${(frame / asset.rate).toFixed(3)} s`; }

  function draw() {
    if (!paint || !asset || panel.hidden) return;
    const ratio = Math.min(devicePixelRatio, 2);
    const width = canvas.width = Math.round(canvas.clientWidth * ratio);
    const height = canvas.height = Math.round(canvas.clientHeight * ratio);
    const token = name => getComputedStyle(panel).getPropertyValue(name).trim();
    paint.beginPath();
    paint.moveTo(0, height / 2);
    paint.lineTo(width, height / 2);
    paint.strokeStyle = token('--border');
    paint.stroke();
    if (!peaks?.length) return;
    paint.beginPath();
    const scale = height * .48;
    const step = width / peaks.length;
    for (const [i, [lo, hi]] of peaks.entries()) {
      const x = (i + .5) * step;
      const top = height / 2 - clamp(hi, -1, 1) * scale;
      paint.moveTo(x, top);
      paint.lineTo(x, Math.max(top + ratio, height / 2 - clamp(lo, -1, 1) * scale));
    }
    paint.strokeStyle = token('--mint');
    paint.lineWidth = Math.max(1, step * .78);
    paint.stroke();
  }

  async function loadPeaks() {
    const next = `${asset.sha256}:${windowStart}:${windowEnd}`;
    if (next === peakKey) return;
    request?.abort();
    const pending = new AbortController();
    request = pending;
    peakKey = next;
    peaks = null;
    draw();
    picture.setAttribute('aria-busy', 'true');
    message('Reading source waveform…');
    try {
      const result = await api.fetch('/__visual-sampler/waveform', JSON.stringify({asset, start: windowStart, end: windowEnd}), 'application/json', pending.signal);
      const bins = await result.json();
      if (pending.signal.aborted) return;
      peaks = bins;
      draw();
      message('Tap or click the waveform to place the slice marker.');
    } catch (error) {
      if (!pending.signal.aborted) {
        peakKey = '';
        message(error.message, true);
      }
    } finally {
      if (request === pending) {
        request = undefined;
        picture.removeAttribute('aria-busy');
      }
    }
  }

  function overlays(value) {
    const at = frame => `${clamp((frame - windowStart) / (windowEnd - windowStart), 0, 1) * 100}%`;
    const points = {Start: value.Start, End: value.End, LoopStart: value.LoopStart, LoopEnd: value.LoopEnd,
      Fade: value.LoopEnd - value.Crossfade, Cut: cut};
    for (const [name, frame] of Object.entries(points)) picture.style.setProperty(`--wave-${name}`, at(frame));
    picture.toggleAttribute('data-loop', !!value.Loop);
    for (const handle of markers) {
      const point = handle.dataset.waveMarker;
      handle.style.setProperty('--wave-marker', at(points[point]));
      handle.hidden = point.startsWith('Loop') && !value.Loop;
      handle.title = `${handle.getAttribute('aria-label')} · ${time(points[point])}`;
    }
  }

  function limits(value, name) {
    switch (name) {
      case 'Start': return [0, value.Loop ? value.LoopStart : value.End - 1];
      case 'End': return [value.Loop ? value.LoopEnd : value.Start + 1, asset.frames];
      case 'LoopStart': return [value.Start, value.LoopEnd - 1];
      case 'LoopEnd': return [value.LoopStart + 1, value.End];
      default: return [0, Math.floor((value.LoopEnd - value.LoopStart) / 2)];
    }
  }

  function move(value, name, frame) {
    const next = {...value, [name]: clamp(frame, ...limits(value, name))};
    if (next.Loop) next.Crossfade = Math.min(next.Crossfade, limits(next, 'Crossfade')[1]);
    return next;
  }

  function free(first) {
    return Number.isInteger(first) && first >= 0 && first <= 126 && !map.zones.some(z => !z.Release && z.KeyLow <= first + 1 && z.KeyHigh >= first);
  }

  function nextPair() {
    let at = zone.KeyHigh + 1;
    for (let i = 0; i < 128; i++, at++) {
      if (free(at % 128)) return at % 128;
    }
    return undefined;
  }

  function showSlice() {
    field('Cut').value = cut;
    field('Cut').min = zone.Start + 1;
    field('Cut').max = zone.End - 1;
    field('Key').value = key ?? '';
    field('Key').max = 126;
    const open = free(key);
    panel.querySelector('[data-wave-slice-keys]').textContent = open ? `${api.pitch(key)} and ${api.pitch(key + 1)} · one shot` : 'Choose two unused adjacent keys.';
    action('slice').disabled = !open || zone.End - zone.Start < 2;
    overlays(zone);
  }

  function show(next, pick, rows, problem) {
    panel.querySelector('[data-wave-source]').textContent = '';
    const raw = next?.zones[pick];
    const recording = raw && next.assets.find(a => a.id === raw.asset);
    api.options(field('zone'), rows, String(pick), 'No zones yet');
    if (!recording || problem) {
      hide();
      controls.hidden = controls.disabled = true;
      message(problem || 'Map a recording to edit its waveform.', !!problem);
      return;
    }
    const changed = selected !== pick || asset?.id !== recording.id || asset?.sha256 !== recording.sha256;
    map = next;
    selected = pick;
    asset = recording;
    zone = {...raw, Start: raw.Start || 0, End: raw.End || asset.frames,
      LoopStart: raw.LoopStart || 0, LoopEnd: raw.LoopEnd || 0, Crossfade: raw.Crossfade || 0};
    controls.hidden = controls.disabled = false;
    panel.querySelector('[data-wave-source]').textContent = `${api.assetName(asset.id)} · ${time(asset.frames)} · ${asset.channels === 2 ? 'stereo' : 'mono'}`;
    if (changed) {
      cut = Math.floor((zone.Start + zone.End) / 2);
      key = nextPair();
      zoomed = false;
    }
    if (zoomed && (zone.End <= windowStart || zone.Start >= windowEnd)) zoomed = false;
    if (!zoomed) { windowStart = 0; windowEnd = asset.frames; }
    action('zoom').textContent = zoomed ? 'Show full source' : 'Zoom to trim';
    action('zoom').disabled = !zoomed && zone.Start === 0 && zone.End === asset.frames;
    panel.querySelector('[data-wave-from]').textContent = time(windowStart);
    panel.querySelector('[data-wave-to]').textContent = time(windowEnd);
    cut = clamp(cut, zone.Start + 1, zone.End - 1);
    field('Loop').checked = !!zone.Loop;
    loopFields.hidden = !zone.Loop;
    for (const name of numeric) {
      const input = field(name);
      input.value = zone[name];
      [input.min, input.max] = limits(zone, name);
    }
    showSlice();
    loadPeaks();
  }

  function hide() {
    if (request) {
      request.abort();
      request = undefined;
      peakKey = '';
      picture.removeAttribute('aria-busy');
    }
  }

  function frameAt(e) {
    const rect = picture.getBoundingClientRect();
    return Math.round(windowStart + clamp((e.clientX - rect.left) / rect.width, 0, 1) * (windowEnd - windowStart));
  }

  picture.addEventListener('pointerdown', e => {
    if (!zone || e.button !== 0) return;
    const handle = e.target.closest('[data-wave-marker]');
    if (!handle) return;
    capture = {id: e.pointerId, name: handle.dataset.waveMarker, draft: zone};
    picture.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  picture.addEventListener('pointermove', e => {
    if (capture?.id !== e.pointerId) return;
    capture.draft = move(zone, capture.name, frameAt(e));
    overlays(capture.draft);
  });
  picture.addEventListener('pointerup', e => {
    if (capture?.id !== e.pointerId) return;
    const draft = capture.draft;
    capture = undefined;
    api.edit(draft);
  });
  picture.addEventListener('pointercancel', () => { capture = undefined; overlays(zone); });
  for (const handle of markers) {
    handle.addEventListener('keydown', e => {
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      e.preventDefault();
      const name = handle.dataset.waveMarker;
      const step = (e.key === 'ArrowLeft' ? -1 : 1) * (e.shiftKey ? 100 : 1);
      api.edit(move(zone, name, zone[name] + step));
    });
  }
  picture.addEventListener('click', e => {
    if (!zone || e.target !== canvas) return;
    cut = clamp(frameAt(e), zone.Start + 1, zone.End - 1);
    showSlice();
  });
  for (const name of numeric) {
    const input = field(name);
    input.addEventListener('change', () => api.edit(move(zone, name, Number.isInteger(input.valueAsNumber) ? input.valueAsNumber : zone[name])));
  }
  field('Loop').addEventListener('change', () => {
    if (!field('Loop').checked) return api.edit({...zone, Loop: false, LoopStart: 0, LoopEnd: 0, Crossfade: 0});
    const margin = Math.floor((zone.End - zone.Start) / 4);
    const start = zone.Start + margin, end = zone.End - margin;
    api.edit({...zone, Loop: true, OneShot: false, LoopStart: start, LoopEnd: end,
      Crossfade: Math.min(Math.round(asset.rate * .005), Math.floor((end - start) / 2))});
  });
  field('Cut').addEventListener('change', () => {
    if (Number.isInteger(field('Cut').valueAsNumber)) cut = clamp(field('Cut').valueAsNumber, zone.Start + 1, zone.End - 1);
    showSlice();
  });
  field('Key').addEventListener('input', () => {
    const value = field('Key').valueAsNumber;
    key = Number.isInteger(value) ? value : undefined;
    const open = free(key);
    panel.querySelector('[data-wave-slice-keys]').textContent = open ? `${api.pitch(key)} and ${api.pitch(key + 1)} · one shot` : 'Choose two unused adjacent keys.';
    action('slice').disabled = !open || zone.End - zone.Start < 2;
  });
  field('zone').addEventListener('change', () => api.select(Number(field('zone').value)));
  action('reset').addEventListener('click', () => api.edit({...zone, Start: 0, End: asset.frames}));
  const audition = play => play(clamp(zone.Root, zone.KeyLow, zone.KeyHigh), Math.floor((zone.VelocityLow + zone.VelocityHigh) / 2), selected);
  action('play').addEventListener('click', () => audition(api.play));
  action('play-prior').addEventListener('click', () => audition(api.playPrior));
  action('zoom').addEventListener('click', () => {
    zoomed = !zoomed;
    if (zoomed) { windowStart = zone.Start; windowEnd = zone.End; }
    show(map, selected, api.rows(), '');
  });
  action('slice').addEventListener('click', () => {
    if (!free(key)) return;
    try {
      const keys = [api.pitch(key), api.pitch(key + 1)];
      api.slice(zone, asset, cut, key);
      message(`Created slices on ${keys.join(' and ')}.`);
    } catch (error) { message(error.message, true); }
  });
  panel.addEventListener('keydown', e => {
    if (e.key === 'Enter' && e.target.type === 'number') { e.preventDefault(); e.target.blur(); }
  });
  new ResizeObserver(draw).observe(canvas);
  return {show, hide};
}
