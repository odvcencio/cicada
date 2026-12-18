declare const payload: {
  patterns: Pattern[]; binary: string; processor: string; example: string;
  catalog: { presets: { Name: string; Settings: Patch }[]; chords: string[]; waves: string[]; roots: string[] };
};
const { presets, chords, waves, roots } = payload.catalog;
const $ = <T extends HTMLElement = HTMLButtonElement>(id: string) => document.getElementById(id) as T;
const message = (text: string) => { $("message").textContent = text; };
const bytes = (data: string) => Uint8Array.from(atob(data), c => c.charCodeAt(0));
const wasm = new WebAssembly.Module(bytes(payload.binary));
const secondsLimit = 180;
const noteName = (note: number) => roots[note - 24].split(" · ")[0];
const time = (n: number) => Math.floor(n / 60) + ":" + String(Math.floor(n % 60)).padStart(2, "0");
let patch = { ...presets[0].Settings };
let base = 48, bypass = false;
let context: AudioContext;
let gain: GainNode, meter: AnalyserNode;
let track: AudioBuffer | undefined, trackName = "";
let stream: MediaStream | undefined;
let source: AudioBufferSourceNode | MediaStreamAudioSourceNode | undefined;
let node: AudioWorkletNode | undefined;
let busy = false, closing = false, capturing = false, finishing = false, started = 0;
type Chunk = { wet: Float32Array; dry: Float32Array; count: number };
let takes: Chunk[] = [], frames = 0;
const monitorLevel = $<HTMLInputElement>("monitor");
const activePatch = () => ({ ...patch, mix: bypass ? 0 : patch.mix });

function save(data: Blob, name: string) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(data);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 30000);
}

// PCM16 WAV. Write chunks directly, avoiding extra full-length float copies.
function wav(length: number, rate: number) {
  // Studio places stereo WAVs on the timeline. The portable instrument
  // has one signal path, so write identical samples in both channels.
  const channels = +$("channels").value;
  const stride = 2 * channels;
  const buffer = new ArrayBuffer(44 + length * stride);
  const view = new DataView(buffer);
  const tag = (start: number, text: string) => {
    for (let i = 0; i < text.length; i++) view.setUint8(start + i, text.charCodeAt(i));
  };
  tag(0, "RIFF"); tag(8, "WAVEfmt "); tag(36, "data");
  view.setUint32(4, 36 + length * stride, true);
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true); view.setUint16(22, channels, true);
  view.setUint32(24, rate, true); view.setUint32(28, rate * stride, true);
  view.setUint16(32, stride, true); view.setUint16(34, 16, true);
  view.setUint32(40, length * stride, true);
  let offset = 44;
  return {
    write(samples: Float32Array, n: number) {
      for (let i = 0; i < n; i++, offset += stride) {
        const sample = Math.max(-32768, Math.min(32767, Math.round(samples[i] * 32768)));
        view.setInt16(offset, sample, true);
        if (channels === 2) view.setInt16(offset + 2, sample, true);
      }
    },
    download(name: string) { save(new Blob([buffer], { type: "audio/wav" }), name + ".wav"); }
  };
}

$("channels").onchange = () => message($("channels").value === "2" ?
  "Same sound in both channels. Save inside your project, then use Takes → Place a stereo WAV." :
  "One channel for a mono vocal file.");

function take(kind: "wet" | "dry") {
  const file = wav(frames, context.sampleRate);
  for (const chunk of takes) file.write(chunk[kind], chunk.count);
  file.download("Cicada-" + kind);
}
$("wet").onclick = () => take("wet");
$("dry").onclick = () => take("dry");

