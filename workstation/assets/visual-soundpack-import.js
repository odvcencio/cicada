(() => {
  'use strict';
  const form = document.querySelector('#visual-soundpack-import');
  const picker = form.elements.pack;
  const button = form.querySelector('button');
  const status = form.querySelector('[role="status"]');
  const maximum = Number(form.dataset.maxBytes);
  let importing = false;

  picker.addEventListener('change', () => {
    const file = picker.files[0];
    button.disabled = !file || file.size > maximum;
    status.textContent = file?.size > maximum ? `Choose a soundpack up to ${maximum / (1024 * 1024)} MiB.` : '';
  });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (button.disabled || importing) return;
    importing = true;
    button.disabled = true;
    picker.disabled = true;
    status.textContent = 'Verifying the soundpack and its recordings…';
    try {
      const target = new URL(form.action);
      if (form.elements.library?.checked) target.searchParams.set('library', '1');
      const response = await fetch(target, {method: 'POST', body: picker.files[0], headers: {
        'Content-Type': 'application/zip', 'X-CSRF-Token': form.elements.csrf_token.value
      }});
      if (!response.ok) {
        const message = response.headers.get('Content-Type')?.includes('json') ? (await response.json()).error : (await response.text()).trim();
        throw new Error(message || `Import failed (${response.status})`);
      }
      location.assign(form.elements.back.value);
    } catch (error) {
      status.textContent = error.message;
      picker.disabled = false;
      button.disabled = false;
      importing = false;
    }
  });
  button.disabled = !picker.files.length || picker.files[0].size > maximum;
})();
