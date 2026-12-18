// Use with make test-vocoder. No real input, sound output or external server.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { pathToFileURL } = require("node:url");
const out = path.resolve("build/vocoder");

function fixture() {
  const rate = 48000;
  const data = Buffer.alloc(44 + 4 * rate);
  data.write("RIFF");
  data.writeUInt32LE(data.length - 8, 4);
  data.write("WAVEfmt ", 8);
  data.writeUInt32LE(16, 16);
  data.writeUInt16LE(1, 20);
  data.writeUInt16LE(1, 22);
  data.writeUInt32LE(rate, 24);
  data.writeUInt32LE(rate * 2, 28);
  data.writeUInt16LE(2, 32);
  data.writeUInt16LE(16, 34);
  data.write("data", 36);
  data.writeUInt32LE(data.length - 44, 40);
  for (let i = 0; i < 2 * rate; i++) {
    const x = i * 2 * Math.PI * 160 / rate;
    data.writeInt16LE(Math.round((Math.sin(x) + Math.sin(x * 4)) * 5200), 44 + 2 * i);
  }
  return data;
}

test("the offline document processes a file, captures a simulated mic and releases it", { timeout: 90000 }, async t => {
  const { chromium } = require(process.env.CICADA_PLAYWRIGHT_MODULE || "playwright");
  const input = fixture(), fake = path.join(out, "test-vowel.wav");
  await fs.writeFile(fake, input);
  const browser = await chromium.launch({executablePath: process.env.CICADA_CHROME_PATH,
    args: ["--mute-audio", "--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream",
           "--use-file-for-fake-audio-capture=" + fake]});
  t.after(() => browser.close());
  const page = await browser.newPage({viewport: {width: 1280, height: 880}});
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", err => errors.push(String(err)));
  page.on("console", m => { if (m.type() === "error") errors.push(m.text().slice(0,180)); });
  page.on("request", r => { if (r.url().startsWith("http")) errors.push(r.url()); });
  await page.addInitScript(() => {
    const media = navigator.mediaDevices;
    const get = media.getUserMedia.bind(media);
    media.getUserMedia = async options => {
      const stream = await get(options);
      (window as any).testTrack = stream.getAudioTracks()[0];
      return stream;
    };
  });
  await page.goto(pathToFileURL(path.join(out, "Cicada-Vocoder.html")).href);
  assert.deepEqual(errors, []);
  const download = async (id: string) => {
    const done = page.waitForEvent("download");
    await page.click("#" + id);
    return fs.readFile(await (await done).path());
  };
  const status = async (s: string) => {
    try { await page.waitForFunction(s => document.querySelector("#signal").textContent === s, s); }
    catch { assert.fail([s, await page.textContent("#signal"), await page.textContent("#message"), ...errors].join(" / ")); }
  };
  await page.setInputFiles("#file", fake);
  await status("READY");
  await page.click("#bypass");
  assert.deepEqual(await download("bounce"), input);
  await page.click("#bypass");
  const wet = await download("bounce");
  assert.equal(wet.length, input.length);
  assert(!wet.equals(input));
  assert(wet.equals(await download("bounce")));
  await page.selectOption("#channels", "2");
  const stereo = await download("bounce");
  assert.equal(stereo.readUInt16LE(22), 2);
  assert.equal(stereo.readUInt32LE(40), (wet.length - 44) * 2);
  for (let n = 44, j = 44; n < wet.length; n += 2, j += 4) {
    assert.equal(stereo.readInt16LE(j), wet.readInt16LE(n));
    assert.equal(stereo.readInt16LE(j + 2), wet.readInt16LE(n));
  }
  await page.selectOption("#channels", "1");
  await page.click("#play");
  await status("PLAY");
  await page.keyboard.press("d");
  assert.equal(await page.textContent("#note"), "E3");
  await page.click("#play");
  await status("READY");
  const patch = await download("savePatch");
  await page.click("text=Whisper");
  assert(await page.isDisabled("#chord"));
  await page.setInputFiles("#json", {name: "patch.json", buffer: patch, mimeType: "application/json"});
  await page.waitForFunction(() => document.querySelector("#note").textContent === "E3");
  assert.equal(await page.evaluate(() => !!(window as any).testTrack), false);
  await page.click("#mic");
  await status("MIC ON");
  await page.click("#record");
  await status("● REC");
  await page.waitForTimeout(450);
  await page.click("text=Robot");
  await page.waitForTimeout(420);
  await page.click("#mic");
  await status("READY");
  await page.waitForFunction(() => (window as any).testTrack.readyState === "ended");
  const dry = await download("dry"), live = await download("wet");
  assert(dry.length > 24000 && dry.length === live.length);
  assert(!live.equals(dry));
  for (const file of [dry, live]) {
    assert.equal(file.readUInt32LE(40), file.length - 44);
    let max = 0;
    for (let i = 44; i < file.length; i += 2) max = Math.max(max, Math.abs(file.readInt16LE(i)));
    assert(max > 256 && max < 32767, "bad signal peak " + max);
  }
  // A mic take can be corrected after the performance, then reproduced
  // exactly from portable JSON and the matching PCM16 dry take.
  await page.click("#editTake");
  const sequence = await download("saveSong");
  const score = JSON.parse(sequence.toString());
  assert.equal(score.events.length, 2);
  assert.equal(score.events[0].frame, 0);
  assert.equal(score.events[1].patch.root, 45);
  assert.equal(score.frames, (live.length - 44) / 2);
  assert(live.equals(await download("bounce")), "recording did not reproduce");
  await page.locator("#steps button").nth(1).click();
  await page.keyboard.press("j");
  await page.click("#changeStep");
  const changed = await download("bounce");
  assert(!live.equals(changed));
  const offset = 44 + score.events[1].frame * 2;
  assert(live.subarray(0, offset).equals(changed.subarray(0, offset)));
  await page.click("#undo");
  assert(live.equals(await download("bounce")));
  await page.click("#redo");
  assert(changed.equals(await download("bounce")));
  await page.click("#clear");
  await page.setInputFiles("#file", {name: "dry.wav", buffer: dry, mimeType: "audio/wav"});
  await page.waitForFunction(() => document.querySelector("#sourceName").textContent === "dry.wav");
  const loadSong = async (buffer: Buffer) => page.setInputFiles("#json", {name: "take.json", buffer, mimeType: "application/json"});
  await loadSong(sequence);
  await page.waitForFunction(() => document.querySelector("#counter").textContent === "2 steps");
  const restored = await download("bounce");
  assert(live.equals(restored), "reloaded take did not reproduce");
  const bad = {...score, events: [score.events[0], score.events[0]]};
  await loadSong(Buffer.from(JSON.stringify(bad)));
  await page.waitForFunction(() => document.querySelector("#message").textContent.includes("in order"));
  assert(sequence.equals(await download("saveSong")), "bad input changed the performance");
  await page.click("#clear");
  // Start performance recording on a non-quantum-aligned file. Without
  // changes during playback this must exactly reproduce an offline bounce.
  const uneven = input.subarray(0, input.length - 66);
  uneven.writeUInt32LE(uneven.length - 8, 4);
  uneven.writeUInt32LE(uneven.length - 44, 40);
  await page.setInputFiles("#file", {name: "uneven.wav", mimeType: "audio/wav", buffer: uneven});
  await page.waitForFunction(() => document.querySelector("#sourceName").textContent === "uneven.wav");
  page.once("dialog", d => d.accept());
  await page.click("#record");
  await status("● REC");
  await status("READY");
  assert(uneven.equals(await download("dry")), "capture shifted the file");
  const pass = await download("wet");
  assert(pass.equals(await download("bounce")), "performance differs from offline render");
  // Put a change inside a 128-frame worklet block and compare the whole file.
  await page.selectOption("#pattern", "0");
  await page.fill("#tempo", "137");
  await page.click("#fill");
  const plan = JSON.parse((await download("saveSong")).toString());
  assert(plan.events.length >= 3 && plan.events[1].frame % 128 !== 0);
  const automated = await download("bounce");
  await page.click("#bypass");
  assert(uneven.equals(await download("bounce")));
  await page.click("#bypass");
  page.once("dialog", d => d.accept());
  await page.click("#record");
  await status("● REC");
  await status("READY");
  assert(automated.equals(await download("wet")), "scheduled live and offline differ");
  await page.click("#editTake");
  assert.deepEqual(JSON.parse((await download("saveSong")).toString()), plan);
  await page.click("#clear");
  await page.click("text=Midnight choir");
  if (await page.isVisible("#example")) {
    await page.click("#example");
    await page.waitForFunction(() => document.querySelector("#sourceName").textContent.includes("Emma"));
    await fs.writeFile(path.join(out, "choir.wav"), await download("bounce"));
    await page.click("text=Glass fifths");
    await fs.writeFile(path.join(out, "fifths.wav"), await download("bounce"));
    await page.click("text=Midnight choir");
  }
  await page.selectOption("#pattern", "5");
  await page.click("#fill");
  await page.locator("#steps button").nth(1).click();
  for (const [width, height] of [[1280, 880], [390, 845]]) {
    await page.setViewportSize({width, height});
    await page.screenshot({path: path.join(out, "vocoder-" + width + ".png"), fullPage: true});
    assert(await page.evaluate(() => document.body.scrollWidth <= innerWidth));
  }
  assert.deepEqual(errors, []);
});

