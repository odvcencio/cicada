// CPU per 128-frame block of a band image playing in the band kernel, in V8.
// usage: node tools/sampler/band_image_cpu.mjs <cicada-band.wasm> <prefix> [seconds]
// <prefix>.image, <prefix>.cmds and <prefix>.pcm come from a score compiled with
// gamescore.BuildBandAssets (the start commands, and the PCM of every asset the
// image needs: id u64, rate u32, frames u32, stereo u32, planar float32).
// It prints the percentiles of the time one gosx_audio_render(128) takes, and
// the same split by the loudest 5% of blocks, as a share of the 2.667 ms the
// block lasts at 48 kHz. Everything the kernel does is in it: sampler voices,
// mixer, reverb and compressor.
import {readFile} from 'node:fs/promises';
import {performance} from 'node:perf_hooks';
const [wasmPath, prefix, secondsArg = '60'] = process.argv.slice(2);
const wasm = await WebAssembly.compile(await readFile(wasmPath));
const {exports: k} = await WebAssembly.instantiate(wasm, {});
if (k._initialize) k._initialize();
const mem = () => new Uint8Array(k.memory.buffer);
const pcm = await readFile(prefix + '.pcm');
const dv = new DataView(pcm.buffer, pcm.byteOffset, pcm.byteLength);
for (let at = 0, n = 0; at < pcm.length; n++) {
  const lo = dv.getUint32(at, true), hi = dv.getUint32(at + 4, true);
  const rate = dv.getUint32(at + 8, true), frames = dv.getUint32(at + 12, true), stereo = dv.getUint32(at + 16, true);
  at += 20;
  const bytes = frames * 4 * (1 + stereo);
  const ptr = k.gosx_audio_pcm_alloc(lo, hi, rate, frames, stereo);
  if (!ptr) throw Error('pcm_alloc refused asset ' + n);
  mem().set(pcm.subarray(at, at + bytes), ptr);
  at += bytes;
}
const image = await readFile(prefix + '.image');
const ip = k.gosx_audio_project_alloc(image.length);
if (!ip) throw Error('project_alloc refused');
mem().set(image, ip);
const initStart = performance.now();
if (k.gosx_audio_init(48000, 128, 2) !== 0) throw Error('init failed');
const initMs = performance.now() - initStart;
const cmds = await readFile(prefix + '.cmds');
mem().set(cmds, k.gosx_audio_cmd_ptr());
k.gosx_audio_cmd_commit(cmds.length / 24);
const blocks = Math.floor(Number(secondsArg) * 48000 / 128);
for (let i = 0; i < 400; i++) k.gosx_audio_render(128); // warm up
const t = new Float64Array(blocks);
const window = Math.floor(10 * 48000 / 128), windows = [];
let peak = 0, windowPeak = 0;
for (let i = 0; i < blocks; i++) {
  const s = performance.now();
  k.gosx_audio_render(128);
  t[i] = (performance.now() - s) * 1000;
  const out = new Float32Array(k.memory.buffer, k.gosx_audio_out_ptr(), 128);
  for (const x of out) windowPeak = Math.max(windowPeak, Math.abs(x));
  if (i % 16 === 0) {
    const n = k.gosx_audio_msg_drain(), mp = k.gosx_audio_msg_ptr();
    const m = new DataView(k.memory.buffer, mp, n * 16);
    for (let j = 0; j < n; j++) { const kind = m.getUint8(j * 16); if (process.env.MSGS || kind === 7) console.log('msg block', i, 'kind', kind, 'track', m.getUint8(j * 16 + 1), 'a', m.getUint16(j * 16 + 2, true), 'b', m.getUint32(j * 16 + 4, true)); }
  }
  if ((i + 1) % window === 0 || i === blocks - 1) {
    const w = Float64Array.from(t.subarray(Math.floor(i / window) * window, i + 1)).sort();
    windows.push({from_s: Math.floor(i / window) * 10, p50_pct: +(w[w.length >> 1] / (128 / 48000 * 1e6) * 100).toFixed(1), p99_pct: +(w[Math.floor(w.length * .99)] / (128 / 48000 * 1e6) * 100).toFixed(1), peak: +windowPeak.toFixed(2)});
    peak = Math.max(peak, windowPeak); windowPeak = 0;
  }
}
if (process.env.WINDOWS) console.log(windows.map(w => JSON.stringify(w)).join('\n'));
const sorted = Float64Array.from(t).sort();
const pct = q => sorted[Math.min(blocks - 1, Math.floor(blocks * q))];
const block = 128 / 48000 * 1e6;
console.log(JSON.stringify({blocks, wasmKiB: Math.round(wasm ? 0 : 0), p50_us: +pct(.5).toFixed(1), p99_us: +pct(.99).toFixed(1), max_us: +sorted[blocks - 1].toFixed(1),
  p50_pct: +(pct(.5) / block * 100).toFixed(2), p99_pct: +(pct(.99) / block * 100).toFixed(2), max_pct: +(sorted[blocks - 1] / block * 100).toFixed(2),
  initMs: +initMs.toFixed(1), memoryMiB: +(k.memory.buffer.byteLength / 1048576).toFixed(1)}));