function transport() {
  syncEditor();
  const locked = busy || closing || finishing;
  const mic = !!stream, playing = !!node && !mic;
  $("mic").disabled = locked || playing;
  $("mic").textContent = mic ? "Stop mic" : "Start mic";
  $("mic").setAttribute("aria-pressed", String(mic));
  $("play").disabled = locked || mic || !track;
  $("play").textContent = playing ? "■ Stop" : "▶ Play";
  $("record").disabled = locked || (!node && !track);
  $("record").textContent = capturing ? "End take" : "Record";
  $("record").setAttribute("aria-pressed", String(capturing));
  $("load").disabled = $("example").disabled = locked || !!node;
  $("dry").disabled = $("wet").disabled = capturing || finishing || frames === 0;
  $("bounce").disabled = locked || !!node || !track;
  $("sourceName").textContent = mic ? "Live microphone" : trackName || "No input";
  $("signal").textContent = capturing ? "● REC" : mic ? "MIC ON" : playing ? "PLAY" : track ? "READY" : "STANDBY";
  if (!node) $("clock").textContent = time(track?.duration ?? 0);
}

function stripe(el: HTMLInputElement) {
  el.style.setProperty("--amount", (100 * (+el.value - +el.min) / (+el.max - +el.min)) + "%");
}
monitorLevel.oninput = () => {
  stripe(monitorLevel);
  if (gain) gain.gain.setTargetAtTime(+monitorLevel.value / 100, context.currentTime, .01);
};
stripe(monitorLevel);

const canvas = document.querySelector("canvas")!;
const graph = canvas.getContext("2d")!;
const bins = new Uint8Array(1024);
const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
let lastDraw = -1000, animation = 0;
function draw(t = 0) {
  if (node) {
    animation = requestAnimationFrame(draw);
    if (t - lastDraw < (reducedMotion.matches ? 250 : 32)) return;
    lastDraw = t;
    meter.getByteFrequencyData(bins);
    $("clock").textContent = time(capturing ? frames / context.sampleRate : context.currentTime - started);
  }
  graph.clearRect(0, 0, 960, 140);
  graph.fillStyle = "#31412033";
  for (let x = 0; x < 960; x += 16) {
    for (let y = 0; y < 140; y += 16) graph.fillRect(x, y, 2, 2);
  }
  graph.fillStyle = "#29381a";
  if (node) {
    for (let x = 0; x < 80; x++) {
      const bin = Math.floor(2 * Math.pow(500, x / 80));
      const h = Math.max(3, Math.round(bins[bin] * .49));
      graph.fillRect(x * 12, 135 - h, 9, h);
    }
  } else if (track) {
    const pcm = track.getChannelData(0);
    for (let x = 0; x < 240; x++) {
      let peak = 0;
      for (let j = 0; j < 128; j++) peak = Math.max(peak, Math.abs(pcm[Math.floor((x + j / 128) * pcm.length / 240)]));
      graph.fillRect(x * 4, 70 - peak * 68, 3, peak * 136 + 2);
    }
  } else {
    // Idle display shows the actual oscillator shape, not an input level.
    for (let x = 0; x < 960; x++) {
      const phase = x % 192 / 192;
      const y = [phase * 2 - 1, phase < .37 ? 1 : -1, phase + (x % 187 / 187) - 1, Math.sin(x * 123.45) * Math.cos(x * 7.8)][patch.wave];
      graph.fillRect(x, 67 - 48 * y, 2, 4);
    }
  }
}

async function audio() {
  if (!context) {
    const ctx = new AudioContext({ latencyHint: "interactive", sampleRate: 48000 });
    // A data URL is loadable even when this document has an opaque file origin.
    const url = "data:text/javascript;charset=utf-8," + encodeURIComponent(payload.processor);
    try {
      await ctx.resume();
      await ctx.audioWorklet.addModule(url);
      gain = ctx.createGain();
      gain.gain.value = +monitorLevel.value / 100;
      meter = ctx.createAnalyser();
      meter.fftSize = 2048;
      meter.connect(gain).connect(ctx.destination);
      context = ctx;
    } catch (error) {
      await ctx.close();
      throw error;
    }
  }
  await context.resume();
}

function releaseMic() {
  stream?.getTracks().forEach(t => t.stop());
  stream = undefined;
}
addEventListener("pagehide", () => { releaseMic(); if (node) end(); });

