// The performance clock is always the 48 kHz mix clock. Only the editor
// converts to milliseconds and sixteenths. Playback never rounds to blocks.
type Change = { frame: number; patch: Patch };
type Sequence = { frames: number; events: Change[]; selected: number };
type Pattern = {
  name: string; key: string; bpm: number;
  sound: Omit<Patch, "root" | "chord">;
  notes: [number, number, number][];
};
const schema = "cicada.vocoder.performance.v1";
const rate = 48000, maxChanges = 4096;
const follow = $<HTMLInputElement>("follow");
const stamp = $<HTMLInputElement>("stamp");
const pattern = $<HTMLSelectElement>("pattern");
const tempo = $<HTMLInputElement>("tempo");
const steps = $<HTMLDivElement>("steps");
let score: Sequence = { frames: 0, events: [], selected: -1 };
const past: Sequence[] = [], future: Sequence[] = [];
let takeEvents: Change[] = [];
const playingChanges = () => follow.checked ? score.events : [];
const editorLocked = () => !!node || busy || closing || finishing;
const hasFields = (value: unknown, keys: string[]) => !!value && typeof value === "object" &&
  Object.keys(value).length === keys.length && keys.every(key => Object.hasOwn(value, key));

function parsePerformance(data: any): Sequence {
  if (!hasFields(data, ["schema", "rate", "frames", "events"]) || data.schema !== schema ||
      data.rate !== rate || !Number.isInteger(data.frames) || data.frames < 1 || data.frames > rate * secondsLimit ||
      !Array.isArray(data.events) || !data.events.length || data.events.length > maxChanges) {
    throw Error("Choose a 48 kHz Cicada performance of up to 3 minutes and 4,096 changes.");
  }
  // Validate every event with the same settings gate used by the live DSP.
  // Reuse one WASM instance even for thousands of controller movements.
  const validator = new Voice(wasm, rate, presets[0].Settings);
  const keys = Object.keys(presets[0].Settings);
  let previous = -1;
  for (const event of data.events) {
    if (!hasFields(event, ["frame", "patch"]) || !Number.isInteger(event.frame) ||
        event.frame >= data.frames || event.frame <= previous || previous < 0 && event.frame !== 0) {
      throw Error("Start at frame zero and keep changes in order within the performance.");
    }
    if (!hasFields(event.patch, keys) ||
        !keys.every(k => Number.isInteger(event.patch[k]) && Math.abs(event.patch[k]) < 1000)) {
      throw Error("Each change needs a complete patch with integer settings.");
    }
    validator.configure(event.patch);
    previous = event.frame;
  }
  return { frames: data.frames, events: data.events, selected: 0 };
}

function expand(open: boolean) {
  $("editor").hidden = !open;
  $("toggle").setAttribute("aria-expanded", String(open));
}
$("toggle").onclick = () => expand($("editor").hidden);
function syncEditor() {
  const locked = editorLocked(), n = score.events.length;
  $("counter").textContent = n ? n + (n === 1 ? " step" : " steps") : "Manual";
  follow.disabled = locked || !n;
  $("editTake").disabled = locked || !frames || !takeEvents.length || takeEvents.length > maxChanges;
  $("loadSong").disabled = locked;
  $("saveSong").disabled = locked || !n;
  $("fill").disabled = locked || !pattern.value;
  $("addStep").disabled = locked || n >= maxChanges;
  $("changeStep").disabled = $("clear").disabled = locked || !n;
  $("deleteStep").disabled = locked || score.selected < 1;
  $("undo").disabled = locked || !past.length;
  $("redo").disabled = locked || !future.length;
  stamp.disabled = locked;
  steps.inert = locked;
  $("hint").textContent = !n ? "Choose a four-bar pattern or add your first sound at 0 ms. Recording also captures changes." :
    !follow.checked ? "Manual mode. Turn on Play changes to hear the sequence and include it in your render." :
    "Select a step, edit its sound or time and press Update. Add inserts the current sound at a new time. The first step stays at 0 ms.";
}
follow.onchange = syncEditor;

