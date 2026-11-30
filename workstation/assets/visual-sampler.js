(() => {
  'use strict';
  const form = document.querySelector('#visual-sampler-form');
  if (!form) return;

  const field = name => form.querySelector(`[data-visual-field="${name}"]`);
  const action = name => form.querySelector(`[data-visual-action="${name}"]`);
  const source = form.elements.source;
  const csrf = form.elements.csrf_token.value;
  const mapPanel = form.querySelector('[data-visual-map]');
  const codePanel = form.querySelector('[data-visual-code]');
  const wavePanel = form.querySelector('[data-visual-waveform]');
  const graphPanel = form.querySelector('[data-visual-graph]');
  const declaration = graphPanel.querySelector('[data-visual-declaration]');
  const recipeSummary = graphPanel.querySelector('[data-visual-recipe]');
  const graphStatus = graphPanel.querySelector('[data-visual-graph-status]');
  const expansionInputs = graphPanel.querySelector('[data-graph-expansion-inputs]');
  const expansionField = name => expansionInputs.querySelector(`[data-graph-expansion-field="${name}"]`);
  const expansionPreview = graphPanel.querySelector('[data-graph-expansion-preview]');
  const scroll = form.querySelector('.visual-scroll');
  const grid = form.querySelector('[data-visual-grid]');
  const keys = form.querySelector('[data-visual-keys]');
  const issue = form.querySelector('[data-visual-issue]');
  const micStatus = form.querySelector('[data-visual-capture]');
  const player = form.querySelector('[data-visual-preview]');
  const mapPreview = form.querySelector('[data-map-preview]');
  const wavePreview = form.querySelector('[data-wave-preview]');
  const files = form.querySelector('[data-visual-files]');
  const save = form.querySelector('footer button[type="submit"]');
  const inspector = form.querySelector('[data-visual-inspector]');
  const numbers = ['Root', 'KeyLow', 'KeyHigh', 'VelocityLow', 'VelocityHigh'];
  const edges = {KeyLow: 'Start key', KeyHigh: 'End key', VelocityLow: 'Quiet edge', VelocityHigh: 'Loud edge'};
  const maxBytes = 64 * 1024 * 1024;
  const clamp = (value, low, high) => Math.min(high, Math.max(low, value));
  const integer = (value, low, high) => Number.isInteger(value) && low <= value && value <= high;
  const names = ['C', 'C♯', 'D', 'D♯', 'E', 'F', 'F♯', 'G', 'G♯', 'A', 'A♯', 'B'];
  const pitch = note => names[note % 12] + (Math.floor(note / 12) - 1);
  const assetName = id => {
    const origin = documentMap?.assets.find(a => a.id === id)?.generated;
    return origin && integer(origin.note, 0, 127) ? `${pitch(origin.note)} · v${origin.velocity}` : String(id ?? '').split('__')[0].replaceAll('_', ' ');
  };

  let documentMap, selected = -1, sample = '', problem = '', view = form.elements.view.value;
  let mapReadable = false;
  let audition, previewURL, mic, soundpack, pendingMic = false, uploading = false, closing = false;
  let graphRender, previousRender, expansionReview, expansionRange, savedGraph = '';
  let drag;
  field('note').value = '60';
  field('velocity').value = '80';
  const waveform = visualWaveform(wavePanel, {fetch: checkedFetch, select, options, pitch, assetName, rows: zoneRows, play, playPrior,
    edit: zone => { documentMap.zones[selected] = zone; write(); }, slice: sliceZone});
  const graphRecordings = visualGraphRecordings(graphPanel.querySelector('[data-graph-recordings]'), pitch, () => syncSave());

  function notice(message, error = false) {
    issue.textContent = message;
    issue.toggleAttribute('data-error', error);
  }

  function validateShape(map) {
    if (map?.format !== 'cicada.instrument-pack/1' || !Array.isArray(map.assets) || !Array.isArray(map.zones) || !map.config) {
      throw new Error('Use an instrument-pack document with config, assets and zones.');
    }
    for (const [i, zone] of map.zones.entries()) {
      if (![zone?.Root, zone?.KeyLow, zone?.KeyHigh].every(n => integer(n, 0, 127)) ||
          ![zone.VelocityLow, zone.VelocityHigh].every(n => integer(n, 1, 127)) ||
          zone.KeyLow > zone.KeyHigh || zone.VelocityLow > zone.VelocityHigh) {
        throw new Error(`Zone ${i + 1} needs a valid root, key span and velocity range.`);
      }
      const asset = map.assets.find(asset => asset?.id === zone.asset);
      if (!asset || !integer(asset.frames, 1, 8 * 1024 * 1024) || !integer(asset.rate, 8000, 192000)) {
        throw new Error(`Choose a sample for zone ${i + 1}.`);
      }
      const start = zone.Start ?? 0, end = zone.End || asset.frames;
      if (!integer(start, 0, asset.frames - 1) || !integer(end, start + 1, asset.frames)) {
        throw new Error(`Zone ${i + 1} needs trim points inside the recording.`);
      }
      if (zone.Loop && (!integer(zone.LoopStart, start, end - 1) || !integer(zone.LoopEnd, zone.LoopStart + 1, end))) {
        throw new Error(`Zone ${i + 1} needs a loop inside its trim points.`);
      }
      if (!integer(zone.Crossfade ?? 0, 0, zone.Loop ? Math.floor((zone.LoopEnd - zone.LoopStart) / 2) : 0)) {
        throw new Error(`Zone ${i + 1} needs a crossfade no longer than half the loop.`);
      }
    }
  }

  function collisions() {
    const clashes = new Set();
    for (const [i, a] of documentMap.zones.entries()) {
      for (let j = 0; j < i; j++) {
        const b = documentMap.zones[j];
        if (!!a.Release !== !!b.Release || a.KeyLow > b.KeyHigh || b.KeyLow > a.KeyHigh ||
            a.VelocityLow > b.VelocityHigh || b.VelocityLow > a.VelocityHigh) continue;
        if (a.Count > 1 && a.Count === b.Count && a.Group === b.Group && a.Layer === b.Layer && a.Position !== b.Position &&
            a.KeyLow === b.KeyLow && a.KeyHigh === b.KeyHigh && a.VelocityLow === b.VelocityLow && a.VelocityHigh === b.VelocityHigh) continue;
        clashes.add(j);
        clashes.add(i);
      }
    }
    return clashes;
  }

  function read() {
    mapReadable = false;
    try {
      const next = JSON.parse(source.value);
      validateShape(next);
      documentMap = next;
      mapReadable = true;
      problem = '';
      if (!/^[a-z][a-z0-9_]{0,47}$/.test(next.id)) problem = 'Use a lowercase instrument name with letters, digits or underscores.';
    } catch (error) {
      problem = error instanceof SyntaxError ? `Map JSON: ${error.message}` : error.message;
      if (!documentMap) view = 'code';
    }
    refresh();
  }

  function write() {
    source.value = JSON.stringify(documentMap, null, 2) + '\n';
    read();
  }

  function tab(next) {
    if (next !== view) stopPreview();
    view = next;
    form.elements.view.value = view;
    action('show-map').setAttribute('aria-pressed', String(view === 'map'));
    action('show-wave').setAttribute('aria-pressed', String(view === 'waveform'));
    action('show-code').setAttribute('aria-pressed', String(view === 'code'));
    action('show-graph').setAttribute('aria-pressed', String(view === 'graph'));
    mapPanel.hidden = view !== 'map';
    codePanel.hidden = view !== 'code';
    wavePanel.hidden = view !== 'waveform';
    graphPanel.hidden = view !== 'graph';
    const slot = view === 'waveform' ? wavePreview : mapPreview;
    if (player.parentElement !== slot) slot.append(player);
    if (view !== 'waveform') waveform.hide();
  }

  function options(el, rows, value, placeholder) {
    el.replaceChildren(...(rows.length ? rows.map(([name, text]) => new Option(text, name)) : [new Option(placeholder, '')]));
    el.value = value;
  }

  function refresh() {
    tab(view === 'code' || view === 'waveform' || view === 'graph' && documentMap?.graph_recipe ? view : 'map');
    source.readOnly = uploading;
    field('name').disabled = !mapReadable || uploading;
    if (!documentMap) {
      syncSave(new Set());
      notice(problem, true);
      return;
    }
    if (selected >= documentMap.zones.length || selected < 0) selected = documentMap.zones.length ? 0 : -1;
    if (!documentMap.assets.some(asset => asset.id === sample)) sample = documentMap.assets[0]?.id ?? '';
    const clash = collisions();
    syncSave(clash);
    field('name').value = documentMap.id ?? '';
    options(field('sample'), documentMap.assets.map(a => [a.id, a.generated ? `${assetName(a.id)} · Rendered` : assetName(a.id)]), sample, 'No samples yet');
    options(field('zone'), zoneRows(), String(selected), 'No zones yet');
    const zone = documentMap.zones[selected];
    inspector.disabled = !zone || !!problem;
    for (const key of numbers) field(key).value = zone?.[key] ?? '';
    field('OneShot').checked = !!zone?.OneShot;
    action('map').disabled = !sample || !!problem;
    action('layer').disabled = !sample || !zone || !!problem || zone.Count > 1 || zone.Release || zone.VelocityLow === zone.VelocityHigh;
    renderZones(clash);
    if (view === 'waveform') waveform.show(documentMap, selected, zoneRows(), problem);
    if (problem) notice(problem, true);
    else if (clash.size) notice(`Zones ${[...clash].map(i => i + 1).join(', ')} overlap. Separate their keys or velocities.`, true);
    else if (zone) notice(`${pitch(zone.KeyLow)}–${pitch(zone.KeyHigh)} · root ${pitch(zone.Root)} · velocity ${zone.VelocityLow}–${zone.VelocityHigh}`);
    else notice('Drop a WAV or record a sound to map it.');
  }

  function zoneRows() {
    return documentMap.zones.map((z, i) => [String(i), `${i + 1}. ${assetName(z.asset)} · ${pitch(z.KeyLow)}–${pitch(z.KeyHigh)} / ${z.VelocityLow}–${z.VelocityHigh}`]);
  }

  function syncSave(clash = documentMap ? collisions() : new Set()) {
    const recipe = documentMap?.graph_recipe;
    const nextGraph = recipe?.declaration ?? '';
    if (savedGraph !== nextGraph && declaration.value === savedGraph) declaration.value = nextGraph;
    savedGraph = nextGraph;
    const dirty = !!recipe && declaration.value !== savedGraph;
    const busy = uploading || !!mic || pendingMic || !!soundpack || !!graphRender;
    const valid = !!documentMap?.zones.length && !problem && !clash.size;
    const canSave = valid && !busy && !dirty;
    action('soundpack').disabled = action('save-library').disabled = !canSave;
    save.disabled = !canSave || save.hidden;
    action('show-graph').hidden = !recipe;
    declaration.readOnly = !!graphRender;
    action('cancel-render').hidden = !graphRender;
    const recordings = graphRecordings.sync(documentMap, busy, previousRender?.changed);
    action('rerender').disabled = !valid || busy || !recordings.selected.length || !(dirty || recordings.older);
    action('rerender').textContent = recordings.selected.length === recordings.total ? 'Rerender audio' : 'Rerender selected';
    action('reset-graph').hidden = !dirty || !!graphRender;
    action('restore-render').hidden = !previousRender || !recipe;
    const expanded = !!previousRender?.candidate;
    const editedExpansion = expanded && source.value !== previousRender.candidate;
    action('restore-render').textContent = expanded ? 'Discard expansion' : 'Restore prior render';
    action('restore-render').disabled = !valid || busy || dirty || editedExpansion;
    action('restore-render').title = editedExpansion ? 'The map has edits made after this expansion' : '';
    action('play-prior').hidden = !previousRender || !recipe;
    action('audition-rerender').hidden = !previousRender?.changed?.size;
    action('audition-rerender').disabled = !valid || busy || rerenderedZone() < 0;
    wavePanel.querySelector('[data-wave-action=play-prior]').hidden = !previousRender?.changed?.has(documentMap?.zones[selected]?.asset);
    action('audition-expansion').hidden = !expanded;
    action('audition-expansion').disabled = !valid || busy;
    const range = recipe?.extension ?? recipe;
    if (recipe && Array.isArray(recipe.velocities)) {
      const count = documentMap.assets.filter(a => a.generated).length;
      const velocities = [...recipe.velocities, ...(recipe.extension?.velocities ?? [])].sort((a, b) => a - b);
      recipeSummary.textContent = `${count} recordings · ${pitch(range.key_low)}–${pitch(range.key_high)} · root spacing ${recipe.key_step} semitones · velocities ${velocities.join(', ')} · ${recipe.hold_ms} ms hold + ${recipe.release_ms} ms release`;
    }
    syncExpansion(range, valid && !dirty, busy);
  }

  function graphNotice(message, error = false) {
    graphStatus.textContent = message;
    graphStatus.toggleAttribute('data-error', error);
  }

  async function rerenderGraph() {
    if (action('rerender').disabled) return;
    const request = new AbortController();
    graphRender = request;
    const submitted = source.value;
    const asset_ids = graphRecordings.ids();
    stopPreview();
    syncSave();
    graphNotice('Rendering the selected recordings…');
    try {
      const response = await checkedFetch('/__visual-sampler/rerender-graph',
        JSON.stringify({version: 1, source: submitted, declaration: declaration.value, asset_ids}), 'application/json', request.signal);
      const result = await response.json();
      if (request.signal.aborted) return;
      if (source.value !== submitted) throw new Error('The map changed during this render. Rerender to include those edits.');
      const candidate = JSON.parse(result.source);
      validateShape(candidate);
      if (!result.recordings) {
        graphNotice('The selected recordings already use this graph.');
        return;
      }
      const prior = JSON.parse(submitted);
      const priorRevision = new Map(prior.assets.map(a => [a.id, a.generated?.recipe_sha256]));
      const changed = new Set(candidate.assets.filter(a => a.generated && a.generated.recipe_sha256 !== priorRevision.get(a.id)).map(a => a.id));
      previousRender = {map: prior, changed};
      source.value = result.source;
      declaration.value = candidate.graph_recipe.declaration;
      read();
      graphNotice(`${result.recordings} ${result.recordings === 1 ? 'recording' : 'recordings'} rerendered. Audition the changes, then save.`);
    } catch (error) {
      if (!request.signal.aborted) graphNotice(error.message, true);
    } finally {
      graphRender = undefined;
      syncSave();
    }
  }

  function rerenderedZone() {
    if (!previousRender?.changed || !documentMap) return -1;
    const picked = new Set(graphRecordings.ids());
    const changed = z => previousRender.changed.has(z?.asset) && picked.has(z.asset);
    return changed(documentMap.zones[selected]) ? selected : documentMap.zones.findIndex(changed);
  }

  function expansionSettings() {
    const low = expansionField('key_low'), high = expansionField('key_high');
    const text = expansionField('velocities').value.trim();
    const values = text ? text.split(',').map(v => v.trim()) : [];
    if (!integer(low.valueAsNumber, 0, Number(low.max)) || !integer(high.valueAsNumber, Number(high.min), 127) ||
        values.length > 8 || values.some(v => !/^\d{1,3}$/.test(v) || !integer(Number(v), 1, 127))) return;
    return {key_low: low.valueAsNumber, key_high: high.valueAsNumber, velocities: values.map(Number)};
  }

  function syncExpansion(range, valid, busy) {
    if (range && (!expansionRange || expansionRange.key_low !== range.key_low || expansionRange.key_high !== range.key_high)) {
      const low = expansionField('key_low'), high = expansionField('key_high');
      low.min = 0;
      high.max = 127;
      low.max = low.value = range.key_low;
      high.min = high.value = range.key_high;
      expansionRange = range;
    }
    const settings = expansionSettings();
    if (expansionReview && (source.value !== expansionReview.source || JSON.stringify(settings) !== expansionReview.settings)) expansionReview = undefined;
    expansionInputs.disabled = !valid || busy || !range;
    action('plan-expansion').disabled = expansionInputs.disabled || !settings;
    expansionPreview.hidden = !expansionReview;
    action('render-expansion').disabled = expansionInputs.disabled || !expansionReview?.plan.recordings;
  }

  function showExpansionPlan(plan) {
    const range = (low, high) => low === high ? pitch(low) : `${pitch(low)}–${pitch(high)}`;
    graphPanel.querySelector('[data-graph-expansion-count]').textContent = `${plan.recordings} new recordings · ${plan.kept} existing recordings kept`;
    const changes = [];
    if (plan.locked_keys?.length) changes.push(`Existing maps kept on ${plan.locked_keys.map(pitch).join(', ')}.`);
    for (const skip of plan.skipped_layers ?? []) changes.push(`v${skip.velocity} skips ${skip.keys} ${skip.keys === 1 ? 'key' : 'keys'} with a customized mapping or gap.`);
    for (const split of plan.splits ?? []) changes.push(`${range(...split.keys)} · velocity ${split.before.join('–')} → ${split.after.join('–')}`);
    for (const zone of plan.added ?? []) changes.push(`Add ${range(zone.KeyLow, zone.KeyHigh)} · v${zone.Layer} (${zone.VelocityLow}–${zone.VelocityHigh})`);
    graphPanel.querySelector('[data-graph-expansion-changes]').replaceChildren(...changes.map(change => {
      const item = document.createElement('li');
      item.textContent = change;
      return item;
    }));
  }

  async function expandGraph(mode) {
    if (action(mode === 'plan' ? 'plan-expansion' : 'render-expansion').disabled) return;
    const expansion = expansionSettings(), settings = JSON.stringify(expansion), submitted = source.value;
    const request = new AbortController();
    graphRender = request;
    if (mode === 'render') stopPreview();
    syncSave();
    graphNotice(mode === 'plan' ? 'Checking the proposed key and velocity bands…' : `Rendering ${expansionReview.plan.recordings} new recordings…`);
    try {
      const response = await checkedFetch('/__visual-sampler/extend-graph',
        JSON.stringify({version: 1, action: mode, source: submitted, expansion}), 'application/json', request.signal);
      const {source: revised, plan} = await response.json();
      if (request.signal.aborted) return;
      if (source.value !== submitted || JSON.stringify(expansionSettings()) !== settings) throw new Error('The map or expansion settings changed. Preview again to include those edits.');
      if (mode === 'plan') {
        expansionReview = {source: submitted, settings, plan};
        showExpansionPlan(plan);
        graphNotice(plan.recordings ? '' : 'No new recordings fit these settings.');
      } else if (plan.recordings) {
        validateShape(JSON.parse(revised));
        previousRender = {map: JSON.parse(submitted), source: submitted, candidate: revised, added: new Set(plan.added.map(z => z.asset))};
        source.value = revised;
        expansionReview = undefined;
        expansionField('velocities').value = '';
        read();
        graphNotice(`${plan.recordings} new recordings added to this draft. Audition them, then save the map or library version.`);
      }
    } catch (error) {
      if (!request.signal.aborted) graphNotice(error.message, true);
    } finally {
      graphRender = undefined;
      syncSave();
    }
  }

  function priorGraphMap() {
    if (!documentMap?.graph_recipe || !previousRender) return;
    if (previousRender.candidate) return previousRender.map;
    const previousAssets = new Map(previousRender.map.assets.map(a => [a.id, a]));
    const assets = documentMap.assets.map(a => a.generated ? previousAssets.get(a.id) : a);
    if (assets.some(a => !a)) return;
    return {...documentMap, assets, graph_recipe: previousRender.map.graph_recipe};
  }

  function placeZone(element, zone) {
    element.style.left = `${zone.KeyLow / 128 * 100}%`;
    element.style.width = `${(zone.KeyHigh - zone.KeyLow + 1) / 128 * 100}%`;
    element.style.top = `${(127 - zone.VelocityHigh) / 127 * 100}%`;
    element.style.height = `${(zone.VelocityHigh - zone.VelocityLow + 1) / 127 * 100}%`;
  }

  function renderZones(clash) {
    const blocks = documentMap.zones.map((zone, i) => {
      const box = document.createElement('div');
      box.className = 'visual-zone';
      box.dataset.zone = i;
      const added = previousRender?.added?.has(zone.asset);
      box.toggleAttribute('data-expanded', !!added);
      const changed = previousRender?.changed?.has(zone.asset);
      box.toggleAttribute('data-rerendered', !!changed);
      box.toggleAttribute('data-conflict', clash.has(i));
      box.toggleAttribute('data-selected', i === selected);
      placeZone(box, zone);
      const pick = document.createElement('button');
      pick.type = 'button';
      pick.className = 'visual-zone-pick';
      const label = document.createElement('span');
      label.textContent = assetName(zone.asset) + (added ? ' · New' : changed ? ' · Rerendered' : '');
      pick.append(label);
      pick.setAttribute('aria-label', `Select zone ${i + 1}, ${assetName(zone.asset)}, ${pitch(zone.KeyLow)} to ${pitch(zone.KeyHigh)}`);
      pick.setAttribute('aria-pressed', String(i === selected));
      box.append(pick);
      if (i === selected) {
        for (const [name, label] of Object.entries(edges)) {
          const handle = document.createElement('button');
          handle.type = 'button';
          handle.className = 'visual-edge';
          handle.dataset.edge = name;
          handle.setAttribute('aria-label', label);
          box.append(handle);
        }
      }
      return box;
    });
    if (!blocks.length) {
      const empty = document.createElement('span');
      empty.className = 'visual-empty';
      empty.textContent = 'Drop WAVs on the map';
      blocks.push(empty);
    }
    grid.replaceChildren(...blocks);
    const zone = documentMap.zones[selected];
    for (const key of keys.children) {
      const note = Number(key.dataset.note);
      key.toggleAttribute('data-root', note === zone?.Root);
      key.toggleAttribute('data-covered', documentMap.zones.some(z => !z.Release && z.KeyLow <= note && z.KeyHigh >= note));
    }
  }

  for (let note = 0; note < 128; note++) {
    const key = document.createElement('button');
    key.type = 'button';
    key.tabIndex = -1;
    key.dataset.note = note;
    key.setAttribute('aria-label', `Play ${pitch(note)}`);
    key.toggleAttribute('data-sharp', names[note % 12].includes('♯'));
    if (note % 12 === 0) key.textContent = pitch(note);
    keys.append(key);
  }

  function rangeLabel() {
    const width = grid.clientWidth / 128;
    if (!width) return;
    const low = clamp(Math.floor(scroll.scrollLeft / width), 0, 127);
    const high = clamp(Math.floor((scroll.scrollLeft + scroll.clientWidth - 1) / width), low, 127);
    form.querySelector('[data-visual-range]').textContent = `Velocity / ${pitch(low)}–${pitch(high)}`;
  }

  function center(note) {
    scroll.scrollLeft = (note + .5) / 128 * grid.clientWidth - scroll.clientWidth / 2;
    rangeLabel();
  }

  function select(i, scrollToZone = false) {
    const zone = documentMap?.zones[i];
    if (!zone) return;
    selected = i;
    field('note').value = zone.Root;
    refresh();
    if (scrollToZone) center(zone.Root);
  }

  function safeKeys(asset, root) {
    const low = Math.ceil(root + 12 * Math.log2(.125 * 96000 / asset.rate));
    const high = Math.floor(root + 12 * Math.log2(8 * 44100 / asset.rate));
    return [clamp(low, 0, 127), clamp(high, 0, 127)];
  }

  function makeZone(asset, root, wide, extraGroup) {
    const used = new Set(documentMap.zones.map(z => z.Group));
    used.add(extraGroup);
    let group = 0;
    while (used.has(group)) group++;
    if (group > 255) throw new Error('All 256 zone groups are in use.');
    const [low, high] = safeKeys(asset, root);
    return {asset: asset.id, Root: root, KeyLow: clamp(root - (wide ? 12 : 0), low, high),
      KeyHigh: clamp(root + (wide ? 12 : 0), low, high), VelocityLow: 1, VelocityHigh: 127, Layer: 64,
      Group: group, Position: 0, Count: 1, Gain: 1, End: asset.frames, OneShot: false};
  }

  function editedZone(zone) {
    zone.Layer = Math.floor((zone.VelocityLow + zone.VelocityHigh) / 2);
    return zone;
  }

  function addZone(asset, root, wide = false) {
    documentMap.zones.push(makeZone(asset, root, wide));
    selected = documentMap.zones.length - 1;
    field('note').value = root;
    write();
    center(root);
  }

  function sliceZone(zone, asset, cut, first) {
    const transposition = clamp(zone.Root, zone.KeyLow, zone.KeyHigh) - zone.Root;
    const slice = (key, start, end, group) => {
      const root = key - transposition;
      if (!integer(root, 0, 127)) throw new Error('Choose slice keys that can play the recording at this pitch.');
      return {...makeZone(asset, root, false, group), KeyLow: key, KeyHigh: key,
        Start: start, End: end, Gain: zone.Gain ?? 1, TuneCents: zone.TuneCents ?? 0, OneShot: true};
    };
    const left = slice(first, zone.Start, cut);
    const right = slice(first + 1, cut, zone.End, left.Group);
    documentMap.zones.push(left, right);
    write();
  }

  function filenamePitch(name) {
    const match = name.match(/(?:^|[_\s-])([a-g])([#b]?)(-?\d)(?=[_.\s-]|$)/i);
    if (!match) return 60;
    const steps = {c: 0, d: 2, e: 4, f: 5, g: 7, a: 9, b: 11};
    return clamp((Number(match[3]) + 1) * 12 + steps[match[1].toLowerCase()] + (match[2] === '#' ? 1 : match[2].toLowerCase() === 'b' ? -1 : 0), 0, 127);
  }

  async function checkedFetch(url, body, type, signal) {
    const response = await fetch(url, {method: 'POST', headers: {'Content-Type': type, 'X-CSRF-Token': csrf}, body, signal});
    if (response.ok) return response;
    const representation = response.headers.get('Content-Type') ?? '';
    if (representation.includes('json')) throw new Error((await response.json()).error || `Request failed (${response.status})`);
    throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
  }

  async function saveSoundpack(toLibrary = false) {
    if (action(toLibrary ? 'save-library' : 'soundpack').disabled) return;
    const status = form.querySelector('[data-visual-pack-status]');
    const fileName = `${documentMap.id}.cicada-pack.zip`;
    const request = new AbortController();
    soundpack = request;
    syncSave();
    status.textContent = toLibrary ? 'Saving the map and recordings to your library…' : 'Packing the map and recordings…';
    try {
      const path = toLibrary ? '/__soundpack-library/save' : '/__visual-sampler/export';
      const response = await checkedFetch(path, JSON.stringify({source: source.value}), 'application/json', request.signal);
      if (toLibrary) {
        const saved = await response.json();
        if (!request.signal.aborted) status.textContent = `${saved.id} is in Sounds → Saved soundpacks.`;
        return;
      }
      const blob = await response.blob();
      if (request.signal.aborted) return;
      const link = document.createElement('a');
      link.href = URL.createObjectURL(blob);
      link.download = fileName;
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 60000);
      status.textContent = `Downloaded ${fileName}. In another song, open Sounds, then Import soundpack in Sample packs.`;
    } catch (error) {
      if (!request.signal.aborted) status.textContent = error.message;
    } finally {
      soundpack = undefined;
      syncSave();
    }
  }

  async function addFiles(list, dropNote) {
    if (!documentMap || problem || uploading || !list.length) return;
    uploading = true;
    refresh();
    try {
      for (const [i, file] of list.entries()) {
        if (file.size > maxBytes) throw new Error('Choose a WAV up to 64 MiB.');
        notice(`Reading ${file.name}…`);
        const response = await checkedFetch(`/__visual-sampler/sample?name=${encodeURIComponent(file.name)}`, file, 'audio/wav');
        const asset = await response.json();
        if (!documentMap.assets.some(item => item.id === asset.id)) documentMap.assets.push(asset);
        sample = asset.id;
        const root = dropNote ?? filenamePitch(file.name);
        if (!documentMap.zones.length || i === 0 && dropNote !== undefined) {
          addZone(asset, root, dropNote === undefined);
        } else {
          write();
        }
      }
      if (list.length > 1 || selected >= 0 && documentMap.zones[selected].asset !== sample) notice('Samples ready. Map a key or split the selected zone’s velocity range.');
    } catch (error) {
      notice(error.message, true);
    } finally {
      uploading = false;
      source.readOnly = false;
      field('name').disabled = !mapReadable;
      syncSave();
      files.value = '';
    }
  }

  function stopPreview() {
    audition?.abort();
    player.pause();
    if (previewURL) {
      player.removeAttribute('src');
      URL.revokeObjectURL(previewURL);
      previewURL = undefined;
    }
    player.hidden = true;
    for (const key of keys.querySelectorAll('[data-playing]')) key.removeAttribute('data-playing');
  }

  function playPrior(note, velocity, zone) {
    const prior = priorGraphMap();
    if (prior) play(note, velocity, zone, prior);
    else notice('Open the saved version to audition its render.', true);
  }

  async function play(note, velocity, zone, alternate) {
    if (!integer(note, 0, 127) || !integer(velocity, 1, 127)) return notice('Choose a MIDI key from 0 to 127 and a velocity from 1 to 127.', true);
    field('note').value = note;
    field('velocity').value = velocity;
    if (problem || !documentMap || uploading || mic || pendingMic) return;
    const map = alternate ?? documentMap;
    const active = zone === undefined ? map.zones.filter(z => !z.Release && z.KeyLow <= note && z.KeyHigh >= note && z.VelocityLow <= velocity && z.VelocityHigh >= velocity) : [map.zones[zone]];
    stopPreview();
    for (const k of keys.children) k.toggleAttribute('data-playing', Number(k.dataset.note) === note && active.length > 0);
    if (!active.length) return notice(`No sample covers ${pitch(note)} at velocity ${velocity}.`);
    if (collisions().size) return notice('Separate the overlapping zones before auditioning.', true);
    const request = new AbortController();
    audition = request;
    try {
      const response = await checkedFetch('/__visual-sampler/audition', JSON.stringify({source: alternate ? JSON.stringify(alternate) : source.value, note, velocity, zone}), 'application/json', request.signal);
      const blob = await response.blob();
      if (request.signal.aborted) return;
      previewURL = URL.createObjectURL(blob);
      player.src = previewURL;
      player.hidden = false;
      player.onended = () => {
        if (audition === request) keys.children[note].removeAttribute('data-playing');
      };
      notice(`${pitch(note)} at velocity ${velocity}`);
      player.play().catch(() => {
        if (!request.signal.aborted) notice(`${pitch(note)} at velocity ${velocity}. Select Play in the preview.`);
      });
    } catch (error) {
      if (!request.signal.aborted) notice(error.message, true);
    }
  }

  function recordingFile(buffer) {
    const channels = Math.min(2, buffer.numberOfChannels);
    const rate = buffer.sampleRate, samples = buffer.length * channels;
    if (!samples) throw new Error('No microphone audio arrived.');
    if (samples * 4 + 44 > maxBytes) throw new Error('The recording exceeds 64 MiB.');
    const wav = new ArrayBuffer(44 + samples * 4);
    const view = new DataView(wav);
    const tag = (at, text) => [...text].forEach((char, i) => view.setUint8(at + i, char.charCodeAt(0)));
    tag(0, 'RIFF'); view.setUint32(4, wav.byteLength - 8, true); tag(8, 'WAVE');
    tag(12, 'fmt '); view.setUint32(16, 16, true); view.setUint16(20, 3, true);
    view.setUint16(22, channels, true); view.setUint32(24, rate, true);
    view.setUint32(28, rate * channels * 4, true); view.setUint16(32, channels * 4, true);
    view.setUint16(34, 32, true); tag(36, 'data'); view.setUint32(40, samples * 4, true);
    const input = Array.from({length: channels}, (_, channel) => buffer.getChannelData(channel));
    let offset = 44;
    for (let frame = 0; frame < buffer.length; frame++) {
      for (const channel of input) {
        view.setFloat32(offset, channel[frame], true);
        offset += 4;
      }
    }
    return new File([wav], 'Microphone.wav', {type: 'audio/wav'});
  }

  function releaseMic() {
    if (!mic) return;
    const take = mic;
    mic = null;
    clearTimeout(take.timer);
    if (take.recorder.state === 'recording') take.recorder.stop();
    take.stream.getTracks().forEach(track => track.stop());
    action('record').textContent = 'Record microphone';
    action('record').disabled = false;
    micStatus.textContent = '';
    files.disabled = false;
    syncSave();
  }

  function stopMic() {
    if (!mic || mic.recorder.state !== 'recording') return;
    clearTimeout(mic.timer);
    action('record').disabled = true;
    micStatus.textContent = 'Finishing recording…';
    mic.recorder.stop();
  }

  async function record() {
    if (mic) {
      stopMic();
      return;
    }
    if (pendingMic || uploading || problem) return;
    pendingMic = true;
    syncSave();
    action('record').disabled = true;
    micStatus.textContent = 'Opening microphone…';
    let stream;
    try {
      stopPreview();
      if (typeof MediaRecorder === 'undefined' || !navigator.mediaDevices?.getUserMedia) throw new Error('Open Studio in a browser with microphone capture, or add a WAV.');
      stream = await navigator.mediaDevices.getUserMedia({audio: {echoCancellation: false, noiseSuppression: false, autoGainControl: false}, video: false});
      if (closing) throw new Error('Microphone capture was cancelled.');
      const pcm = 'audio/webm;codecs=pcm';
      const recorder = new MediaRecorder(stream, MediaRecorder.isTypeSupported(pcm) ? {mimeType: pcm} : {audioBitsPerSecond: 256000});
      const chunks = [];
      mic = {recorder, stream};
      recorder.ondataavailable = event => { if (event.data.size) chunks.push(event.data); };
      recorder.onerror = event => {
        if (mic?.recorder !== recorder) return;
        releaseMic();
        notice(event.error?.message || 'Microphone recording failed.', true);
      };
      recorder.onstop = async () => {
        if (mic?.recorder !== recorder || closing) return;
        try {
          if (!chunks.length) throw new Error('No microphone audio arrived.');
          micStatus.textContent = 'Preparing recorded WAV…';
          const decoded = await new OfflineAudioContext(2, 1, 48000).decodeAudioData(await new Blob(chunks, {type: recorder.mimeType}).arrayBuffer());
          if (closing) return;
          releaseMic();
          await addFiles([recordingFile(decoded)]);
        } catch (error) {
          releaseMic();
          notice(error.message, true);
        }
      };
      stream.getAudioTracks()[0].addEventListener('ended', () => {
        if (mic?.recorder === recorder) stopMic();
      }, {once: true});
      recorder.start();
      mic.timer = setTimeout(stopMic, 60000);
      files.disabled = true;
      action('record').textContent = 'Stop recording';
      micStatus.textContent = 'Recording';
    } catch (error) {
      stream?.getTracks().forEach(track => track.stop());
      releaseMic();
      micStatus.textContent = '';
      notice(error.name === 'NotAllowedError' ? 'Microphone access was denied. Allow it in the browser or add a WAV.' : error.message, true);
    } finally {
      pendingMic = false;
      action('record').disabled = false;
      syncSave();
    }
  }

  function position(event) {
    const rect = grid.getBoundingClientRect();
    return {note: clamp(Math.floor(128 * (event.clientX - rect.left) / rect.width), 0, 127),
      velocity: clamp(127 - Math.floor(127 * (event.clientY - rect.top) / rect.height), 1, 127)};
  }

  function resize(zone, key, value) {
    const range = {KeyLow: [0, zone.KeyHigh], KeyHigh: [zone.KeyLow, 127],
      VelocityLow: [1, zone.VelocityHigh], VelocityHigh: [zone.VelocityLow, 127]};
    zone[key] = clamp(value, ...range[key]);
  }

  grid.addEventListener('pointerdown', event => {
    const handle = event.target.closest('[data-edge]');
    if (!handle || event.button !== 0 || problem || uploading || mic) return;
    event.preventDefault();
    const box = handle.closest('[data-zone]');
    drag = {box, id: event.pointerId, key: handle.dataset.edge, index: Number(box.dataset.zone), zone: {...documentMap.zones[Number(box.dataset.zone)]}};
    grid.setPointerCapture(event.pointerId);
  });
  grid.addEventListener('pointermove', event => {
    if (drag?.id !== event.pointerId) return;
    const {note, velocity} = position(event);
    resize(drag.zone, drag.key, drag.key.startsWith('Key') ? note : velocity);
    placeZone(drag.box, drag.zone);
  });
  grid.addEventListener('pointerup', event => {
    if (drag?.id !== event.pointerId) return;
    documentMap.zones[drag.index] = drag.key.startsWith('Velocity') ? editedZone(drag.zone) : drag.zone;
    drag = undefined;
    write();
  });
  grid.addEventListener('pointercancel', () => { drag = undefined; refresh(); });
  grid.addEventListener('click', event => {
    if (event.target.closest('[data-edge]')) return;
    const zone = event.target.closest('[data-zone]');
    if (zone) select(Number(zone.dataset.zone));
    else if (documentMap?.zones.length) {
      const {note, velocity} = position(event);
      play(note, velocity);
    }
  });
  keys.addEventListener('click', event => {
    if (event.target.hasAttribute('data-note')) play(Number(event.target.dataset.note), field('velocity').valueAsNumber);
  });
  scroll.addEventListener('scroll', rangeLabel, {passive: true});
  new ResizeObserver(() => center(documentMap?.zones[selected]?.Root ?? 60)).observe(scroll);
  for (const [name, delta] of [['lower', -12], ['higher', 12]]) {
    action(name).addEventListener('click', () => { scroll.scrollLeft += delta * grid.clientWidth / 128; });
  }

  action('show-map').addEventListener('click', () => { tab('map'); read(); center(field('note').valueAsNumber); });
  action('show-wave').addEventListener('click', () => { tab('waveform'); read(); });
  action('show-graph').addEventListener('click', () => { tab('graph'); read(); });
  action('show-code').addEventListener('click', () => {
    tab('code');
    source.focus();
    if (problem || selected < 0) return;
    const zones = source.value.search(/"zones"\s*:/);
    if (zones < 0) return;
    const entries = source.value.slice(zones).matchAll(/"asset"\s*:/g);
    const match = [...entries][selected];
    if (!match) return;
    const at = zones + match.index;
    source.setSelectionRange(at, at);
    source.scrollTop = (source.value.slice(0, at).split('\n').length - 1) * parseFloat(getComputedStyle(source).lineHeight);
  });
  source.addEventListener('input', read);
  declaration.addEventListener('input', () => {
    syncSave();
    graphNotice(declaration.value !== savedGraph ? 'Rerender to use these graph edits.' : '');
  });
  action('rerender').addEventListener('click', rerenderGraph);
  action('audition-rerender').addEventListener('click', () => {
    const index = rerenderedZone();
    if (index < 0) return;
    tab('waveform');
    select(index);
    wavePanel.querySelector('[data-wave-action=play]').click();
  });
  expansionInputs.addEventListener('input', () => syncSave());
  action('plan-expansion').addEventListener('click', () => expandGraph('plan'));
  action('render-expansion').addEventListener('click', () => expandGraph('render'));
  action('audition-expansion').addEventListener('click', () => {
    const index = documentMap?.zones.findIndex(z => previousRender?.added?.has(z.asset)) ?? -1;
    if (index < 0) return graphNotice('Choose an added recording from Map to audition it.', true);
    const added = documentMap.zones[index];
    const note = clamp(added.Root, added.KeyLow, added.KeyHigh);
    tab('map');
    select(index);
    center(note);
    play(note, added.Layer);
  });
  action('cancel-render').addEventListener('click', () => {
    graphRender?.abort();
    graphNotice('Render canceled. Your graph draft and map are ready to edit.');
  });
  action('reset-graph').addEventListener('click', () => {
    declaration.value = savedGraph;
    graphNotice('');
    syncSave();
  });
  action('restore-render').addEventListener('click', () => {
    const expanded = previousRender?.candidate;
    if (expanded) {
      if (source.value !== expanded) return;
      stopPreview();
      source.value = previousRender.source;
      previousRender = undefined;
      read();
      graphNotice('Expansion discarded. Your earlier map and waveform edits are ready.');
      return;
    }
    const prior = priorGraphMap();
    if (!prior) return graphNotice('Open the saved version to audition its render.', true);
    stopPreview();
    documentMap = prior;
    previousRender = undefined;
    write();
    graphNotice('Prior audio restored with your current mapping and waveform edits.');
  });
  field('name').addEventListener('change', () => {
    if (field('name').disabled || field('name').readOnly) return;
    documentMap.id = field('name').value.trim();
    write();
  });
  field('zone').addEventListener('change', () => select(Number(field('zone').value), true));
  field('sample').addEventListener('change', () => { sample = field('sample').value; });
  action('apply').addEventListener('click', () => {
    const previous = documentMap.zones[selected];
    const next = {...previous};
    for (const key of numbers) next[key] = field(key).valueAsNumber;
    next.OneShot = field('OneShot').checked;
    if (next.OneShot) { next.Loop = false; next.LoopStart = 0; next.LoopEnd = 0; next.Crossfade = 0; }
    const candidate = {...documentMap, zones: [...documentMap.zones]};
    candidate.zones[selected] = next.VelocityLow !== previous.VelocityLow || next.VelocityHigh !== previous.VelocityHigh ? editedZone(next) : next;
    try { validateShape(candidate); }
    catch (error) { notice(error.message, true); return; }
    documentMap = candidate;
    write();
    center(next.Root);
  });
  action('remove').addEventListener('click', () => { documentMap.zones.splice(selected, 1); write(); });
  action('map').addEventListener('click', () => {
    const root = field('note').valueAsNumber;
    if (!integer(root, 0, 127)) return notice('Choose a MIDI key from 0 to 127.', true);
    try { addZone(documentMap.assets.find(asset => asset.id === sample), root); }
    catch (error) { notice(error.message, true); }
  });
  action('layer').addEventListener('click', () => {
    const zone = documentMap.zones[selected];
    try {
      const layer = makeZone(documentMap.assets.find(asset => asset.id === sample), zone.Root, false);
      const split = Math.floor((zone.VelocityLow + zone.VelocityHigh) / 2);
      Object.assign(layer, {KeyLow: zone.KeyLow, KeyHigh: zone.KeyHigh, OneShot: zone.OneShot,
        VelocityLow: split + 1, VelocityHigh: zone.VelocityHigh});
      zone.VelocityHigh = split;
      editedZone(zone);
      documentMap.zones.push(editedZone(layer));
      selected = documentMap.zones.length - 1;
      write();
    } catch (error) { notice(error.message, true); }
  });
  action('play').addEventListener('click', () => play(field('note').valueAsNumber, field('velocity').valueAsNumber));
  action('play-prior').addEventListener('click', () => {
    playPrior(field('note').valueAsNumber, field('velocity').valueAsNumber);
  });
  for (const [name, velocity] of [['soft', 32], ['medium', 80], ['hard', 120]]) {
    action(name).addEventListener('click', () => play(field('note').valueAsNumber, velocity));
  }
  action('record').addEventListener('click', record);
  action('soundpack').addEventListener('click', () => saveSoundpack());
  action('save-library').addEventListener('click', () => saveSoundpack(true));
  files.addEventListener('change', () => addFiles([...files.files]));
  mapPanel.addEventListener('dragover', event => {
    if (!event.dataTransfer.types.includes('Files')) return;
    event.preventDefault();
    mapPanel.dataset.drop = '';
  });
  mapPanel.addEventListener('dragleave', event => {
    if (!mapPanel.contains(event.relatedTarget)) delete mapPanel.dataset.drop;
  });
  mapPanel.addEventListener('drop', event => {
    if (!event.dataTransfer.files.length) return;
    event.preventDefault();
    delete mapPanel.dataset.drop;
    if (mic || pendingMic) return;
    const key = event.target.closest('[data-note]');
    const root = key ? Number(key.dataset.note) : grid.contains(event.target) && documentMap?.zones.length ? position(event).note : undefined;
    addFiles([...event.dataTransfer.files], root);
  });
  form.addEventListener('submit', event => {
    if (save.disabled) event.preventDefault();
  });
  form.addEventListener('keydown', event => {
    if (event.key !== 'Enter') return;
    if (expansionInputs.contains(event.target)) {
      event.preventDefault();
      action('plan-expansion').click();
      return;
    }
    const key = event.target.dataset.visualField;
    if (numbers.includes(key)) {
      event.preventDefault();
      action('apply').click();
    } else if (key === 'note' || key === 'velocity') {
      event.preventDefault();
      action('play').click();
    }
  });
  window.addEventListener('pagehide', () => {
    closing = true;
    waveform.hide();
    soundpack?.abort();
    graphRender?.abort();
    stopPreview();
    releaseMic();
  });
  window.addEventListener('pageshow', () => { closing = false; });
  read();
  const initialRoot = documentMap?.zones[selected]?.Root ?? 60;
  const recipe = documentMap?.graph_recipe?.extension ?? documentMap?.graph_recipe;
  field('note').value = initialRoot;
  center(recipe ? Math.round((recipe.key_low + recipe.key_high) / 2) : initialRoot);
})();
