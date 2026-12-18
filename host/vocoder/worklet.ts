type PatchEvent = { frame: number; patch: Patch };

function samePatch(a: Patch, b: Patch) {
  return a.root === b.root && a.chord === b.chord && a.wave === b.wave &&
    a.mix === b.mix && a.attack === b.attack && a.release === b.release &&
    a.brightness === b.brightness && a.clarity === b.clarity;
}

class CicadaVoice extends AudioWorkletProcessor {
  voice: Voice;
  patch: Patch;
  rawPatch: Patch;
  bypass: boolean;
  controlsDirty = false;
  events: PatchEvent[];
  eventIndex = 0;
  announceFirst = false;
  position = 0;
  sourceFrames: number;
  // The message port makes a copy on postMessage. Reuse both staging blocks
  // on the render thread and send only while capturing a performance.
  wet = new Float32Array(4096);
  dry = new Float32Array(4096);
  filled = 0;
  remaining = 0;
  captured = 0;
  recordedPatch: Patch | undefined;
  resetCapture = false;
  closed = false;
  constructor(options: AudioWorkletNodeOptions) {
    super();
    const { module, patch, bypass, recordFrames, events } = options.processorOptions!;
    this.sourceFrames = options.processorOptions!.sourceFrames ?? Infinity;
    this.events = events || [];
    this.rawPatch = this.events.length ? this.events[0].patch : patch;
    this.bypass = !!bypass;
    this.patch = this.bypass && this.rawPatch.mix ? { ...this.rawPatch, mix: 0 } : this.rawPatch;
    this.eventIndex = this.events.length ? 1 : 0;
    this.announceFirst = this.events.length > 0;
    // Arm a file recording before the first render quantum. Stop at its exact
    // sample count, even if the final block contains zero padding.
    this.remaining = recordFrames || 0;
    this.resetCapture = this.remaining > 0;
    this.voice = new Voice(module, sampleRate, this.patch);
    this.port.onmessage = ({ data }) => {
      if (this.closed) return;
      if (data.patch || typeof data.bypass === "boolean") {
        this.setControls(data.patch || this.rawPatch, data.bypass ?? this.bypass);
      }
      if (data.start > 0) {
        this.flush();
        if (data.restart) {
          this.position = 0;
          this.eventIndex = this.events.length ? 1 : 0;
          this.announceFirst = this.events.length > 0;
          if (this.events.length) this.setControls(this.events[0].patch, this.bypass);
        }
        this.remaining = Math.floor(data.start);
        this.captured = 0;
        this.recordedPatch = undefined;
        // Reset at the first input sample, after any changes received before
        // that sample, so the recorded patch initializes the same voice.
        this.resetCapture = true;
      }
      if (data.stop || data.close) this.finish();
      if (data.close) {
        this.closed = true;
        this.port.postMessage({ closed: true });
      }
    };
  }
  setControls(patch: Patch, bypass: boolean) {
    this.rawPatch = patch;
    this.bypass = bypass;
    this.controlsDirty = true;
  }
  applyControls() {
    if (!this.controlsDirty) return;
    this.controlsDirty = false;
    const effective = this.bypass && this.rawPatch.mix ? { ...this.rawPatch, mix: 0 } : this.rawPatch;
    if (samePatch(this.patch, effective)) return;
    this.voice.configure(effective);
    this.patch = effective;
  }
  flush() {
    if (this.filled) this.port.postMessage({ wet: this.wet, dry: this.dry, count: this.filled });
    this.filled = 0;
  }
  finish() {
    this.flush();
    this.remaining = 0;
    this.resetCapture = false;
    this.port.postMessage({ done: true });
  }
  process(inputs: Float32Array[][], outputs: Float32Array[][]) {
    if (this.closed) return false;
    const input = inputs[0]?.[0], out = outputs[0]?.[0];
    if (!input || !out) return true;
    // The final worklet block of a file may contain padding, including
    // when the user starts recording partway through playback.
    const length = Math.min(input.length, out.length, this.sourceFrames - this.position);
    let offset = 0;
    while (offset < length) {
      if (this.announceFirst) {
        this.announceFirst = false;
        this.port.postMessage({ step: 0 });
      }
      // A live patch remains in effect until the next scheduled change.
      while (this.eventIndex < this.events.length && this.events[this.eventIndex].frame <= this.position) {
        const step = this.eventIndex++;
        this.setControls(this.events[step].patch, this.bypass);
        this.port.postMessage({ step });
      }
      this.applyControls();
      const next = this.events[this.eventIndex];
      let count = Math.min(length - offset, this.voice.block.length);
      if (next) count = Math.min(count, next.frame - this.position);
      const recording = this.remaining > 0;
      if (recording) {
        count = Math.min(count, this.remaining, this.dry.length - this.filled);
        if (this.resetCapture) {
          this.voice.configure(this.patch, sampleRate);
          this.resetCapture = false;
        }
        if (!this.recordedPatch || !samePatch(this.recordedPatch, this.patch)) {
          this.port.postMessage({ event: { frame: this.captured, patch: this.patch } });
          this.recordedPatch = this.patch;
        }
      }
      for (let i = 0; i < count; i++) {
        let sample = input[offset + i];
        if (recording) {
          // Match the PCM16 WAV writer. The dry file then contains exactly
          // the samples that entered the voice during this take.
          sample = Math.max(-32768, Math.min(32767, Math.round(sample * 32768))) / 32768;
          this.dry[this.filled + i] = sample;
        }
        this.voice.block[i] = sample;
      }
      this.voice.dsp.process(count);
      for (let i = 0; i < count; i++) {
        const sample = this.voice.block[i];
        out[offset + i] = sample;
        if (recording) this.wet[this.filled + i] = sample;
      }
      offset += count;
      this.position += count;
      if (recording) {
        this.filled += count;
        this.captured += count;
        this.remaining -= count;
        if (this.filled === this.wet.length) this.flush();
        if (!this.remaining) this.finish();
      }
    }
    return true;
  }
}
registerProcessor("cicada-voice", CicadaVoice);
