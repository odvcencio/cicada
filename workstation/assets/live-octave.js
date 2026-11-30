(() => {
  'use strict';
  if (window.__cicadaLiveOctave) return;
  window.__cicadaLiveOctave = true;

  const names = ['C', 'C♯', 'D', 'D♯', 'E', 'F', 'F♯', 'G', 'G♯', 'A', 'A♯', 'B'];
  // Update the same playable keys that Go/WASM reads for typing and pointer
  // events. The input engine keeps each held note's original pitch until release.
  document.addEventListener('change', event => {
    const select = event.target;
    if (!select.matches?.('[data-live-octave]')) return;
    const base = (Number(select.value) + 1) * 12;
    select.closest('#cicada-live').querySelectorAll('[data-live-key]').forEach((key, index) => {
      const pitch = base + index;
      const name = names[pitch % 12] + (Math.floor(pitch / 12) - 1);
      key.dataset.liveNote = pitch;
      key.firstElementChild.textContent = name;
      key.setAttribute('aria-label', `${name}, note ${pitch}, keyboard ${key.dataset.liveKey}`);
    });
  }, true);
})();