function cleanup() {
  releaseMic();
  source?.disconnect();
  source = undefined;
  node?.port.close();
  node?.disconnect();
  node = undefined;
  steps.querySelector(".now")?.classList.remove("now");
  if (follow.checked) showStep(score.selected);
  cancelAnimationFrame(animation);
  closing = finishing = capturing = false;
  transport();
  draw();
}

function end() {
  if (!node || closing) return;
  closing = true;
  if (source instanceof AudioBufferSourceNode) {
    source.onended = null;
    source.stop();
  }
  releaseMic();
  node.port.postMessage({ close: true });
  transport();
}

function capture(armed = false) {
  if (capturing) {
    finishing = true;
    node!.port.postMessage({ stop: true });
  } else {
    takes = [];
    takeEvents = [];
    frames = 0;
    capturing = true;
    if (!armed) node!.port.postMessage({ start: secondsLimit * context.sampleRate, restart: !!stream });
    message("Recording dry and wet. Play the keyboard or change the sound.");
  }
  transport();
}

async function start(mic: boolean, record: boolean) {
  await audio();
  if (mic) {
    if (!navigator.mediaDevices?.getUserMedia) throw Error("Microphone access needs a secure browser context.");
    message("Allow microphone access in this browser to begin.");
    stream = await navigator.mediaDevices.getUserMedia({ audio: {
      channelCount: 1, autoGainControl: false, noiseSuppression: false, echoCancellation: false
    } });
    stream.getAudioTracks()[0].onended = end;
    source = context.createMediaStreamSource(stream);
  } else {
    source = context.createBufferSource();
    source.buffer = track!;
    source.onended = end;
  }
  node = new AudioWorkletNode(context, "cicada-voice", {
    channelCount: 1, channelCountMode: "explicit", outputChannelCount: [1],
    processorOptions: {
      module: wasm, patch, bypass, events: playingChanges(),
      sourceFrames: mic ? undefined : track!.length,
      recordFrames: record ? track!.length : 0
    }
  });
  node.onprocessorerror = () => {
    cleanup();
    message("Audio processor stopped. Restart the input to try again.");
  };
  node.port.onmessage = ({ data }) => {
    if (data.step !== undefined) showStep(data.step, true);
    if (data.event && takeEvents.length <= maxChanges) takeEvents.push(data.event);
    if (data.count) {
      frames += data.count;
      takes.push(data);
    }
    if (data.done && capturing) {
      finishing = capturing = false;
      if (takeEvents.length > maxChanges) message("Over 4,096 changes. Both WAVs are available, but this take is too dense to edit.");
      else message(frames ? "Save both WAVs, or stop the input and choose Edit take to correct notes." : "No audio captured.");
      transport();
    }
    if (data.closed) cleanup();
  };
  started = context.currentTime;
  message("Use Record to keep a performance, including changes to the sound.");
  if (record) capture(true);
  source.connect(node).connect(meter);
  if (source instanceof AudioBufferSourceNode) source.start();
  draw();
}

async function perform(fn: () => Promise<void>) {
  if (busy || closing || finishing) return;
  busy = true;
  transport();
  try { await fn(); }
  catch (e) {
    cleanup();
    message(e instanceof Error ? e.message : "Unable to open audio.");
  } finally {
    busy = false;
    transport();
  }
}

$("mic").onclick = () => stream ? end() : perform(() => start(true, false));
$("play").onclick = () => node ? end() : perform(() => start(false, false));
$("record").onclick = () => {
  if (!capturing && frames && !confirm("Replace the last take? Download it first if you want to keep it.")) return;
  if (node) capture();
  else perform(() => start(false, true));
};

