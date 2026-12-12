const OP_STATE = 23, OP_STINGER = 24, OP_MACRO = 18;
const STATE_CHANGED = 13, LAYER_CHANGED = 11;

/** Command capabilities from gosx_audio_capabilities, mirrored from kernel/cmd. */
export const CapabilityChords = 1;
export const CapabilitySpatial = 1 << 17;
export const CapabilityLiveIdentity = 1 << 20;
export const CapabilityLiveGroups = 1 << 22;

// Opcode conformance table shared with Go's Command.Validate: routing
// (global commands ride track 255), reserved numbers that stay reserved on
// the wire, and which opcodes may carry a Pad payload word. Pattern-edit
// commands may carry Pad=1 (apply now) instead of a payload.
const GLOBAL_OPS = new Set([1, 2, 3, 4, 10, 15, 16, 17, 18, 19, 20, 21, 23, 27, 28, 31]);
const RESERVED_OPS = new Set([14, 29, 30]);
const PATTERN_EDIT_OPS = new Set([6, 7, 8, 22]);
const PAD_PAYLOAD_OPS = new Set([25, 26, 27, 28, 33]);

/** Negotiated capability bits an opcode needs, or 0 when every kernel takes it. */
export function requiredCapabilities(c) {
  if (c.Op === 22) return CapabilityChords;
  if (c.Op >= 26 && c.Op <= 28) return CapabilitySpatial;
  if (c.Op === 32 || c.Op === 33) return CapabilityLiveGroups;
  if ((c.Op === 12 || c.Op === 13) && (c.Arg1 ?? 0) === 1) return CapabilityLiveIdentity;
  return 0;
}
const uint = (n, max, label) => {
  if (!Number.isInteger(n) || n < 0 || n > max) throw new RangeError(`Invalid ${label}`);
  return n;
};
const quantize = (name, phrase) => {
  if (name === '' || name === 'now') return 0;
  if (name === 'beat') return 1;
  if (name === 'bar') return 2;
  if (name === '2bars') return 6;
  if (name === '4bars') return 8;
  if (name === 'phrase' && phrase >= 1 && phrase <= 64) return 21;
  throw new RangeError(`Unsupported director quantize ${name}`);
};

/** Encode one fixed, little-endian 24-byte command. Tick uses bigint.
 * Options: tracks (default 16) bounds routing; capabilities (default 0)
 * gates chord, spatial, live-identity and live-group commands. */
export function encodeCommand(c, options = {}) {
  const tracks = options.tracks ?? 16, capabilities = options.capabilities ?? 0;
  uint(c.Op, 34, 'opcode');
  if (c.Op === 0) throw new RangeError('Invalid opcode');
  if (RESERVED_OPS.has(c.Op)) throw new RangeError(c.Op === 14 ? 'Cue command is not implemented' : `Reserved opcode ${c.Op}`);
  uint(tracks, 64, 'track count'); if (!tracks) throw new RangeError('Invalid track count');
  uint(capabilities, 0xffffffff, 'capabilities');
  const required = requiredCapabilities(c);
  if (required & ~capabilities) throw new RangeError(`Command opcode ${c.Op} requires capability ${required}`);
  uint(c.Track, 255, 'track'); uint(c.Index ?? 0, 65535, 'index');
  uint(c.Arg0 ?? 0, 0xffffffff, 'arg0'); uint(c.Arg1 ?? 0, 0xffffffff, 'arg1');
  uint(c.Pad ?? 0, 0xffffffff, 'pad');
  const pad = c.Pad ?? 0;
  if (!PAD_PAYLOAD_OPS.has(c.Op) && pad !== 0 && !(pad === 1 && PATTERN_EDIT_OPS.has(c.Op))) throw new RangeError('Nonzero padding');
  if (GLOBAL_OPS.has(c.Op)) {
    if (c.Track !== 255) throw new RangeError('Global command requires track 255');
  } else if (c.Op === 5) {
    // SetParam routing is registry-scoped (track, global or bus); only the
    // numeric bound can be checked without the parameter table.
    if (c.Track !== 255 && c.Track >= tracks) throw new RangeError('Command track is out of range');
  } else if (c.Track >= tracks) throw new RangeError('Command track is out of range');
  const tick = BigInt(c.Tick ?? 0);
  if (typeof c.Tick === 'number' && !Number.isSafeInteger(c.Tick)) throw new RangeError('Unsafe tick');
  if (tick < 0n || tick > 0x7fffffffffffffffn) throw new RangeError('Invalid tick');
  const bytes = new Uint8Array(24), view = new DataView(bytes.buffer);
  view.setUint8(0, c.Op); view.setUint8(1, c.Track);
  view.setUint16(2, c.Index ?? 0, true);
  view.setUint32(4, c.Arg0 ?? 0, true); view.setUint32(8, c.Arg1 ?? 0, true);
  view.setUint32(12, c.Pad ?? 0, true);
  view.setBigInt64(16, tick, true);
  return bytes;
}

