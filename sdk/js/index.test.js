import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { GameDirector, encodeCommand, decodeMessages, workletSender, SpatialAudio, CapabilitySpatial } from './index.js';
const surface = {
 version: 1, sample_rate: 48000, tracks: 3, land: 'bar', phrase_bars: 8,
 macros: [{ name: 'intensity', id: 0, smooth_frames: 19200 }],
 states: [{ name: 'explore', id: 0, scene: 0 }, { name: 'combat', id: 1, scene: 1 }],
 stingers: [{ name: 'pickup', track: 2, slot: 0, quantize: 'beat', crossfade_frames: 480 }],
 transitions: [{ from: 'explore', to: 'combat', quantize: 'phrase', crossfade_frames: 9600 }], setup: []
};
test('director uses landed states and preserves large absolute ticks', () => {
 const records = [], client = new GameDirector(surface, c => records.push(c));
 client.setState('explore'); assert.equal(client.state, '');
 client.handle({ Kind: 13, A: 0, B: 0 });
 const tick = (1n << 54n) + 3n; client.setState('combat', tick);
 const view = new DataView(records.at(-1).buffer);
 assert.equal(view.getUint32(4, true), 1 | 21 << 16);
 assert.equal(view.getUint32(8, true), 9600); assert.equal(view.getBigInt64(16, true), tick);
 client.setMacro('intensity', 0.75); client.triggerStinger('pickup');
 assert.equal(records.at(-1)[0], 24);
 client.handle({ Kind: 11, B: 5 }); assert.equal(client.layerMask, 5);
 for (const call of [() => client.setState('missing'), () => client.setMacro('intensity', NaN), () => client.setMacro('intensity', 1.1), () => client.triggerStinger('missing'), () => client.setState('combat', -1n)]) assert.throws(call);
});
test('wire codec and worklet transfer', () => {
 const tick = (1n << 55n) + 1n, data = new Uint8Array(16), view = new DataView(data.buffer);
 view.setUint8(0, 14); view.setUint8(1, 2); view.setUint16(2, 3, true); view.setBigInt64(8, tick, true);
 assert.deepEqual(decodeMessages(data), [{ Kind: 14, Track: 2, A: 3, B: 0, Tick: tick }]);
 assert.throws(() => decodeMessages(data.subarray(1)));
 assert.throws(() => encodeCommand({ Op: 23, Track: 255, Tick: Number.MAX_SAFE_INTEGER + 2 }));
 const sent = []; workletSender({ postMessage: (...args) => sent.push(args) })(data);
 assert.deepEqual(sent[0], [{ t: 'c', bytes: data }, [data.buffer]]);
});
test('manifest ownership and invalid mappings', () => {
 const copy = structuredClone(surface), records = [], client = new GameDirector(copy, c => records.push(c));
 copy.states[0].scene = 999; client.setState('explore'); assert.equal(new DataView(records[0].buffer).getUint32(4, true), 2 << 16);
 for (const change of [s => s.states.push(s.states[0]), s => s.stingers[0].track = 4, s => s.transitions[0].from = 'missing', s => s.phrase_bars = 0, s => s.sample_rate = 123]) {
  const bad = structuredClone(surface); change(bad); assert.throws(() => new GameDirector(bad, () => {}));
 }
});

test('spatial commands retain all three coordinates and reject unsupported kernels', () => {
 const records = [], spatial = new SpatialAudio(c => records.push(c), 2, CapabilitySpatial);
 const tick = (1n << 54n) + 7n;
 spatial.trackPosition(1, .125, -.25, .5, tick);
 let view = new DataView(records.at(-1).buffer);
 assert.equal(view.getUint8(0), 26); assert.equal(view.getUint8(1), 1); assert.equal(view.getUint16(2, true), 1);
 assert.equal(view.getFloat32(4, true), .125); assert.equal(view.getFloat32(8, true), -.25); assert.equal(view.getFloat32(12, true), .5);
 assert.equal(view.getBigInt64(16, true), tick);
 spatial.listenerRotation(.25, -.5, .75); view = new DataView(records.at(-1).buffer);
 assert.equal(view.getUint8(0), 28); assert.equal(view.getUint8(1), 255); assert.equal(view.getFloat32(12, true), .75);
 spatial.listenerPosition(1, 2, 3); spatial.trackStereo(0);
 assert.equal(new DataView(records.at(-1).buffer).getUint32(12, true), 0);
 assert.throws(() => new SpatialAudio(() => {}, 2, 0), /Unsupported spatial/);
 for (const call of [() => spatial.trackPosition(2, 0, 0, 0), () => spatial.trackPosition(0, NaN, 0, 0), () => spatial.listenerPosition(0, 10001, 0), () => spatial.listenerRotation(0, 0, 7), () => spatial.trackStereo(0, -1n)]) assert.throws(call);
});

test('shared command fixtures match the Go contract', () => {
 const fixture = JSON.parse(readFileSync(new URL('../../kernel/cmd/testdata/command-fixtures.json', import.meta.url)));
 assert.equal(fixture.version, 1);
 for (const tc of fixture.cases) {
  if (tc.goOnly) continue;
  const command = { ...tc.command, Tick: tc.tick === undefined ? 0n : BigInt(tc.tick) };
  const options = { tracks: fixture.tracks, capabilities: tc.capabilities ?? fixture.capabilities };
  if (tc.accept) {
   const bytes = encodeCommand(command, options);
   assert.equal(bytes.length, 24, tc.name);
   assert.equal(bytes[0], command.Op, tc.name);
  } else {
   assert.throws(() => encodeCommand(command, options), RangeError, tc.name);
  }
 }
});

test('director setup is validated against tracks and capabilities', () => {
 const withSetup = setup => ({ ...structuredClone(surface), setup });
 assert.throws(() => new GameDirector(withSetup([{ Op: 14, Track: 255 }]), () => {}));
 assert.throws(() => new GameDirector(withSetup([{ Op: 29, Track: 255 }]), () => {}));
 assert.throws(() => new GameDirector(withSetup([{ Op: 1, Track: 0 }]), () => {}), /track 255/);
 assert.throws(() => new GameDirector(withSetup([{ Op: 12, Track: 3, Arg0: 45 }]), () => {}));
 assert.throws(() => new GameDirector(withSetup([{ Op: 26, Track: 0, Index: 1 }]), () => {}), /capabilit/);
 const records = [];
 new GameDirector({ ...withSetup([{ Op: 26, Track: 0, Index: 1 }]), capabilities: CapabilitySpatial }, c => records.push(c)).setup();
 assert.equal(records[0][0], 26);
 new GameDirector(withSetup([{ Op: 31, Track: 255, Arg0: 197121 }]), () => {});
 assert.throws(() => encodeCommand({ Op: 32, Track: 0, Index: 7, Arg0: 9 }, { tracks: 3, capabilities: 0 }), /capabilit/);
 assert.equal(encodeCommand({ Op: 34, Track: 0, Index: 7 }, { tracks: 3, capabilities: 0 }).length, 24);
});

test('ticks beyond the safe integer range need bigint', () => {
 assert.equal(encodeCommand({ Op: 1, Track: 255, Tick: 9007199254740993n }).length, 24);
 assert.throws(() => encodeCommand({ Op: 1, Track: 255, Tick: 9007199254740993 }));
 assert.throws(() => encodeCommand({ Op: 1, Track: 255, Tick: 9223372036854775808n }));
});