// Read our canonical PCM16 exports without a browser conversion. Chromium
// divides positive PCM by 32767, but capture used 32768 for both signs. The
// difference survives the filter bank and breaks sample-exact take replay.
function readTake(bytes: ArrayBuffer): AudioBuffer | undefined {
  if (bytes.byteLength < 44) return;
  const v = new DataView(bytes);
  const channels = v.getUint16(22, true);
  const stride = channels * 2;
  const size = bytes.byteLength - 44;
  if (v.getUint32(0) !== 0x52494646 || v.getUint32(8) !== 0x57415645 ||
      v.getUint32(12) !== 0x666d7420 || v.getUint32(36) !== 0x64617461 ||
      v.getUint32(4, true) !== size + 36 || v.getUint32(40, true) !== size ||
      v.getUint32(16, true) !== 16 || v.getUint16(20, true) !== 1 ||
      v.getUint32(24, true) !== rate || v.getUint16(34, true) !== 16 ||
      (channels !== 1 && channels !== 2) || v.getUint16(32, true) !== stride ||
      v.getUint32(28, true) !== rate * stride || !size || size % stride) return;
  const length = size / stride;
  if (length > secondsLimit * rate) throw Error("Choose up to 3 minutes of audio.");
  const audio = new AudioBuffer({numberOfChannels: 1, length, sampleRate: rate});
  const pcm = audio.getChannelData(0);
  for (let i = 0, offset = 44; i < length; i++, offset += stride) {
    const left = v.getInt16(offset, true);
    pcm[i] = channels === 1 ? left / 32768 : (left + v.getInt16(offset + 2, true)) / 65536;
  }
  return audio;
}

async function openAudio(file: File) {
  if (node) return message("Stop the current input first.");
  if (file.size > 80 * 1024 * 1024) throw Error("Choose a file under 80 MiB.");
  // Loading or dropping a file never needs an active output device.
  const decoder = new OfflineAudioContext(1, 1, 48000);
  const data = await file.arrayBuffer();
  const decoded = readTake(data) ?? await decoder.decodeAudioData(data);
  if (!decoded.length || decoded.duration > secondsLimit) throw Error("Choose up to 3 minutes of audio.");
  const mono = decoded.getChannelData(0);
  for (let c = 1; c < decoded.numberOfChannels; c++) {
    const channel = decoded.getChannelData(c);
    for (let i = 0; i < mono.length; i++) mono[i] += channel[i];
  }
  if (decoded.numberOfChannels > 1) {
    for (let i = 0; i < mono.length; i++) mono[i] /= decoded.numberOfChannels;
    track = decoder.createBuffer(1, mono.length, decoded.sampleRate);
    track.copyToChannel(mono, 0);
  } else track = decoded;
  trackName = file.name;
  message(playingChanges().length ? "Play or render with the current changes. Turn off Play changes for a single sound." :
    "Play to audition. Record captures key changes. Open Performance to write a sequence.");
  draw();
}

$("bounce").onclick = () => perform(async () => {
  const input = track!.getChannelData(0);
  const events = playingChanges();
  const dry = bypass;
  const sound = (i: number) => dry ? { ...events[i].patch, mix: 0 } : events[i].patch;
  const settings = events.length ? sound(0) : activePatch();
  const dsp = new Voice(wasm, track!.sampleRate, settings);
  const file = wav(input.length, track!.sampleRate);
  let index = 1, progress = 0;
  for (let i = 0; i < input.length;) {
    if (i >= progress) {
      message("Rendering " + Math.round(i * 100 / input.length) + "%");
      await new Promise(resolve => setTimeout(resolve, 0));
      progress = i + 131072;
    }
    if (events[index]?.frame === i) dsp.configure(sound(index++));
    const end = Math.min(i + 4096, events[index]?.frame ?? input.length, input.length);
    const block = input.subarray(i, end);
    dsp.run(block, dsp.block);
    file.write(dsp.block, block.length);
    i = end;
  }
  file.download("Cicada-" + (dry ? "bypass" : events.length ? "performance" : "vocoder"));
  message(events.length ? "Rendered the performance with timed changes." : "Rendered the whole file with the settings at the start of export.");
});

