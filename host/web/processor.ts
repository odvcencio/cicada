class CicadaKernel extends AudioWorkletProcessor {
  constructor({ processorOptions: o }) {
    super();
    const port = this.port;
    const post = port.postMessage.bind(port);
    // The kernel drains up to engine.MessageCapacity (512) 16-byte messages; a Go test keeps this equal.
    const MESSAGE_BYTES = 512 * 16;
    const invalid = message => { throw new Error(message); };
    // Keep render state in constructor-scoped bindings so process reuses it.
    let capture, active, previous, pending, bankCopy, playing = false, deferred, deferredCount = 0, rate = sampleRate, bank, clock, preciseClock, underruns = 0, timingHistogram = new Uint32Array(256), durationLimit, latency, quantumMs, lastStart = 0, callbacks = 0, view, ready, swap, swapView, faultMessage = { t: 'f', a: 0 }, fadeTotal = rate / 200 | 0, fadeLeft = 0, engineSample = 0, anchorSample = 0, anchorTick = 0, nextBarTick, stallNext = false, memoryPeak = 0, live = 0, liveHeld = 0;
    const instances = [];
    let memoryCount = 0;
    const memoryBytes = () => {
      let total = 0;
      memoryCount = 0;
      for (const memory of instances) if (memory) { memoryCount++; total += memory.buffer.byteLength; }
      if (total > memoryPeak) memoryPeak = total;
      return total;
    };
    // Reuse slots: deleting from a Set can resize its backing store on render.
    const release = target => { if (target) instances[target.s] = null; return null; };
    const create = async image => {
      const bytes = new Uint8Array(image), header = new DataView(image);
      if (bytes.length < 32 || header.getUint32(0) !== 0x43494331) invalid('Invalid CIC1 header');
      const version = header.getUint16(4, true);
      if (version === 14) invalid('Ambiguous image14; recompile');
      if (version < 8 || version > 18) invalid(`Unsupported image ${version}`);
      const instance = await WebAssembly.instantiate(o.m);
      const exports = instance.exports;
      let slot = 0;
      while (instances[slot]) slot++;
      instances[slot] = exports.memory;
      memoryBytes();
      try {
        // TinyGo reactor exports require actual runtime initialization, including
        // the capability query. No image/bank upload occurs before negotiation.
        if (typeof exports._initialize !== 'function') invalid('Missing audio init');
        exports._initialize();
        // Short local aliases reduce downloads without changing the export ABI.
        // These are the original exports, never wrappers around realtime calls.
        const x = {};
        for (const name in exports) x[name.replace('gosx_audio_', '')] = exports[name];
        const query = x.capabilities;
        if (query !== undefined && typeof query !== 'function') invalid('Invalid capability');
        const capability = query ? query() : 0;
        if ((capability & 0xffffff) !== capability) invalid('Invalid capabilities');
        // Required feature bits for image versions 15 through 18. Initialization
        // may allocate these small tables; render callbacks never enter this path.
        for (let index = 0; index <= version - 15; index++) {
          if (!(capability & (1 << 16 + [0, 2, 3, 5][index]))) invalid(`image${version} needs Capability${['UnifiedImage', 'Performance', 'Gestures', 'SharedControls'][index]}`);
        }
        const mem = () => x.memory.buffer;
        const u8 = (p, n) => new Uint8Array(mem(), p, n);
        if (bank) {
          const bankPtr = x.bank_alloc(bank.byteLength);
          if (!bankPtr) invalid('bank');
          const source = new Uint8Array(bank);
          const destination = u8(bankPtr, source.length);
          const chunks = [];
          for (let at = 0; at < source.length; at += 65_536) chunks.push([source.subarray(at, at + 65_536), destination.subarray(at, at + 65_536)]);
          await new Promise(resolve => { bankCopy = [chunks, 0, resolve]; });
          if (x.bank_install(rate) !== 0) invalid('bank');
        }
        const ptr = x.project_alloc(bytes.length);
        if (!ptr) invalid('image');
        u8(ptr, bytes.length).set(bytes);
        if (x.init(rate, 128, 2) !== 0) invalid('rate');
        if (!bank) {
          const bankPtr = x.bank_image_ptr(), bankLen = x.bank_image_len();
          if (!bankPtr || !bankLen) invalid('bank');
          bank = mem().slice(bankPtr, bankPtr + bankLen);
        }
        const max = 128, out = x.out_ptr();
        const commandBuffer = x.cmd_cap() * 24;
        if (!deferred) deferred = new Uint8Array(commandBuffer);
        memoryBytes();
        return {
          x, s: slot, p: capability, b: CICADA_CAPTURE && header.getUint32(12, true),
          d: u8(x.cmd_ptr(), commandBuffer),
          m: u8(x.msg_ptr(), MESSAGE_BYTES),
          l: new Float32Array(mem(), out, max),
          r: new Float32Array(mem(), out + max * 4, max)
        };
      } catch (error) { instances[slot] = null; throw error; }
    };
    // The kernel's meter map places every bar line; the worklet keeps no bar length.
    const toBar = tick => nextBarTick = active.x.next_bar(tick);
    // Shared fixed little-endian tick writer: no temporary view or allocation.
    const putTick = (bytes, at, tick) => {
      for (let j = 0; j < 8; j++) { bytes[at + j] = tick; tick = Math.floor(tick / 256); }
    };
    const flush = () => {
      for (let i = 0; i < deferredCount; i++) commit(active, deferred, i * 24, 24);
      deferredCount = 0;
    };
    // Promote before transport commands so their seek wins over reset anchors.
    const promote = (next, tick = 0) => {
      previous = release(previous);
      previous = tick ? active : release(active);
      pending = null;
      if (CICADA_CAPTURE && capture) capture.engineEpoch++;
      active = next;
      engineSample = anchorSample = live = liveHeld = 0;
      anchorTick = tick;
      toBar(tick);
      if (tick) fadeLeft = fadeTotal;
      flush();
    };
    port.onmessage = ({ data }) => {
      if (CICADA_CAPTURE && data.t === 'capture-init') { if (capture) capture.port.close(); capture = new globalThis.CicadaCapture(data, rate, port); return; }
      if (CICADA_CAPTURE && data.t === 'capture-control') { if (capture) capture.receive(data); return; }
      if (data.t === 'b') return setBuf(data.bytes);
      if (data.t === 'c') return commit(active, data.bytes);
      if (data.t === 'i') {
        if (pending === true) return reject('Image loading', data.r);
        const staged = pending;
        pending = true;
        create(data.i).then(next => {
          release(staged);
          if (playing) pending = next;
          else promote(next);
          post({ t: 't', r: data.r });
        }, error => {
          pending = staged;
          if (!pending) flush();
          reject(String(error), data.r);
        });
      }
      if (typeof CICADA_TEST !== 'undefined' && CICADA_TEST && data.t === 'z') stallNext = true;
      if (data.t === 'p') timingHistogram.fill(0);
      if (data.t === 'q') {
        latency = data.l;
        post({ t: 'q', u: underruns, q: quantumMs, dl: durationLimit, gl: latency + durationLimit, m: memoryBytes(), mp: memoryPeak, n: memoryCount, d: timingHistogram });
      }
    };
    const commit = (target, bytes, start = 0, length = bytes.length) => {
      // Reject the whole batch before writing command memory or changing playback.
      if (!target) return reject('Reload audio');
      if (length % 24 || start + length > bytes.length) return reject();
      let seekTick = null, starts = false, stops = false, committed = 0, queued = 0;
      for (let at = start; at < start + length; at += 24) {
        const op = bytes[at];
        if (op === 3) {
          let bar = 0, tick = 0;
          for (let j = 3; j >= 0; j--) { bar = bar * 256 + bytes[at + 4 + j]; tick = tick * 256 + bytes[at + 8 + j]; }
          seekTick = bar * 3840 + tick;
        }
        if (op === 1) starts = true;
        if (op === 2) stops = true;
      }
      const promotes = pending?.x && (stops || starts && seekTick !== null);
      if (promotes) target = pending;
      if (length > target.d.length) return reject();
      for (let at = start; at < start + length; at += 24) {
        const op = bytes[at];
        if (op === 32 || op === 33) { if (!(target.p & 4194304)) return reject('Unsupported live shared controls'); }
        if (op === 22 && !(target.p & 1)) return reject('Unsupported chord opcode22');
        if (op >= 26 && op <= 28 && !(target.p & 131072)) return reject('spatial');
        if (pending && !promotes && (op === 10 || op === 9)) queued++;
      }
      if (deferredCount + queued > deferred.length / 24) return reject();
      if (promotes) promote(target);
      for (let at = start; at < start + length; at += 24) {
        const op = bytes[at];
        const launch = op === 10 || op === 9;
        const queued = launch && pending;
        const destination = queued ? deferred : target.d;
        const to = (queued ? deferredCount++ : committed++) * 24;
        for (let j = 0; j < 24; j++) destination[to + j] = bytes[at + j];
        if (launch && !queued) putTick(destination, to + 16, nextBarTick);
        // Live monitoring is only tracked for ops committed by a batch that
        // leaves the transport stopped; queued (deferred) ops are tracked
        // when promote() flushes them through commit().
        if (!queued && (stops || !starts && !playing)) {
          if (op === 12) { liveHeld++; live = 16; }
          else if (op === 13) { live = 16; liveHeld = (bytes[at + 2] | bytes[at + 3] << 8) % 65535 && liveHeld ? liveHeld - 1 : 0; }
          else if (op === 5 || op === 25 || op > 31) live = 16;
        }
      }
      if (committed) target.x.cmd_commit(committed);
      if (seekTick !== null) {
        anchorSample = engineSample;
        anchorTick = seekTick;
        toBar(seekTick);
        if (starts) { previous = release(previous); fadeLeft = fadeTotal; }
      }
      if (starts) post({ t: 's', p: playing = true });
      if (stops) { if (CICADA_CAPTURE && capture?.recording) capture.stopping = true; post({ t: 's', p: playing = false }); }
    };
    // Shared helpers keep bundle size below its envelope without allocating on render.
    // postMessage clones the envelope and transfers only its buffer.
    // A returned buffer can have a new identity, so rebind both references.
    const message = { t: 'm', bytes: new ArrayBuffer(MESSAGE_BYTES), n: 0 };
    const transfer = [message.bytes];
    const setBuf = bytes => {
      message.bytes = transfer[0] = bytes;
      view = new Uint8Array(bytes);
      ready = true;
    };
    const setLimit = frames => durationLimit = (quantumMs = frames * 1000 / rate) + (preciseClock ? 0.1 : 1);
    const stepBar = () => pending ? swapAtBoundary() : toBar(nextBarTick);
    const sampleAtTick = tick => anchorSample + active.x.tick_frames(anchorTick, tick);
    const swapAtBoundary = () => {
      if (!pending?.x) return void toBar(nextBarTick);
      const tick = nextBarTick, next = pending;
      // A seek encodes its tick as Arg0*3840 + Arg1; a bar line need not be a multiple of 3840.
      swapView.setUint32(4, tick / 3840, true);
      putTick(swap, 8, tick % 3840);
      next.d.set(swap, 0);
      next.x.cmd_commit(2);
      promote(next, tick);
    };
    const drain = (target, active) => {
      if (!target) return false;
      const count = target.x.msg_drain();
      let fault = false;
      for (let i = 0; i < count; i++) {
        const at = i * 16;
        if (target.m[at] === 7) { fault = true; faultMessage.a = target.m[at + 2] | target.m[at + 3] << 8; }
      }
      if (active && count) {
          // Copy the fixed message page; n bounds the valid records. A sliced
          // typed-array view would allocate inside the render callback.
          view.set(target.m);
          message.n = count * 16;
          ready = false;
          post(message, transfer);
      } else if (fault) {
        post(faultMessage);
      }
      return fault;
    };
    const reject = (e = 'cmd', r) => post({ t: 'x', e, r });
    preciseClock = !!globalThis.performance?.now;
    clock = preciseClock ? performance.now.bind(performance) : Date.now;
    setLimit(128);
    latency = o.l || 0;
    setBuf(message.bytes);
    swap = new Uint8Array(48);
    swap[0] = 3; swap[24] = 1; swap[1] = swap[25] = 255;
    swapView = new DataView(swap.buffer);
    create(o.i).then(next => {
      active = next;
      toBar(0);
      post({ t: 'r', r: o.r, mem: next.x.memory.buffer.byteLength, c: preciseClock, p: next.p });
    }, error => {
      post({ t: 'e', e: String(error) });
    });
    this.process = (inputs, outputs) => {
      const start = clock();
      const gap = lastStart ? start - lastStart : 0;
      lastStart = start;
      callbacks++;
      const measuredPlaying = playing;
      const left = outputs[0][0], right = outputs[0][1];
      setLimit(left.length);
      left.fill(0); right.fill(0);
      const bpm = CICADA_CAPTURE && (active?.b ?? 120000);
      const lead = CICADA_CAPTURE && capture ? capture.process(inputs, left.length, engineSample - anchorSample + Math.ceil(anchorTick * 60000 * rate / (bpm * 960)), bpm, playing, left, right) : 0;
      if (bankCopy) {
        const c = bankCopy, chunk = c[0][c[1]++];
        chunk[1].set(chunk[0]);
        if (c[1] === c[0].length) { bankCopy = null; c[2](); }
      }
      if (playing || active && live) {
        let offset = lead, peak = 0;
        while (offset < left.length) {
          let boundary = 0;
          // A tempo increase can put the kernel's bar line behind the playhead.
          while (playing && engineSample >= (boundary = sampleAtTick(nextBarTick))) stepBar();
          const frames = Math.min(128, left.length - offset, playing && pending ? boundary - engineSample : 128);
          active.x.render(frames);
          if (playing && previous && fadeLeft > 0) previous.x.render(frames);
          for (let i = 0; i < frames; i++) {
            const n = offset + i;
            let l = active.l[i], r = active.r[i];
            if (playing && fadeLeft > 0) {
              const gain = (fadeTotal - fadeLeft + 1) / fadeTotal;
              if (previous) {
                l = previous.l[i] * (1 - gain) + l * gain;
                r = previous.r[i] * (1 - gain) + r * gain;
              } else { l *= gain; r *= gain; }
              if (!--fadeLeft) previous = release(previous);
            }
            if (l || r) peak = 1;
            left[n] = l; right[n] = r;
          }
          offset += frames;
          if (playing) {
            engineSample += frames;
            if (engineSample >= boundary) stepBar();
          }
        }
        if (!playing) live = peak || liveHeld ? 16 : live - 1;
        if (!(callbacks & 7) && ready) {
          if (drain(active, true) || previous && drain(previous, false)) { active = release(active); previous = release(previous); live = liveHeld = 0; post({ t: 's', p: playing = false }); left.fill(0); right.fill(0); }
        }
      }
      if (typeof CICADA_TEST !== 'undefined' && CICADA_TEST && stallNext) {
        stallNext = false;
        const until = Date.now() + 20;
        while (Date.now() < until) {}
      }
      const elapsed = clock() - start;
      const over = elapsed > durationLimit, late = gap > latency + durationLimit;
      if (measuredPlaying) {
        timingHistogram[Math.min(253, Math.max(0, elapsed * 4 | 0))]++;
        if (over) timingHistogram[254]++;
        if (late) timingHistogram[255]++;
      }
      if (over || late) underruns++;
      return true;
    };
  }
}
registerProcessor('cicada', CicadaKernel);