function showStep(i: number, live = false) {
  const event = score.events[i];
  if (!event) return;
  stamp.value = String(+(event.frame / 48).toFixed(5));
  if (live) {
    steps.querySelector(".now")?.classList.remove("now");
    steps.children[i].classList.add("now");
  } else {
    steps.children[score.selected]?.setAttribute("aria-pressed", "false");
    score.selected = i;
    steps.children[i].setAttribute("aria-pressed", "true");
    syncEditor();
  }
  const button = steps.children[i] as HTMLElement;
  if (button.offsetLeft < steps.scrollLeft || button.offsetLeft + button.offsetWidth > steps.scrollLeft + steps.clientWidth) {
    steps.scrollLeft = Math.max(0, button.offsetLeft - 12);
  }
  patch = { ...event.patch };
  base = Math.min(60, Math.floor(patch.root / 12) * 12);
  update(false);
}
steps.onclick = e => {
  const step = (e.target as Element).closest("button");
  if (step && !editorLocked()) showStep(Number(step.dataset.index));
};
function paintSequence(next: Sequence) {
  score = next;
  const fragment = document.createDocumentFragment();
  score.events.forEach(({frame, patch: p}, i) => {
    const button = document.createElement("button");
    button.dataset.index = String(i);
    button.setAttribute("aria-pressed", "false");
    const label = p.wave === 3 ? "Noise" : noteName(p.root) + ["", " oct", " fifth", "m", " maj", "m7", " maj7"][p.chord];
    button.textContent = p.mix === 0 ? "Dry" : label;
    const offset = document.createElement("small");
    offset.textContent = (frame / rate).toFixed(3) + " s";
    button.append(offset);
    button.title = "Frame " + frame + " · " + waves[p.wave] + " · " + p.mix + "% wet";
    fragment.append(button);
  });
  steps.replaceChildren(fragment);
  expand(true);
  follow.checked = score.events.length > 0;
  bypass = false;
  if (follow.checked) showStep(score.selected);
  else { stamp.value = "0"; update(false); }
  syncEditor();
}
function edit(next: Sequence) {
  past.push(score);
  if (past.length > 32) past.shift();
  future.length = 0;
  paintSequence(next);
}
$("undo").onclick = () => { future.push(score); paintSequence(past.pop()!); };
$("redo").onclick = () => { past.push(score); paintSequence(future.pop()!); };
$("clear").onclick = () => edit({ events: [], frames: 0, selected: -1 });
$("deleteStep").onclick = () => {
  const events = score.events.slice();
  events.splice(score.selected, 1);
  edit({ ...score, events, selected: Math.min(score.selected, events.length - 1) });
};
function writeStep(replace: boolean) {
  const frame = Math.round(stamp.valueAsNumber * 48);
  const length = track?.length ?? (score.frames || rate * secondsLimit);
  if (!Number.isInteger(frame) || frame < 0 || frame >= length) return message("Choose a time inside the audio.");
  if ((!score.events.length || replace && score.selected === 0) && frame !== 0) return message("Keep the first sound at 0 ms.");
  const events = score.events.slice();
  if (replace) events.splice(score.selected, 1);
  if (events.some(e => e.frame === frame)) return message("There is already a sound at this time. Select it and choose Update.");
  const change = { frame, patch: { ...patch } };
  events.push(change);
  events.sort((a, b) => a.frame - b.frame);
  edit({ frames: Math.max(length, score.frames), events, selected: events.indexOf(change) });
  message("Step saved. Play the sequence or render the file to keep your changes.");
}
$("changeStep").onclick = () => writeStep(true);
$("addStep").onclick = () => writeStep(false);

for (const [i, p] of payload.patterns.entries()) pattern.add(new Option(p.name + " · " + p.key, String(i)));
pattern.onchange = () => {
  if (pattern.value) tempo.value = String(payload.patterns[+pattern.value].bpm);
  syncEditor();
};
$("fill").onclick = () => {
  const p = payload.patterns[+pattern.value], bpm = tempo.valueAsNumber;
  if (!tempo.checkValidity() || !Number.isInteger(bpm)) return message("Choose a whole tempo from 40 to 240 BPM.");
  const length = track?.length ?? secondsLimit * rate;
  const events: Change[] = [];
  for (let bar = 0; ; bar += 4) {
    for (const [tick, root, chord] of p.notes) {
      const frame = Math.round((bar * 16 + tick) * rate * 15 / bpm);
      if (frame >= length) {
        edit({ frames: length, events, selected: 0 });
        message(p.name + " · " + bpm + " BPM. " + (track ? "Pattern fitted to your vocal." : "Mic recording restarts the pattern at the first beat."));
        return;
      }
      events.push({ frame, patch: { root, chord, ...p.sound } });
    }
  }
};

$("saveSong").onclick = () => {
  const doc = { schema, rate, frames: score.frames, events: score.events };
  save(new Blob([JSON.stringify(doc)], {type:"application/json"}), "Cicada-performance.json");
  message("Save the dry vocal alongside this JSON to reopen the performance.");
};
$("loadSong").onclick = () => $("json").click();
$("editTake").onclick = () => {
  const audio = new AudioBuffer({ numberOfChannels: 1, length: frames, sampleRate: rate });
  const pcm = audio.getChannelData(0);
  let pos = 0;
  for (const part of takes) {
    pcm.set(part.dry.subarray(0, part.count), pos);
    pos += part.count;
  }
  track = audio;
  trackName = "Recorded take · dry";
  edit({ frames, events: takeEvents, selected: 0 });
  transport();
  draw();
  message("Editing a copy of your dry take. Render file includes the changes. Wet take keeps your original performance.");
};
update();
transport();
