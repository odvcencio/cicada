(() => {
  'use strict';
  if (window.__cicadaSoundpackLibrary) return;
  window.__cicadaSoundpackLibrary = true;

  const selector = '[data-soundpack-library]';
  const panel = () => document.querySelector(selector);
  const field = (root, key) => root.querySelector(`[data-soundpack-field="${key}"]`);
  const action = (root, key) => root.querySelector(`[data-soundpack-action="${key}"]`);
  const title = entry => entry.display_name || entry.id.replaceAll('_', ' ');
  const normalize = text => text.toLowerCase().replace(/[_-]+/g, ' ');
  const pitch = n => ['C','C♯','D','D♯','E','F','F♯','G','G♯','A','A♯','B'][n % 12] + (Math.floor(n / 12) - 1);
  const dates = new Intl.DateTimeFormat(undefined, {month: 'short', day: 'numeric', hour: 'numeric', minute: 'numeric'});
  let groups = new Map(), removed = [], unreadable = 0, loaded = false, opened = false;
  let query = '', tag = '', favoritesOnly = false, selected = '', pin = '', preview, catalog;
  let confirming, managing = false, draft = {}, notice = '';
  let usageEntry, usage, usageRequest, usageOpen = false, archivedPin = '', usageRevision = '';
  let comparison, trackPreview;

  function selectedVersion() {
    const revisions = groups.get(selected) ?? [];
    return revisions.find(entry => entry.sha256 === pin) ?? revisions[0];
  }

  function versionLabel(entry) {
    return `${entry.sha256.slice(0, 7)} · ${dates.format(new Date(entry.saved_at))}`;
  }

  function summary(entry) {
    const range = entry.key_low < 0 ? '' : entry.key_low === entry.key_high ? ` · ${pitch(entry.key_low)}` : ` · ${pitch(entry.key_low)}–${pitch(entry.key_high)}`;
    const size = entry.bytes >= 1024 * 1024 ? `${(entry.bytes / (1024 * 1024)).toFixed(1)} MiB` : `${Math.max(1, Math.round(entry.bytes / 1024))} KiB`;
    return `${entry.zones} ${entry.zones === 1 ? 'zone' : 'zones'}${range} · ${size}`;
  }

  function errorStatus(node, message, error = false) {
    node.textContent = message;
    node.toggleAttribute('data-error', error);
  }

  function stopPreview(message = '') {
    if (preview) {
      preview.request.abort();
      preview.audio.pause();
      preview.audio.removeAttribute('src');
      preview.audio.hidden = true;
      if (preview.url) URL.revokeObjectURL(preview.url);
      preview = undefined;
    }
    const root = panel();
    if (root) {
      action(root, 'preview').textContent = 'Preview';
      errorStatus(root.querySelector('[data-soundpack-preview-status]'), message);
    }
  }

  function showSelection(root) {
    const revisions = groups.get(selected) ?? [];
    const entry = selectedVersion();
    const detail = root.querySelector('.saved-soundpack-detail');
    detail.hidden = !entry;
    for (const row of root.querySelectorAll('[data-soundpack-id]')) row.setAttribute('aria-pressed', String(row.dataset.soundpackId === selected));
    if (!entry) {
      cancelRemoval(root);
      syncUsage(root);
      return;
    }
    if (pin && pin !== entry.sha256) stopPreview();
    pin = entry.sha256;
    if (confirming?.sha256 === pin) showRemoval(root);
    else cancelRemoval(root);
    root.querySelector('[data-soundpack-name]').textContent = title(entry);
    root.querySelector('[data-soundpack-info]').textContent = summary(entry);
    const star = action(root, 'favorite');
    star.textContent = entry.favorite ? '★' : '☆';
    star.setAttribute('aria-pressed', String(!!entry.favorite));
    const chips = (entry.tags ?? []).map(label => {
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = label;
      button.dataset.soundpackTag = label.toLowerCase();
      button.setAttribute('aria-label', `Filter by ${label}`);
      button.setAttribute('aria-pressed', String(button.dataset.soundpackTag === tag));
      return button;
    });
    root.querySelector('.saved-soundpack-tags').replaceChildren(...chips);
    const version = field(root, 'version');
    version.replaceChildren(...revisions.map((item, i) => new Option(`${i === 0 ? 'Latest · ' : ''}${versionLabel(item)}`, item.sha256)));
    version.value = pin;
    if (draft.id !== selected) draft = {id: selected};
    field(root, 'display_name').value = draft.display_name ?? title(entry);
    field(root, 'tags').value = draft.tags ?? (entry.tags ?? []).join(', ');
    const form = detail.querySelector('.saved-soundpack-load');
    if (form) {
      form.elements.soundpack_pin.value = pin;
      form.elements.name.placeholder = entry.id;
      form.querySelector('[type="submit"]').disabled = false;
    }
    const edit = detail.querySelector('[data-soundpack-open-map]');
    if (edit) {
      edit.elements.edit_library_pack.value = pin;
      edit.querySelector('[type="submit"]').disabled = false;
    }
    syncUsage(root);
  }

  function render(root) {
    const tags = new Map();
    for (const [entry] of groups.values()) {
      for (const label of entry.tags ?? []) tags.set(label.toLowerCase(), label);
    }
    if (tag && !tags.has(tag)) tag = '';
    const tagFilter = field(root, 'filter-tag');
    tagFilter.replaceChildren(new Option('All tags', ''), ...[...tags].sort().map(([value, label]) => new Option(label, value)));
    tagFilter.value = tag;
    tagFilter.disabled = !tags.size;
    action(root, 'filter-favorites').setAttribute('aria-pressed', String(favoritesOnly));
    const words = normalize(query).trim().split(/\s+/).filter(Boolean);
    const matches = [...groups.values()].filter(revisions => {
      const entry = revisions[0];
      const labels = entry.tags ?? [];
      if ((favoritesOnly && !entry.favorite) || (tag && !labels.some(label => label.toLowerCase() === tag))) return false;
      const text = normalize([entry.id, title(entry), ...labels, ...revisions.map(item => item.description)].join(' '));
      return words.every(word => text.includes(word));
    });
    if (!matches.some(revisions => revisions[0].id === selected)) {
      stopPreview();
      selected = matches[0]?.[0]?.id ?? '';
      pin = '';
    }
    const rows = matches.map(revisions => {
      const entry = revisions[0];
      const row = document.createElement('li');
      const button = document.createElement('button');
      button.type = 'button';
      button.dataset.soundpackId = entry.id;
      const name = document.createElement('strong');
      name.textContent = title(entry);
      if (entry.favorite) {
        const star = document.createElement('span');
        star.textContent = ' ★';
        star.setAttribute('aria-label', 'Favorite');
        name.append(star);
      }
      const detail = document.createElement('small');
      detail.textContent = revisions.length === 1 ? summary(entry) : `${revisions.length} versions · ${summary(entry)}`;
      button.append(name, detail);
      row.append(button);
      return row;
    });
    root.querySelector('.saved-soundpack-results').replaceChildren(...rows);
    const filtered = words.length || tag || favoritesOnly;
    const status = matches.length ? `${matches.length} ${matches.length === 1 ? 'instrument' : 'instruments'}` : filtered ? 'No saved soundpacks match.' : 'Use Save to library in Visual Sampler or import a soundpack.';
    errorStatus(root.querySelector('[data-soundpack-results]'), status + (unreadable ? ` ${unreadable} saved ${unreadable === 1 ? 'version needs' : 'versions need'} attention.` : ''));
    showSelection(root);
    renderRemoved(root);
    if (notice) errorStatus(root.querySelector('[data-soundpack-manage-status]'), notice.text, notice.error);
    setManagementBusy(root);
  }

  async function read(response) {
    if (response.ok) return response;
    const message = response.headers.get('Content-Type')?.includes('json') ? (await response.json()).error : (await response.text()).trim();
    throw new Error(message || `Request failed (${response.status})`);
  }

  async function refresh(root) {
    catalog?.abort();
    const request = new AbortController();
    catalog = request;
    errorStatus(root.querySelector('[data-soundpack-results]'), 'Reading saved soundpacks…');
    try {
      const response = await read(await fetch('/__soundpack-library', {signal: request.signal}));
      const result = await response.json();
      if (request.signal.aborted) return;
      groups = new Map();
      for (const entry of result.entries) {
        if (!groups.has(entry.id)) groups.set(entry.id, []);
        groups.get(entry.id).push(entry);
      }
      removed = result.removed ?? [];
      unreadable = result.unreadable;
      loaded = true;
      if (panel()?.open) render(panel());
      return true;
    } catch (error) {
      if (!request.signal.aborted && panel()?.open) errorStatus(panel().querySelector('[data-soundpack-results]'), error.message, true);
    } finally {
      if (catalog === request) catalog = undefined;
    }
    return false;
  }

  function renderRemoved(root) {
    const archive = root.querySelector('[data-soundpack-removed]');
    archive.hidden = !removed.length;
    archive.querySelector('summary').textContent = `Removed versions (${removed.length})`;
    const rows = removed.map(entry => {
      const row = document.createElement('li');
      const label = document.createElement('span');
      label.textContent = `${title(entry)} · ${versionLabel(entry)}`;
      const restore = document.createElement('button');
      restore.type = 'button';
      restore.dataset.soundpackRestore = entry.sha256;
      restore.textContent = 'Restore';
      restore.setAttribute('aria-label', `Restore ${title(entry)} version ${entry.sha256.slice(0, 7)}`);
      const actions = document.createElement('div');
      const usage = document.createElement('button');
      usage.type = 'button';
      usage.textContent = 'Usage';
      usage.dataset.soundpackArchivedUsage = entry.sha256;
      usage.setAttribute('aria-label', `Usage for ${title(entry)} version ${entry.sha256.slice(0, 7)}`);
      actions.append(usage, restore);
      row.append(label, actions);
      return row;
    });
    archive.querySelector('ul').replaceChildren(...rows);
  }

  function manageStatus(text, error = false) {
    notice = {text, error};
    const root = panel();
    if (root) errorStatus(root.querySelector('[data-soundpack-manage-status]'), text, error);
  }

  function setManagementBusy(root) {
    for (const button of root.querySelectorAll('.saved-soundpack-management button, [data-soundpack-action="favorite"], [data-soundpack-restore]')) {
      button.disabled = managing;
    }
  }

  async function manage(root, sha256, change, message, applied) {
    if (managing || !sha256) return;
    managing = true;
    setManagementBusy(root);
    manageStatus('Saving library change…');
    try {
      const csrf = root.querySelector(':scope > input[name="csrf_token"]').value;
      await read(await fetch('/__soundpack-library/manage', {method: 'POST',
        headers: {'Content-Type': 'application/json', 'X-CSRF-Token': csrf},
        body: JSON.stringify({version: 1, sha256, ...change})}));
      applied?.();
      manageStatus(message);
      const current = panel();
      if (current?.open && !await refresh(current)) manageStatus(`${message} Refresh to see the current library.`);
      return true;
    } catch (error) {
      manageStatus(error.message, true);
    } finally {
      managing = false;
      if (panel()) setManagementBusy(panel());
    }
    return false;
  }

  function beginRemoval(root) {
    confirming = selectedVersion();
    if (!confirming) return;
    showRemoval(root);
    action(root, 'cancel-remove').focus();
  }

  function showRemoval(root) {
    const only = groups.get(confirming.id).length === 1;
    root.querySelector('[data-soundpack-remove-label]').textContent =
      `Remove ${title(confirming)} version ${versionLabel(confirming)} from Saved soundpacks? Songs keep playing their own copy.${only ? ' This is the last active version.' : ''}`;
    root.querySelector('[data-soundpack-confirm]').hidden = false;
  }

  function cancelRemoval(root) {
    confirming = undefined;
    root.querySelector('[data-soundpack-confirm]').hidden = true;
  }

  async function removeVersion(root) {
    const entry = confirming;
    if (!entry || pin !== entry.sha256) return;
    stopPreview();
    const saved = await manage(root, entry.sha256, {removed: true}, 'Version removed. Open Removed versions to restore it.', () => {
      const versions = groups.get(entry.id);
      const index = versions.findIndex(item => item.sha256 === entry.sha256);
      if (pin === entry.sha256) pin = (versions[index - 1] ?? versions[index + 1])?.sha256 ?? '';
      if (panel()) cancelRemoval(panel());
    });
    const current = panel();
    if (saved && current?.open) field(current, groups.has(selected) ? 'version' : 'search').focus();
  }

  async function play(root) {
    stopTrackPreview();
    if (preview) { stopPreview(); return; }
    const audio = root.querySelector('audio');
    const button = action(root, 'preview');
    const status = root.querySelector('[data-soundpack-preview-status]');
    const playing = {audio, request: new AbortController()};
    preview = playing;
    button.textContent = 'Cancel preview';
    errorStatus(status, 'Loading preview…');
    try {
      const response = await read(await fetch(`/media/saved-soundpack?sha256=${encodeURIComponent(pin)}`, {signal: playing.request.signal}));
      const data = await response.blob();
      if (playing.request.signal.aborted) return;
      playing.url = URL.createObjectURL(data);
      audio.src = playing.url;
      audio.hidden = false;
      audio.onended = () => { if (preview === playing) stopPreview(); };
      button.textContent = 'Stop preview';
      try {
        await audio.play();
        if (preview === playing) errorStatus(status, 'Playing preview');
      } catch {
        if (preview === playing) errorStatus(status, 'Select Play in the preview.');
      }
    } catch (error) {
      if (preview === playing) { stopPreview(); errorStatus(status, error.message, true); }
    }
  }

  function usagePanel(root) {
    return root.querySelector('[data-soundpack-usage]');
  }

  function syncUsage(root) {
    const details = usagePanel(root);
    const form = details.querySelector('.saved-soundpack-update');
    const revision = form ? `${form.elements.revision.value}/${form.elements.source_revision.value}` : '';
    const archived = removed.find(entry => entry.sha256 === archivedPin);
    const entry = archived ?? selectedVersion();
    const versionChanged = entry?.sha256 !== usageEntry?.sha256;
    const changed = versionChanged || revision !== usageRevision;
    details.hidden = !entry;
    if (changed) {
      usageRequest?.abort();
      usageRequest = usage = undefined;
      if (versionChanged || comparison?.submitted) closeComparison(root);
      else if (comparison) {
        resetAuditions(root);
        comparison.refused = false;
        comparison.notice = 'The saved song changed. Review your track selection.';
      }
    }
    usageEntry = entry;
    usageRevision = revision;
    details.querySelector('[data-soundpack-usage-version]').textContent = entry
      ? `${title(entry)} · ${versionLabel(entry)}${archived ? ' · Removed' : ''}` : '';
    details.open = Boolean(entry && usageOpen);
    if (!details.open) {
      if (changed) paintUsage(root);
      return;
    }
    if (usage || usageRequest) paintUsage(root);
    else refreshUsage(root);
  }

  async function refreshUsage(root) {
    if (!usageEntry) return;
    usageRequest?.abort();
    const request = new AbortController();
    usageRequest = request;
    const sha256 = usageEntry.sha256;
    usage = undefined;
    paintUsage(root);
    try {
      const response = await read(await fetch(`/__soundpack-library/usage?sha256=${encodeURIComponent(sha256)}`, {signal: request.signal}));
      const result = await response.json();
      if (!request.signal.aborted && result.sha256 === sha256) usage = result;
    } catch (error) {
      if (!request.signal.aborted) usage = {error: error.message};
    } finally {
      if (usageRequest === request) {
        usageRequest = undefined;
        if (panel()?.open) paintUsage(panel());
      }
    }
  }

  function paintUsage(root) {
    const details = usagePanel(root);
    const songs = usage?.songs ?? [];
    const count = songs.reduce((total, song) => total + song.tracks.length, 0);
    details.querySelector('summary').textContent = songs.length
      ? `Usage · ${songs.length} ${songs.length === 1 ? 'song' : 'songs'} · ${count} ${count === 1 ? 'track' : 'tracks'}` : 'Song and track usage';
    const unavailable = usage?.unavailable;
    const status = usageRequest ? 'Checking saved songs…' : usage?.error ?? (usage
      ? `${songs.length ? '' : 'No matching tracks. '}Checked ${usage.checked} saved ${usage.checked === 1 ? 'song' : 'songs'} opened in this Studio profile.${
        unavailable ? ` ${unavailable} ${unavailable === 1 ? 'song is' : 'songs are'} unavailable.` : ''}` : '');
    errorStatus(details.querySelector('[data-soundpack-usage-status]'), status, Boolean(usage?.error));
    action(root, 'compare-mix').hidden = !(usage?.newer?.length && comparisonTracks().some(track => track.updateable) &&
      details.querySelector('.saved-soundpack-update'));
    const rows = songs.map(song => {
      const row = document.createElement('li');
      const heading = document.createElement('p');
      const label = document.createElement('strong');
      label.textContent = song.title;
      const meta = document.createElement('small');
      meta.textContent = song.current ? 'This song' : song.path.split(/[/\\]/).slice(-2).join('/');
      meta.title = song.path;
      heading.append(label, meta);
      const tracks = document.createElement('ul');
      tracks.setAttribute('aria-label', `Tracks in ${song.title}`);
      for (const track of song.tracks) {
        const line = document.createElement('li');
        const name = document.createElement('span');
        name.textContent = track.id;
        line.append(name);
        tracks.append(line);
      }
      row.append(heading, tracks);
      return row;
    });
    details.querySelector('.saved-soundpack-usage-songs').replaceChildren(...rows);
    paintComparison(root);
  }

  function comparisonTracks() {
    return usage?.songs?.find(song => song.current)?.tracks ?? [];
  }

  function openComparison(root) {
    const tracks = comparisonTracks().filter(track => track.updateable);
    if (!tracks.length || !usage?.newer?.length) return;
    const active = root.querySelector('.saved-soundpack-load select[name="track"]')?.value;
    comparison = {tracks: new Set([tracks.find(track => track.id === active)?.id ?? tracks[0].id]),
      pin: usage.newer[0].sha256, mode: 'mix', bar: '', loop: true, clips: new Map()};
    stopPreview();
    paintComparison(root);
  }

  function closeComparison(root, focus = false) {
    resetAuditions(root);
    comparison = undefined;
    const dialog = root?.querySelector('[data-soundpack-compare]');
    if (dialog?.open) dialog.close();
    if (focus) action(root, 'compare-mix')?.focus();
  }

  function paintComparison(root) {
    const dialog = root.querySelector('[data-soundpack-compare]');
    if (!comparison || !dialog) return;
    const form = dialog.querySelector('form');
    const versions = usage?.newer ?? [];
    const tracks = comparisonTracks();
    if (usage && !usage.error) {
      const eligible = new Set(tracks.filter(track => track.updateable).map(track => track.id));
      for (const id of comparison.tracks) if (!eligible.has(id)) comparison.tracks.delete(id);
      if (!versions.some(entry => entry.sha256 === comparison.pin)) comparison.pin = versions[0]?.sha256 ?? '';
    }
    const picker = form.elements.soundpack_pin;
    if (versions.length) picker.replaceChildren(...versions.map(entry => new Option(versionLabel(entry), entry.sha256)));
    picker.value = comparison.pin;
    form.elements.soundpack_from.value = usageEntry.sha256;
    form.elements.soundpack_tracks.value = JSON.stringify([...comparison.tracks]);
    form.querySelector('[data-soundpack-current-pin]').textContent = `${title(usageEntry)} · ${versionLabel(usageEntry)}`;
    const count = comparison.tracks.size;
    if (count !== 1) comparison.mode = 'mix';
    const mode = field(root, 'mode');
    mode.querySelector('option[value="solo"]').disabled = count !== 1;
    mode.value = comparison.mode;
    field(root, 'start-bar').value = comparison.bar;
    dialog.querySelector('[data-soundpack-start-bar]').hidden = comparison.mode !== 'mix';
    dialog.querySelector('[data-soundpack-loop]').checked = comparison.loop;
    const all = dialog.querySelector('[data-soundpack-select-all]');
    const eligibleCount = tracks.filter(track => track.updateable).length;
    all.checked = count > 0 && count === eligibleCount;
    all.indeterminate = count > 0 && count < eligibleCount;
    all.disabled = !eligibleCount;
    if (usage) paintComparisonTracks(form, tracks);
    form.querySelector('[data-soundpack-update-count]').textContent = count
      ? `${count} selected · One Undo step` : 'Select tracks to compare.';
    const submit = form.querySelector('[type="submit"]');
    const canUpdate = Boolean(count && versions.length && !usageRequest);
    submit.disabled = !canUpdate || comparison.refused;
    submit.textContent = count === 1 ? 'Update 1 track' : count > 1 ? `Update ${count} tracks` : 'Update tracks';
    for (const actionName of ['audition-current', 'audition-newer']) action(root, actionName).disabled = !canUpdate;
    if (!dialog.open) {
      dialog.showModal();
      picker.focus();
      drawAuditionWave(dialog);
    }
    if (!trackPreview) errorStatus(form.querySelector('[data-soundpack-audition-status]'),
      comparison.notice || usage?.error || (usageRequest ? 'Checking saved tracks…' : 'Compare the same passage through the saved mixer.'),
      Boolean(usage?.error || comparison.refused));
  }

  function paintComparisonTracks(form, tracks) {
    const focus = document.activeElement?.dataset.soundpackSelectTrack;
    const rows = tracks.map(track => {
      const row = document.createElement('li');
      const label = document.createElement('label');
      const check = document.createElement('input');
      check.type = 'checkbox';
      check.dataset.soundpackSelectTrack = track.id;
      check.disabled = !track.updateable;
      check.checked = comparison.tracks.has(track.id);
      const name = document.createElement('span');
      name.textContent = track.id;
      label.append(check, name);
      const state = !track.updateable ? 'Direct sampler required' : track.mix_state === 'muted' ? 'Muted in mixer'
        : track.mix_state === 'outside_solo' ? 'Outside saved solo' : '';
      if (state) {
        const hint = document.createElement('small');
        hint.textContent = state;
        label.append(hint);
      }
      row.append(label);
      return row;
    });
    form.querySelector('[data-soundpack-compare-tracks]').replaceChildren(...rows);
    if (focus) [...form.querySelectorAll('[data-soundpack-select-track]')].find(input => input.dataset.soundpackSelectTrack === focus)?.focus({preventScroll: true});
  }

  function stopTrackPreview() {
    if (!trackPreview) return;
    const {request, audio, button} = trackPreview;
    trackPreview = undefined;
    request.abort();
    audio.pause();
    button.setAttribute('aria-pressed', 'false');
  }

  function resetAuditions(root) {
    stopTrackPreview();
    if (comparison) {
      for (const clip of comparison.clips.values()) URL.revokeObjectURL(clip.url);
      comparison.clips.clear();
    }
    const dialog = root?.querySelector('[data-soundpack-compare]');
    if (!dialog) return;
    const audio = dialog.querySelector('audio');
    audio.pause();
    audio.ontimeupdate = audio.onended = null;
    audio.removeAttribute('src');
    audio.load();
    audio.hidden = true;
    drawAuditionWave(dialog);
  }

  function auditionWave(data) {
    const wav = new DataView(data);
    const frames = Math.floor((wav.byteLength - 44) / 8);
    const peaks = new Float32Array(256);
    for (let i = 0; i < frames; i++) {
      const bin = Math.floor(i * peaks.length / frames);
      const at = 44 + i * 8;
      peaks[bin] = Math.max(peaks[bin], Math.abs(wav.getFloat32(at, true)), Math.abs(wav.getFloat32(at + 4, true)));
    }
    return {peaks, duration: frames / wav.getUint32(24, true)};
  }

  function drawAuditionWave(dialog, clip, position = 0) {
    const canvas = dialog.querySelector('canvas');
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    const {width, height} = canvas;
    const styles = getComputedStyle(canvas);
    const accent = styles.getPropertyValue('--mint');
    ctx.clearRect(0, 0, width, height);
    ctx.fillStyle = styles.getPropertyValue('--border');
    ctx.fillRect(0, height / 2, width, 2);
    if (!clip) return;
    const dx = width / clip.peaks.length;
    const playhead = position / clip.duration * width;
    clip.peaks.forEach((peak, i) => {
      const extent = Math.max(1, Math.min(1, peak) * height * .48);
      ctx.fillStyle = i * dx <= playhead ? accent : styles.getPropertyValue('--muted');
      ctx.fillRect(i * dx, height / 2 - extent, Math.max(1, dx - 1), 2 * extent);
    });
    ctx.fillStyle = styles.getPropertyValue('--amber');
    ctx.fillRect(playhead, 0, 2, height);
  }

  async function pauseSongForAudition(form, signal) {
    const response = await read(await fetch('/api/transport', {signal}));
    const state = await response.json();
    if (!state.playing && !state.browserPlaying) return;
    const values = form.elements;
    const pause = await fetch('/__actions/transport', {method: 'POST', signal,
      headers: {Accept: 'application/json', 'X-CSRF-Token': values.csrf_token.value},
      body: new URLSearchParams({action: 'pause', revision: values.revision.value, csrf_token: values.csrf_token.value})});
    if (!pause.ok) {
      const failure = await pause.json().catch(() => ({}));
      throw new Error(failure.message || failure.error || 'Pause Studio playback to hear the audition.');
    }
  }

  async function auditionTrack(root, version) {
    if (!comparison || !comparison.tracks.size) return;
    const button = action(root, `audition-${version}`);
    const form = button.form;
    const status = form.querySelector('[data-soundpack-audition-status]');
    const audio = form.querySelector('audio');
    if (comparison.mode === 'mix' && !field(root, 'start-bar').reportValidity()) return;
    if (trackPreview?.button === button && (!audio.paused || !trackPreview.clip)) {
      stopTrackPreview();
      errorStatus(status, 'Audition paused.');
      return;
    }
    const position = audio.getAttribute('src') && Number.isFinite(audio.currentTime) ? audio.currentTime : 0;
    stopTrackPreview();
    stopPreview();
    const request = new AbortController();
    const playing = {audio, request, button};
    trackPreview = playing;
    button.setAttribute('aria-pressed', 'true');
    comparison.notice = '';
    errorStatus(status, version === 'newer' ? 'Checking and rendering the newer version…' : 'Rendering the current version…');
    try {
      let clip = comparison.clips.get(version);
      if (!clip) {
        const response = await fetch('/__soundpack-library/audition', {method: 'POST', signal: request.signal,
          headers: {'Content-Type': 'application/json', 'X-CSRF-Token': form.elements.csrf_token.value},
          body: JSON.stringify({version: 1, action: version, tracks: [...comparison.tracks], mode: comparison.mode,
            from_bar: comparison.mode === 'mix' ? Number(comparison.bar) : 0,
            from_sha256: form.elements.soundpack_from.value, sha256: form.elements.soundpack_pin.value,
            revision: form.elements.revision.value, source_revision: form.elements.source_revision.value})});
        if (!response.ok) {
          const problem = await response.clone().json().catch(() => ({}));
          if (request.signal.aborted) return;
          if (version === 'newer' && problem.reason === 'result_invalid') comparison.refused = true;
          await read(response);
        }
        const data = await response.arrayBuffer();
        if (request.signal.aborted) return;
        clip = {...auditionWave(data), url: URL.createObjectURL(new Blob([data], {type: 'audio/wav'})),
          label: response.headers.get('X-Cicada-Audition') || 'Track audition',
          withoutPart: response.headers.get('X-Cicada-Audition-No-Part') || ''};
        comparison.clips.set(version, clip);
        if (version === 'newer') comparison.refused = false;
      }
      await pauseSongForAudition(form, request.signal);
      if (request.signal.aborted) return;
      playing.clip = clip;
      const dialog = form.closest('dialog');
      if (audio.getAttribute('src') !== clip.url) {
        audio.src = clip.url;
        audio.currentTime = Math.min(position, Math.max(0, clip.duration - .01));
      }
      audio.loop = comparison.loop;
      audio.hidden = false;
      audio.ontimeupdate = () => drawAuditionWave(dialog, clip, audio.currentTime);
      audio.onended = () => button.setAttribute('aria-pressed', 'false');
      drawAuditionWave(dialog, clip, position);
      const label = `${clip.label} · ${clip.duration.toFixed(1)} s${clip.withoutPart ? ` · No part here for ${clip.withoutPart.split(',').join(', ')}` : ''}`;
      comparison.notice = label;
      errorStatus(status, label);
      try { await audio.play(); }
      catch { if (trackPreview === playing) errorStatus(status, `${label} · select Play to listen.`); }
    } catch (error) {
      if (trackPreview !== playing) return;
      stopTrackPreview();
      comparison.notice = error.message;
      errorStatus(status, error.message, true);
      if (comparison.refused) form.querySelector('[type="submit"]').disabled = true;
    }
  }

  document.addEventListener('toggle', event => {
    const root = event.target;
    if (root.matches?.('[data-soundpack-usage]')) {
      if (!root.hidden && root.closest(selector)?.open) {
        usageOpen = root.open;
        if (usageOpen && !usage && !usageRequest) refreshUsage(root.closest(selector));
        if (!usageOpen) closeComparison(root.closest(selector));
      }
      return;
    }
    if (!root.matches?.(selector)) return;
    opened = root.open;
    if (!opened) { stopPreview(); closeComparison(root); cancelRemoval(root); return; }
    field(root, 'search').value = query;
    if (loaded) render(root);
    refresh(root);
  }, true);
  document.addEventListener('input', event => {
    const input = event.target;
    switch (input.dataset?.soundpackField) {
      case 'search':
        query = input.value;
        if (loaded) render(input.closest(selector));
        break;
      case 'display_name':
      case 'tags':
        draft[input.dataset.soundpackField] = input.value;
        break;
    }
  });
  document.addEventListener('change', event => {
    const input = event.target;
    const root = input.closest?.(selector);
    if (!root) return;
    if (input.dataset.soundpackField === 'version') {
      stopPreview();
      archivedPin = '';
      pin = input.value;
      showSelection(root);
    } else if (input.dataset.soundpackField === 'filter-tag') {
      tag = input.value;
      render(root);
    } else if (comparison && input.closest('[data-soundpack-compare]')) {
      if (input.hasAttribute('data-soundpack-loop')) {
        comparison.loop = input.checked;
        input.form.querySelector('audio').loop = input.checked;
        return;
      }
      resetAuditions(root);
      comparison.notice = '';
      input.form.querySelector('[data-workspace-action-error]').textContent = '';
      if (input.dataset.soundpackField === 'upgrade-version') {
        comparison.pin = input.value;
        comparison.refused = false;
      } else if (input.dataset.soundpackField === 'mode') {
        comparison.mode = input.value;
      } else if (input.dataset.soundpackField === 'start-bar') {
        comparison.bar = input.value;
      } else if (input.hasAttribute('data-soundpack-select-all')) {
        comparison.tracks = new Set(comparisonTracks().filter(track => input.checked && track.updateable).map(track => track.id));
        comparison.refused = false;
      } else if (input.dataset.soundpackSelectTrack) {
        if (input.checked) comparison.tracks.add(input.dataset.soundpackSelectTrack);
        else comparison.tracks.delete(input.dataset.soundpackSelectTrack);
        comparison.refused = false;
      }
      paintComparison(root);
    }
  });
  document.addEventListener('click', event => {
    const button = event.target.closest?.('button');
    const root = button?.closest(selector);
    if (!root) return;
    if (button.dataset.soundpackId) {
      if (selected !== button.dataset.soundpackId) { stopPreview(); pin = ''; }
      archivedPin = '';
      selected = button.dataset.soundpackId;
      showSelection(root);
      return;
    }
    if (button.dataset.soundpackArchivedUsage) {
      archivedPin = button.dataset.soundpackArchivedUsage;
      usageOpen = true;
      syncUsage(root);
      usagePanel(root).querySelector('summary').focus();
      return;
    }
    if (button.dataset.soundpackTag) {
      tag = tag === button.dataset.soundpackTag ? '' : button.dataset.soundpackTag;
      render(root);
      field(root, 'filter-tag').focus();
      return;
    }
    if (button.dataset.soundpackRestore) {
      const restored = removed.find(item => item.sha256 === button.dataset.soundpackRestore);
      if (restored) manage(root, restored.sha256, {removed: false}, 'Version restored.', () => {
        stopPreview();
        if (archivedPin === restored.sha256) archivedPin = '';
        selected = restored.id;
        pin = restored.sha256;
      });
      return;
    }
    switch (button.dataset.soundpackAction) {
      case 'preview': play(root); break;
      case 'refresh': refresh(root); break;
      case 'refresh-usage': stopTrackPreview(); refreshUsage(root); break;
      case 'compare-mix': openComparison(root); break;
      case 'audition-current': auditionTrack(root, 'current'); break;
      case 'audition-newer': auditionTrack(root, 'newer'); break;
      case 'cancel-compare': closeComparison(root, true); break;
      case 'favorite': {
        const entry = selectedVersion();
        if (entry) manage(root, entry.sha256, {favorite: !entry.favorite}, entry.favorite ? 'Removed from favorites.' : 'Added to favorites.');
        break;
      }
      case 'filter-favorites':
        favoritesOnly = !favoritesOnly;
        render(root);
        break;
      case 'remove': beginRemoval(root); break;
      case 'cancel-remove':
        cancelRemoval(root);
        action(root, 'remove').focus();
        break;
      case 'confirm-remove': removeVersion(root); break;
    }
  });
  document.addEventListener('submit', event => {
    const form = event.target;
    if (form.dataset?.soundpackEdit) {
      event.preventDefault();
      event.stopImmediatePropagation();
      const entry = selectedVersion();
      if (!entry) return;
      const root = form.closest(selector);
      const key = form.dataset.soundpackEdit;
      const input = field(root, key).value;
      const newValue = key === 'tags' ? input.split(',').map(label => label.trim()).filter(Boolean) : input.trim();
      manage(root, entry.sha256, {[key]: newValue}, key === 'tags' ? 'Tags saved.' : 'Soundpack renamed.', () => {
        if (draft.id === entry.id && draft[key] === input) delete draft[key];
      });
      return;
    }
    if (!form.matches?.('.saved-soundpack-load, .saved-soundpack-update')) return;
    if (form.dataset.gosxFormState === 'pending' || form.querySelector('[data-workspace-pending]')) {
      event.preventDefault();
      event.stopImmediatePropagation();
      return;
    }
    stopPreview();
    if (comparison && form.matches('.saved-soundpack-update')) {
      comparison.submitted = true;
      resetAuditions(form.closest(selector));
      form.querySelector('[data-workspace-action-error]').textContent = '';
    }
  }, true);
  document.addEventListener('cancel', event => {
    if (event.target.matches?.('[data-soundpack-compare]')) {
      event.preventDefault();
      closeComparison(event.target.closest(selector), true);
    }
  }, true);
  document.addEventListener('keydown', event => {
    const group = event.target.closest?.('[data-soundpack-confirm]');
    if (event.key !== 'Escape' || !group || managing) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    const root = group.closest(selector);
    cancelRemoval(root);
    action(root, 'remove').focus();
  }, true);
  document.addEventListener('cicada:workspace-updated', () => {
    const root = panel();
    if (preview && (!preview.audio.isConnected || !preview.audio.getAttribute('src'))) stopPreview();
    if (trackPreview && (!trackPreview.audio.isConnected || trackPreview.clip && !trackPreview.audio.getAttribute('src'))) stopTrackPreview();
    if (!opened || !root) return;
    root.open = true;
    field(root, 'search').value = query;
    if (loaded) render(root);
  });
  window.addEventListener('pagehide', () => { catalog?.abort(); usageRequest?.abort(); stopPreview(); resetAuditions(panel()); });
})();