$("example").hidden = !payload.example;
$("example").onclick = () => perform(() => openAudio(new File([bytes(payload.example)], "Emma · example.wav")));
$("load").onclick = () => $("file").click();
$("loadPatch").onclick = () => $("json").click();
$("savePatch").onclick = () => {
  save(new Blob([JSON.stringify({ schema: "cicada.vocoder.v1", vocoder: patch }, null, 2)], { type: "application/json" }), "Cicada-patch.json");
};

async function load(file: File) {
  if (!/\.json$/i.test(file.name)) return perform(() => openAudio(file));
  try {
    if (file.size > 1048576) return message("Choose a JSON document no larger than 1 MiB.");
    const data = JSON.parse(await file.text());
    if (data?.schema === schema) {
      if (editorLocked()) return message("Stop the input before loading a performance.");
      try {
        edit(parsePerformance(data));
        message(track && track.length !== score.frames ? "Different audio length. Changes keep their original times and stop with the file." :
          "Performance loaded. Use the matching dry vocal for an exact replay.");
      } catch (e) { message(e instanceof Error ? e.message : "Invalid performance."); }
      return;
    }
    const { vocoder } = data;
    const next = { ...patch };
    if (data.schema !== "cicada.vocoder.v1") throw Error();
    for (const key of Object.keys(next) as (keyof Patch)[]) {
      const n = vocoder[key];
      if (!Number.isInteger(n) || Math.abs(n) > 1000) throw Error();
      next[key] = n;
    }
    new Voice(wasm, 48000, next);
    selectPatch(next);
    message("Patch loaded.");
  } catch { message("Choose a valid Cicada vocoder patch."); }
}
for (const id of ["json", "file"]) {
  const chooser = $<HTMLInputElement>(id);
  chooser.onchange = () => {
    if (chooser.files?.length) load(chooser.files[0]);
    chooser.value = "";
  };
}
document.ondragover = e => { e.preventDefault(); $("drag").style.display = "grid"; };
document.ondragleave = e => { if (!e.relatedTarget) $("drag").style.display = ""; };
document.ondrop = e => {
  e.preventDefault();
  $("drag").style.display = "";
  const f = e.dataTransfer?.files[0];
  if (f) load(f);
};

const faders = [
  ["attack", "Attack", 1, 80, " ms"],
  ["release", "Release", 10, 600, " ms"],
  ["brightness", "Brightness", 0, 100, "%"],
  ["clarity", "Consonants", 0, 100, "%"],
  ["mix", "Wet mix", 0, 100, "%"]
] as const;
for (const [key, label, min, max] of faders) {
  const field = document.createElement("label");
  field.textContent = label;
  const value = document.createElement("b");
  value.id = key + "Value";
  const slider = document.createElement("input");
  slider.id = key;
  slider.type = "range";
  slider.min = String(min);
  slider.max = String(max);
  slider.oninput = () => { patch[key] = +slider.value; update(); };
  field.append(value, slider);
  $("controls").append(field);
}
for (const [key, options] of [["chord", chords], ["wave", waves]] as const) {
  const chooser = $<HTMLSelectElement>(key);
  options.forEach(name => chooser.add(new Option(name)));
  chooser.onchange = () => { patch[key] = chooser.selectedIndex; update(); };
}

const presetButtons = presets.map(p => {
  const button = document.createElement("button");
  button.textContent = p.Name;
  button.onclick = () => selectPatch(p.Settings);
  $("presets").append(button);
  return button;
});
function selectPatch(p: Patch) {
  patch = { ...p };
  base = Math.min(60, Math.floor(p.root / 12) * 12);
  bypass = false;
  update();
}

