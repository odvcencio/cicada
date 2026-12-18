class CicadaVoice extends AudioWorkletProcessor {
  voice: Voice;
  // The message port makes a copy on postMessage. Reuse both staging blocks
  // on the render thread and send only while capturing a performance.
  wet = new Float32Array(4096);
  dry = new Float32Array(4096);
  filled = 0;
  remaining = 0;
  closed = false;
  constructor(options: AudioWorkletNodeOptions) {
    super();
    const { module, patch, recordFrames } = options.processorOptions!;
    // Arm a file recording before the first render quantum. Stop at its exact
    // sample count, even if the final block contains zero padding.
    this.remaining = recordFrames;
    this.voice = new Voice(module, sampleRate, patch);
    this.port.onmessage = ({ data }) => {
      if (data.patch) this.voice.configure(data.patch);
      if (data.start) this.remaining = data.start;
      if (data.stop || data.close) this.finish();
      if (data.close) {
        this.closed = true;
        this.port.postMessage({ closed: true });
      }
    };
  }
  flush() {
    if (this.filled) this.port.postMessage({ wet: this.wet, dry: this.dry, count: this.filled });
    this.filled = 0;
  }
  finish() {
    this.flush();
    this.remaining = 0;
    this.port.postMessage({ done: true });
  }
  process(inputs: Float32Array[][], outputs: Float32Array[][]) {
    if (this.closed) return false;
    const input = inputs[0][0], out = outputs[0][0];
    if (!input) return true;
    this.voice.run(input, out);
    for (let i = 0; this.remaining && i < input.length; i++) {
      this.dry[this.filled] = input[i];
      this.wet[this.filled++] = out[i];
      if (this.filled === this.wet.length) this.flush();
      if (--this.remaining === 0) this.finish();
    }
    return true;
  }
}
registerProcessor("cicada-voice", CicadaVoice);
