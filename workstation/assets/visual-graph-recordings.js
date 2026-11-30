function visualGraphRecordings(panel, pitch, changed) {
  const table = panel.querySelector('[data-graph-recording-grid]');
  const count = panel.querySelector('[data-recording-count]');
  const revisions = panel.querySelector('[data-recording-revisions]');
  const pickRevision = panel.querySelector('[data-recording-revision]');
  const earlierCode = panel.querySelector('[data-recording-source]');
  const all = panel.querySelector('[data-recording-pick=all]');
  const clear = panel.querySelector('[data-recording-pick=clear]');
  const controls = new Map();
  let documentMap, chosen, assets = [], sources = {};

  function tag(name, text) {
    const element = document.createElement(name);
    if (text) element.textContent = text;
    return element;
  }

  function checkbox(parent, ids, label, text) {
    const control = tag('input');
    control.type = 'checkbox';
    control.setAttribute('aria-label', label);
    const wrapper = tag('label');
    wrapper.append(control, tag('span', text));
    parent.append(wrapper);
    controls.set(control, ids);
    return wrapper;
  }

  function showEarlier() {
    earlierCode.value = sources[pickRevision.value] ?? '';
    earlierCode.hidden = !earlierCode.value;
  }

  function rebuild(map) {
    documentMap = map;
    sources = map?.graph_recipe?.previous_declarations ?? {};
    assets = map?.assets.filter(a => Number.isInteger(a?.generated?.note) && Number.isInteger(a.generated.velocity) && typeof a.generated.recipe_sha256 === 'string') ?? [];
    const knownIDs = new Set(assets.map(a => a.id));
    if (chosen) chosen = new Set([...chosen].filter(id => knownIDs.has(id)));
    const notes = [...new Set(assets.map(a => a.generated.note))].sort((a,b) => a-b);
    const velocities = [...new Set(assets.map(a => a.generated.velocity))].sort((a,b) => a-b);
    const uses = new Map();
    for (const z of map?.zones ?? []) uses.set(z.asset, (uses.get(z.asset) ?? 0) + 1);
    controls.clear();
    const headers = tag('tr');
    headers.append(tag('th', 'Recorded root'));
    for (const velocity of velocities) {
      const th = tag('th');
      th.scope = 'col';
      checkbox(th, assets.filter(a => a.generated.velocity === velocity).map(a => a.id), `Select velocity ${velocity}`, `v${velocity}`);
      headers.append(th);
    }
    const rows = notes.map(note => {
      const row = tag('tr');
      const th = tag('th');
      th.scope = 'row';
      const root = pitch(note);
      const samples = assets.filter(a => a.generated.note === note);
      checkbox(th, samples.map(a => a.id), `Select root ${root}`, `${root} · ${note}`);
      row.append(th);
      for (const velocity of velocities) {
        const td = tag('td');
        const slots = samples.filter(a => a.generated.velocity === velocity);
        for (const asset of slots) {
          const hash = asset.generated.recipe_sha256;
          const revision = sources[hash] ? hash.slice(0, 7) : 'Current';
          const zones = uses.get(asset.id) ?? 0;
          const label = `${root} at velocity ${velocity}${slots.length > 1 ? ` · ${asset.id}` : ''}, ${zones} ${zones === 1 ? 'zone' : 'zones'}`;
          const wrapper = checkbox(td, [asset.id], label, revision);
          wrapper.dataset.recordingId = asset.id;
          wrapper.title = `${label} · graph ${hash.slice(0, 7)}`;
          wrapper.append(tag('small', `${zones} ${zones === 1 ? 'zone' : 'zones'}`));
        }
        if (!slots.length) td.append(tag('span', '—'));
        row.append(td);
      }
      return row;
    });
    table.tHead.replaceChildren(headers);
    table.tBodies[0].replaceChildren(...rows);
    const current = pickRevision.value;
    const hashes = Object.keys(sources);
    revisions.hidden = !hashes.length;
    pickRevision.replaceChildren(new Option('Choose a graph', ''), ...hashes.map(hash => new Option(`Graph ${hash.slice(0, 7)}`, hash)));
    pickRevision.value = sources[current] ? current : '';
    showEarlier();
  }

  function sync(map, busy, rerendered) {
    if (map !== documentMap) rebuild(map);
    const selected = assets.filter(a => !chosen || chosen.has(a.id));
    const total = selected.length;
    count.textContent = `${total} of ${assets.length} selected`;
    all.disabled = busy || total === assets.length;
    clear.disabled = busy || !total;
    for (const [control, ids] of controls) {
      const checked = chosen ? ids.filter(id => chosen.has(id)).length : ids.length;
      control.checked = checked === ids.length;
      control.indeterminate = checked > 0 && checked < ids.length;
      control.disabled = busy;
      const label = control.parentElement;
      if (label.dataset.recordingId) label.toggleAttribute('data-rerendered', !!rerendered?.has(label.dataset.recordingId));
    }
    return {selected, total: assets.length, older: selected.some(a => sources[a.generated.recipe_sha256])};
  }

  table.addEventListener('change', event => {
    const ids = controls.get(event.target);
    if (!ids) return;
    chosen ??= new Set(assets.map(a => a.id));
    for (const id of ids) {
      if (event.target.checked) chosen.add(id);
      else chosen.delete(id);
    }
    changed();
  });
  all.addEventListener('click', () => { chosen = undefined; changed(); });
  clear.addEventListener('click', () => { chosen = new Set(); changed(); });
  pickRevision.addEventListener('change', showEarlier);
  return {sync, ids: () => assets.filter(a => !chosen || chosen.has(a.id)).map(a => a.id)};
}