test("all four-bar patterns are ordered, distinct and accepted by the shipped processor", async () => {
  const patterns = JSON.parse(await fs.readFile(path.join(__dirname, "patterns.json"), "utf8"));
  const {instance} = await WebAssembly.instantiate(await fs.readFile(path.join(out, "voice.wasm")));
  const dsp = instance.exports as any;
  dsp._initialize();
  assert.equal(patterns.length, 16);
  assert.equal(new Set(patterns.map(p => p.name)).size, patterns.length);
  assert.equal(new Set(patterns.map(p => JSON.stringify(p.notes))).size, patterns.length);
  for (const {name, notes, sound, bpm} of patterns) {
    assert(Number.isInteger(bpm) && bpm >= 40 && bpm <= 240);
    assert.equal(notes[0][0], 0);
    assert(notes.length * 45 <= 4096, "three minutes at maximum BPM must fit");
    let last = -1;
    for (const [tick, root, chord] of notes) {
      assert(Number.isInteger(tick) && tick > last && tick < 64, name);
      const {wave, mix, attack, release, brightness, clarity} = sound;
      const patch = [root, chord, wave, mix, attack, release, brightness, clarity];
      assert(patch.every(Number.isInteger));
      assert(dsp.configure(last < 0 ? 48000 : 0, ...patch), name);
      last = tick;
    }
  }
});