/** Decode a whole message batch without losing 64-bit transport ticks. */
export function decodeMessages(bytes) {
  if (!(bytes instanceof Uint8Array) || bytes.byteLength % 16) throw new RangeError('Partial message record');
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength), messages = [];
  for (let i = 0; i < bytes.byteLength; i += 16) {
    const Kind = view.getUint8(i);
    if (Kind < 1 || Kind > 15) throw new RangeError('Unknown message kind');
    messages.push({ Kind, Track: view.getUint8(i + 1), A: view.getUint16(i + 2, true), B: view.getUint32(i + 4, true), Tick: view.getBigInt64(i + 8, true) });
  }
  return messages;
}

/** Command adapter for an initialized Cicada AudioWorklet node's MessagePort. */
export const workletSender = port => bytes => port.postMessage({ t: 'c', bytes }, [bytes.buffer]);

export class GameDirector {
  #surface; #send; #state = ''; #layers; #capabilities;
  constructor(surface, send, options = {}) {
    // Own the manifest so callers cannot change names or IDs while playing.
    const s = structuredClone(surface);
    if (s.version !== 1 || ![44100, 48000, 96000].includes(s.sample_rate)) throw new RangeError('Invalid director surface');
    uint(s.tracks, 16, 'track count'); if (!s.tracks) throw new RangeError('Invalid track count');
    uint(s.phrase_bars, 64, 'phrase length'); quantize(s.land, s.phrase_bars);
    for (const [key, limit] of [['macros', 16], ['states', 64], ['stingers', 64], ['transitions', 256], ['setup', 512]]) {
      if (!Array.isArray(s[key]) || s[key].length > limit) throw new RangeError(`Invalid ${key}`);
    }
    const unique = (entries, max) => {
      const names = new Set(), ids = new Set();
      for (const v of entries) {
        if (typeof v.name !== 'string' || !v.name || new TextEncoder().encode(v.name).length > 64 || names.has(v.name)) throw new RangeError('Invalid control name');
        names.add(v.name);
        if (max) { uint(v.id, max - 1, 'control ID'); if (ids.has(v.id)) throw new RangeError('Duplicate control ID'); ids.add(v.id); }
      }
      return names;
    };
    unique(s.macros, 16); const states = unique(s.states, 64); unique(s.stingers);
    for (const v of s.macros) uint(v.smooth_frames, 0xffffffff, 'smoothing frames');
    for (const v of s.states) uint(v.scene, 65535, 'scene');
    for (const v of s.stingers) { uint(v.track, s.tracks - 1, 'stinger track'); uint(v.slot, 15, 'slot'); }
    const pairs = new Set();
    for (const v of s.transitions) {
      const key = `${v.from}/${v.to}`;
      if (!states.has(v.from) || !states.has(v.to) || pairs.has(key)) throw new RangeError('Invalid transition');
      pairs.add(key);
    }
    for (const v of [...s.stingers, ...s.transitions]) { quantize(v.quantize, s.phrase_bars); uint(v.crossfade_frames, 0xffffffff, 'crossfade frames'); }
    const capabilities = options.capabilities ?? s.capabilities ?? 0;
    uint(capabilities, 0xffffffff, 'capabilities');
    for (const c of s.setup) encodeCommand(c, { tracks: s.tracks, capabilities });
    if (typeof send !== 'function') throw new TypeError('Director requires a command sender');
    this.#surface = s; this.#send = send; this.#layers = (1 << s.tracks) - 1; this.#capabilities = capabilities;
  }
  setup() { for (const c of this.#surface.setup) this.#send(encodeCommand(c, { tracks: this.#surface.tracks, capabilities: this.#capabilities })); }
  setState(name, tick = 0n) {
    const s = this.#surface, v = s.states.find(v => v.name === name);
    if (!v) throw new RangeError(`Unknown director state ${name}`);
    const t = s.transitions.find(t => t.from === this.#state && t.to === name);
    const q = quantize(t?.quantize ?? (s.land || 'bar'), s.phrase_bars);
    this.#send(encodeCommand({ Op: OP_STATE, Track: 255, Index: v.id, Arg0: v.scene | q << 16, Arg1: t?.crossfade_frames ?? 0, Tick: tick }, { tracks: s.tracks, capabilities: this.#capabilities }));
  }
  setMacro(name, value, tick = 0n) {
    const v = this.#surface.macros.find(v => v.name === name);
    if (!v) throw new RangeError(`Unknown director macro ${name}`);
    if (!Number.isFinite(value) || value < 0 || value > 1) throw new RangeError('Macro value must be 0 to 1');
    const data = new DataView(new ArrayBuffer(4)); data.setFloat32(0, value, true);
    this.#send(encodeCommand({ Op: OP_MACRO, Track: 255, Index: v.id, Arg0: data.getUint32(0, true), Arg1: v.smooth_frames, Tick: tick }, { tracks: this.#surface.tracks, capabilities: this.#capabilities }));
  }
  triggerStinger(name, tick = 0n) {
    const s = this.#surface, v = s.stingers.find(v => v.name === name);
    if (!v) throw new RangeError(`Unknown director stinger ${name}`);
    this.#send(encodeCommand({ Op: OP_STINGER, Track: v.track, Index: v.slot, Arg0: quantize(v.quantize, s.phrase_bars), Arg1: v.crossfade_frames, Tick: tick }, { tracks: s.tracks, capabilities: this.#capabilities }));
  }
  handle(message) {
    if (message.Kind === STATE_CHANGED) {
      const state = this.#surface.states.find(v => v.id === message.A && v.scene === message.B);
      if (state) this.#state = state.name;
    } else if (message.Kind === LAYER_CHANGED) this.#layers = message.B;
  }
  get state() { return this.#state; }
  get layerMask() { return this.#layers; }
}

/** Track and listener control. Host-side encoding may allocate; Render does not. */
export class SpatialAudio {
  #send; #tracks;
  constructor(send, tracks, capabilities) {
    if (typeof send !== 'function') throw new TypeError('Spatial audio requires a command sender');
    uint(tracks, 16, 'track count');
    if (!tracks) throw new RangeError('Invalid track count');
    uint(capabilities, 0xffffffff, 'capabilities');
    if (!(capabilities & CapabilitySpatial)) throw new RangeError('Unsupported spatial commands');
    this.#send = send; this.#tracks = tracks;
  }
  #vector(Op, Track, Index, x, y, z, tick) {
    const limit = Op === 28 ? 2 * Math.PI : 10000;
    const words = new Uint32Array(3), floats = new Float32Array(words.buffer);
    for (const [i, value] of [x, y, z].entries()) {
      if (!Number.isFinite(value) || Math.abs(value) > limit) throw new RangeError('Spatial coordinate is out of range');
      floats[i] = value;
    }
    this.#send(encodeCommand({ Op, Track, Index, Arg0: words[0], Arg1: words[1], Pad: words[2], Tick: tick }, { tracks: this.#tracks, capabilities: CapabilitySpatial }));
  }
  trackPosition(track, x, y, z, tick = 0n) {
    uint(track, this.#tracks - 1, 'track');
    this.#vector(26, track, 1, x, y, z, tick);
  }
  trackStereo(track, tick = 0n) {
    uint(track, this.#tracks - 1, 'track');
    this.#send(encodeCommand({ Op: 26, Track: track, Tick: tick }, { tracks: this.#tracks, capabilities: CapabilitySpatial }));
  }
  listenerPosition(x, y, z, tick = 0n) { this.#vector(27, 255, 0, x, y, z, tick); }
  listenerRotation(yaw, pitch, roll, tick = 0n) { this.#vector(28, 255, 0, yaw, pitch, roll, tick); }
}
