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
  await page.click("text=Midnight choir");
  if (await page.isVisible("#example")) {
    await page.click("#example");
    await page.waitForFunction(() => document.querySelector("#sourceName").textContent.includes("Emma"));
    await fs.writeFile(path.join(out, "choir.wav"), await download("bounce"));
    await page.click("text=Glass fifths");
    await fs.writeFile(path.join(out, "fifths.wav"), await download("bounce"));
    await page.click("text=Midnight choir");
  }
  for (const [width, height] of [[1280, 880], [390, 845]]) {
    await page.setViewportSize({width, height});
    await page.screenshot({path: path.join(out, "vocoder-" + width + ".png"), fullPage: true});
    assert(await page.evaluate(() => document.body.scrollWidth <= innerWidth));
  }
  assert.deepEqual(errors, []);
});