const letters = "awsedftgyhujkolp";
let whites = 0;
function playRoot(n: number) {
  if (patch.wave === 3 || n < 24 || n > 84) return;
  if (n < base || n > base + 24) base = Math.min(60, Math.floor(n / 12) * 12);
  patch.root = n;
  update();
}
const keys = Array.from({ length: 25 }, (_, i) => {
  const key = document.createElement("button");
  if ([1, 3, 6, 8, 10].includes(i % 12)) {
    key.className = "black";
    key.style.left = (whites / 15 * 100) + "%";
  } else whites++;
  key.textContent = letters[i]?.toUpperCase() || "";
  key.onpointerdown = () => playRoot(base + i);
  key.onpointerenter = e => { if (e.buttons === 1) playRoot(base + i); };
  key.onclick = e => { if (e.detail === 0) playRoot(base + i); };
  $("keys").append(key);
  return key;
});
function transpose(interval: number) {
  if (patch.root + interval < 24 || patch.root + interval > 84 || patch.wave === 3) return;
  base = Math.min(60, Math.max(24, base + interval));
  playRoot(patch.root + interval);
}
$("down").onclick = () => transpose(-12);
$("up").onclick = () => transpose(12);
$("bypass").onclick = () => { bypass = !bypass; update(); };

document.addEventListener("keydown", e => {
  if (e.repeat || e.altKey || e.metaKey || e.ctrlKey || e.target instanceof HTMLSelectElement ||
      e.target instanceof HTMLInputElement && e.target.type === "number") return;
  const char = e.key.toLowerCase();
  if (char === "z" || char === "x") transpose(char === "z" ? -12 : 12);
  else if (char.length === 1 && letters.includes(char)) playRoot(base + letters.indexOf(char));
  else return;
  e.preventDefault();
});

let midi: MIDIAccess | undefined;
$("midi").hidden = !navigator.requestMIDIAccess;
$("midi").onclick = async () => {
  const button = $("midi");
  button.disabled = true;
  try {
    if (midi) {
      midi.onstatechange = null;
      for (const device of midi.inputs.values()) device.onmidimessage = null;
      midi = undefined;
    } else {
      midi = await navigator.requestMIDIAccess();
      const connect = () => {
        for (const device of midi!.inputs.values()) {
          device.onmidimessage = e => {
            const data = e.data;
            if (data && (data[0] & 240) === 144 && data[2]) playRoot(data[1]);
          };
        }
        message(midi!.inputs.size ? "Play MIDI notes from C1 to C6 to set the root." : "Waiting for a MIDI keyboard.");
      };
      midi.onstatechange = connect;
      connect();
    }
    button.setAttribute("aria-pressed", String(!!midi));
  } catch { message("MIDI unavailable. Use the on-screen keys."); }
  finally { button.disabled = false; }
};

function update(send = true) {
  const noise = patch.wave === 3;
  $<HTMLSelectElement>("wave").selectedIndex = patch.wave;
  $<HTMLSelectElement>("chord").selectedIndex = patch.chord;
  $("chord").disabled = noise;
  $("down").disabled = noise || patch.root < 36;
  $("up").disabled = noise || patch.root > 72;
  $("note").textContent = noise ? "—" : noteName(patch.root);
  $("display").textContent = bypass ? "BYPASS · DRY" : noise ? "Noise · Unpitched" :
    [noteName(patch.root), chords[patch.chord], waves[patch.wave]].join(" · ");
  $("bypass").setAttribute("aria-pressed", String(bypass));
  keys.forEach((key, i) => {
    key.disabled = noise;
    key.title = noteName(base + i);
    key.setAttribute("aria-label", key.title);
    key.setAttribute("aria-pressed", String(!noise && base + i === patch.root));
  });
  presetButtons.forEach((b, i) => {
    const p = presets[i].Settings;
    b.setAttribute("aria-pressed", String((Object.keys(p) as (keyof Patch)[]).every(k => p[k] === patch[k])));
  });
  for (const [key,,,, unit] of faders) {
    const slider = $<HTMLInputElement>(key);
    slider.value = String(patch[key]);
    $(key + "Value").textContent = slider.value + unit;
    stripe(slider);
  }
  if (send) node?.port.postMessage({ patch, bypass });
  if (!node && !track) draw();
}
