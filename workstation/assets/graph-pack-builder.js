(() => {
  const panel = document.querySelector('[data-graph-pack-builder]');
  if (!panel) return;
  const form = panel.closest('form');
  const status = panel.querySelector('[data-graph-pack-estimate]');
  const render = panel.querySelector('[value=pack]');
  const names = ['key_low', 'key_high', 'key_step', 'hold_ms', 'release_ms'];
  function estimate() {
    const [low, high, step, hold, release] = names.map(name => form.elements[name].valueAsNumber);
    const velocities = form.elements.velocities.value.split(',').map(value => Number(value.trim()));
    const count = (Math.ceil((high - low) / step) + 1) * velocities.length;
    const valid = names.every(name => form.elements[name].validity.valid && Number.isInteger(form.elements[name].valueAsNumber)) &&
      low <= high && velocities.length <= 8 && velocities.every((v, i) => Number.isInteger(v) && v > (velocities[i - 1] ?? 0) && v <= 127);
    const bytes = count * (hold + release) * 48 * 8;
    const exceeds = count > Number(panel.dataset.maxRecordings) || bytes > Number(panel.dataset.maxPcm);
    render.disabled = !valid || exceeds;
    status.toggleAttribute('data-error', !valid || exceeds);
    if (!valid) {
      status.textContent = 'Use an ordered MIDI range and up to eight increasing velocities.';
      return;
    }
    const size = (bytes / (1024 * 1024)).toFixed(1);
    status.textContent = exceeds ? `${count} recordings · ${size} MiB decoded. Use fewer roots or velocities, or shorten the render.` :
      `${count} recordings · ${((hold + release) / 1000).toFixed(2)} s each · ${size} MiB decoded`;
  }
  panel.addEventListener('input', estimate);
  form.addEventListener('submit', event => {
    if (event.submitter?.value === 'pack') status.textContent = 'Rendering keys and velocity layers…';
  });
  estimate();
})();
