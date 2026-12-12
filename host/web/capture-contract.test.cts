// Cross-language contract: the real browser capture adapter (capture.js)
// drives the real journal writer (capture-worker.js), and the resulting
// descriptor/PCM must match the committed golden that the Go take importer
// accepts on /api/takes (TestBrowserImportContractCaptureJSGoldenImportsOnDomainRoute).
// Regenerate the golden with CICADA_UPDATE_CAPTURE_GOLDEN=1.
// .cts is CommonJS TypeScript: Node strips types but runs it as CJS, so
// dependencies load through require rather than import.
const { test } = require('node:test') as typeof import('node:test');
const assert = require('node:assert/strict') as typeof import('node:assert/strict');
const fs = require('node:fs') as typeof import('node:fs');
const path = require('node:path') as typeof import('node:path');
const vm = require('node:vm') as typeof import('node:vm');

const { CaptureWriter } = require('./capture-worker.js') as {
  CaptureWriter: new (store: unknown) => {
    append(packet: unknown): Promise<void>;
    finish(gapFrames: number): Promise<{ rawFrames: number; incomplete: boolean }>;
  };
};

const goldenPath = path.join(__dirname, '../../cmd/cicada/testdata/browser-take/capture-js.json');

type Timing = Record<string, unknown> & { Frames: number; GapFrames: number };
type Packet = { t: string; bytes: ArrayBuffer; timing: Timing };

async function captureGolden(): Promise<string> {
  const writes: Packet[] = [];
  const port = {
    postMessage(packet: Packet): void {
      writes.push(structuredClone(packet) as Packet);
    },
  };
  const control = { postMessage(): void {} };
  const context: Record<string, unknown> = {};
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'capture.js'), 'utf8'), context);
  const CicadaCapture = context.CicadaCapture as new (
    data: Record<string, unknown>,
    rate: number,
    control: unknown,
  ) => {
    receive(data: Record<string, unknown>): void;
    process(
      inputs: Float32Array[][],
      frames: number,
      engineFrame: number,
      bpm: number,
      playing: boolean,
    ): number;
  };
  const adapter = new CicadaCapture({ port, channels: 2, epoch: 7 }, 48000, control);

  const blocks: { timing: Timing; rawFrame: number; offset: number; length: number }[] = [];
  const chunks: Uint8Array[] = [];
  let offset = 0;
  const store = {
    metadata: { channels: 2, sampleRate: 48000 },
    async append(
      record: { timing: Timing; rawFrame: number; offset: number; length: number },
      bytes: Uint8Array,
    ): Promise<void> {
      record.offset = offset;
      record.length = bytes.byteLength;
      blocks.push(record as (typeof blocks)[number]);
      chunks.push(Uint8Array.from(bytes));
      offset += bytes.length;
    },
    async finish(): Promise<void> {},
    close(): void {},
  };
  const writer = new CaptureWriter(store);

  const inputs = (left: number, right: number): Float32Array[][] => [
    [new Float32Array(4).fill(left), new Float32Array(4).fill(right)],
  ];
  adapter.receive({ op: 'begin', countInFrames: 2, packetFrames: 4 });
  adapter.process(inputs(0.25, -0.25), 4, 0, 120000, false);
  // A two-frame device gap: no input at all for one short callback.
  adapter.process([], 2, 4, 120000, false);
  adapter.process(inputs(0.5, -0.5), 4, 4, 120000, false);
  adapter.receive({ op: 'stop' });
  adapter.process(inputs(0, 0), 4, 8, 120000, false);

  const packets = writes.filter((w) => w.t === 'pcm');
  const end = writes.find((w) => w.t === 'end') as { gapFrames: number } | undefined;
  assert.equal(packets.length, 2);
  assert.ok(end);
  for (const packet of packets) await writer.append(packet);
  const summary = await writer.finish(end.gapFrames);

  const pcm = Buffer.concat(chunks.map((c) => Buffer.from(c.buffer, c.byteOffset, c.byteLength)));
  const golden = {
    sampleRate: 48000,
    channels: 2,
    rawFrames: summary.rawFrames,
    incomplete: summary.incomplete,
    blocks: blocks.map(({ timing, rawFrame, offset: off, length }) => ({
      timing,
      rawFrame,
      offset: off,
      length,
    })),
    pcm: pcm.toString('base64'),
  };
  return JSON.stringify(golden, null, 2) + '\n';
}

test('capture.js + capture-worker.js output matches the Go importer golden', async () => {
  const actual = await captureGolden();
  if (process.env.CICADA_UPDATE_CAPTURE_GOLDEN === '1') {
    fs.mkdirSync(path.dirname(goldenPath), { recursive: true });
    fs.writeFileSync(goldenPath, actual);
    return;
  }
  assert.equal(actual, fs.readFileSync(goldenPath, 'utf8'));
});
