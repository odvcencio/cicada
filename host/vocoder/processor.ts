// Shared by the offline bounce and the live audio worklet. Each instance has
// independent phases, filters, envelopes, and one fixed WASM scratch block.
type Patch = {
  root: number; chord: number; wave: number; mix: number;
  attack: number; release: number; brightness: number; clarity: number;
};
type DSP = {
  memory: WebAssembly.Memory;
  _initialize(): void;
  configure(...values: number[]): number;
  process(frames: number): void;
};
class Voice {
  dsp: DSP;
  block: Float32Array;
  constructor(module: WebAssembly.Module, rate: number, patch: Patch) {
    this.dsp = new WebAssembly.Instance(module).exports as unknown as DSP;
    this.dsp._initialize();
    const offset = this.configure(patch, rate);
    this.block = new Float32Array(this.dsp.memory.buffer, offset, 4096);
  }
  configure(p: Patch, rate = 0) {
    const ptr = this.dsp.configure(rate, p.root, p.chord, p.wave, p.mix, p.attack, p.release, p.brightness, p.clarity);
    if (!ptr) throw Error("Invalid vocoder settings or sample rate.");
    return ptr;
  }
  run(input: Float32Array, output: Float32Array) {
    this.block.set(input);
    this.dsp.process(input.length);
    for (let i = 0; i < input.length; i++) output[i] = this.block[i];
  }
}
