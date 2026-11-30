(() => {
  'use strict';
  if (window.__cicadaPlacementSelection) return;
  window.__cicadaPlacementSelection = true;

  function showTimeRange(editor, useSection = false) {
    const form = editor.querySelector('form');
    const timeline = editor.closest('[data-placement-navigation]');
    const band = timeline.querySelector('.placement-edit-range');
    const section = form.querySelector('[data-time-section]')?.selectedOptions[0];
    if (useSection && section?.dataset.timeFirst) {
      form.elements.bar.value = section.dataset.timeFirst;
      form.elements.bars.value = section.dataset.timeBars;
    }
    const first = form.elements.bar.valueAsNumber - 1;
    const length = form.elements.bars.valueAsNumber;
    const bars = Number(timeline.dataset.placementBars);
    band.hidden = !editor.open || !Number.isInteger(first) || !Number.isInteger(length) || first < 0 || first >= bars || length < 1;
    if (!band.hidden) {
      band.style.left = (100 * first / bars) + '%';
      band.style.width = (100 * Math.min(length, bars - first) / bars) + '%';
    }
  }
  document.addEventListener('change', event => {
    if (event.target.matches?.('[data-time-section]')) showTimeRange(event.target.closest('.timeline-time'), true);
  });
  document.addEventListener('input', event => {
    const input = event.target;
    if (input.form?.id !== 'timeline-time-form' || !['bar', 'bars'].includes(input.name)) return;
    const picker = input.form.querySelector('[data-time-section]');
    if (picker) picker.value = '';
    showTimeRange(input.closest('.timeline-time'));
  });

  const selector = '[data-placement-selection]';
  const pick = '.placement-pick input';
  const clear = '[data-placement-selection-clear]';
  const readSelection = () => new URLSearchParams(location.search).getAll('clipSelection');
  let projected = readSelection().join(',');

  function refresh(group, modeChanged) {
    if (!group) return;
    const timeline = group.closest('[data-placement-navigation]');
    if (modeChanged) {
      for (const link of timeline.querySelectorAll('.placement-select')) link.inert = group.open;
    }
    const count = timeline.querySelectorAll(pick + ':checked').length;
    const countLabel = group.querySelector('[data-placement-selection-count]');
    countLabel.textContent = count === 1 ? '1 clip selected' : `${count} clips selected`;
    countLabel.hidden = false;
    for (const button of group.querySelectorAll('button')) button.disabled = count === 0;
    group.querySelector(clear).hidden = false;
  }

  document.addEventListener('toggle', event => {
    if (event.target.matches?.(selector)) refresh(event.target, true);
    if (event.target.matches?.('.timeline-time')) showTimeRange(event.target);
  }, true);
  document.addEventListener('change', event => {
    if (event.target.matches?.(pick)) {
      refresh(event.target.closest('[data-placement-navigation]').querySelector(selector), false);
    }
  });
  document.addEventListener('click', event => {
    const button = event.target.closest?.(clear);
    if (!button) return;
    const group = button.closest(selector);
    for (const input of group.closest('[data-placement-navigation]').querySelectorAll(pick + ':checked')) input.checked = false;
    const locationWithSelection = new URL(location.href);
    locationWithSelection.searchParams.delete('clipSelection');
    history.replaceState(history.state, '', locationWithSelection);
    projected = '';
    refresh(group, false);
  });
  // The DOM patch preserves inputs the musician touched. A changed selection
  // in the action's return location explicitly selects the saved placements.
  for (const event of ['cicada:workspace-updated', 'gosx:navigate']) {
    document.addEventListener(event, () => {
      const group = document.querySelector(selector);
      const selection = readSelection();
      const next = selection.join(',');
      if (group && next !== projected) {
        const names = new Set(selection);
        for (const input of group.closest('[data-placement-navigation]').querySelectorAll(pick)) {
          input.checked = names.has(input.closest('[data-placement-block]').dataset.placementBlock);
        }
        group.querySelector('input[name=at]').value = '';
      }
      projected = next;
      refresh(group, true);
      for (const editor of document.querySelectorAll('.timeline-time[open]')) showTimeRange(editor, true);
    });
  }
  refresh(document.querySelector(selector), true);
})();
