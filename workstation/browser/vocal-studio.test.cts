// Start a disposable score with "cicada studio --audio null" and set
// CICADA_STUDIO_URL to the printed one-use owner URL before running node --test.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');

function vowel() {
  const rate = 24000;
  const b = Buffer.alloc(44 + rate);
  b.write('RIFF');
  b.writeUInt32LE(b.length - 8, 4);
  b.write('WAVEfmt ', 8);
  b.writeUInt32LE(16, 16);
  b.writeUInt16LE(1, 20);
  b.writeUInt16LE(1, 22);
  b.writeUInt32LE(rate, 24);
  b.writeUInt32LE(2 * rate, 28);
  b.writeUInt16LE(2, 32);
  b.writeUInt16LE(16, 34);
  b.write('data', 36);
  b.writeUInt32LE(rate, 40);
  for (let i = 0; i < rate / 2; i++) {
    const phase = 2 * Math.PI * 172 * i / rate;
    b.writeInt16LE(8000 * Math.sin(phase) + 4400 * Math.sin(4 * phase), 44 + i * 2);
  }
  return {name: 'voice.wav', mimeType: 'audio/wav', buffer: b};
}

test('Vocal Studio renders, duplicates and reloads independent vocoder settings', {timeout: 90000}, async t => {
  const base = new URL(process.env.CICADA_STUDIO_URL);
  assert.ok(['localhost', '127.0.0.1', '[::1]'].includes(base.hostname));
  const {chromium} = require(process.env.CICADA_PLAYWRIGHT_MODULE || 'playwright');
  const browser = await chromium.launch({executablePath: process.env.CICADA_CHROME_PATH, args: ['--mute-audio']});
  t.after(() => browser.close());
  const page = await browser.newPage({viewport: {width: 1380, height: 980}});
  const errors: string[] = [];
  page.on('pageerror', e => errors.push(e.message));
  page.setDefaultTimeout(15000);
  if (base.pathname.startsWith('/__local/')) await page.goto(base.href);
  await page.goto(new URL('/studio/vocal-studio', base).href);
  const form = page.locator('.vocal-director');
  const field = (name: string) => form.locator(`[name="${name}"]`);
  const preset = field('vcPreset');
  const exportWav = form.locator('a[download="performance.wav"]');
  const save = async button => {
    const download = page.waitForEvent('download');
    await button.click();
    return fs.readFile(await (await download).path());
  };
  const preview = async () => {
    const pending = page.waitForResponse(r => r.url().endsWith('/media/vocals/v1') && r.request().method() === 'POST');
    await form.getByRole('button', {name: 'Render preview'}).click();
    const response = await pending;
    assert.equal(response.status(), 200);
    await exportWav.waitFor();
    // Read the exact blob offered for playback and download. Chromium can drop
    // the network response body from DevTools once a page consumes the stream.
    const src = await form.locator('audio').getAttribute('src');
    assert.ok(src?.startsWith('blob:'));
    assert.equal(await exportWav.getAttribute('href'), src);
    return save(exportWav);
  };
  await form.locator('[name=vocoderEnabled]:disabled').waitFor();
  await field('takes').setInputFiles(vowel());
  await form.locator('[name=vocoderEnabled]:enabled').waitFor();
  assert.ok(await preset.isDisabled());
  const dry = await preview();
  await field('vocoderEnabled').check();
  assert.ok(await exportWav.isHidden());
  await preset.selectOption({label: 'Robot'});
  assert.equal(await field('vcWave').inputValue(), '1');
  await field('vcRoot').selectOption({index: 36});
  await field('vcRelease').fill('180');
  assert.equal(await preset.inputValue(), '0');
  await field('repeat').click();
  await field('vcMix').fill('47');
  await field('cue').selectOption({index: 0});
  assert.equal(await field('vcMix').inputValue(), '100');
  const wet = await preview();
  const buffer = await save(field('save'));
  const session = JSON.parse(buffer.toString());
  assert.equal(session.cues[0].vocoder.root, 60);
  assert.equal(session.cues[0].vocoder.release, 180);
  assert.equal(session.cues[1].vocoder.mix, 47);
  // Compare only the first cue before the duplicate starts at two seconds.
  assert.ok(dry.length > 144044 && wet.length > 144044, `dry ${dry.length} bytes and wet ${wet.length} bytes`);
  assert.ok(!dry.subarray(44, 144044).equals(wet.subarray(44, 144044)));
  await field('vocoderEnabled').uncheck();
  assert.ok(await field('vcMix').isDisabled());
  await field('takes').setInputFiles([vowel(), {name: 'session.json', mimeType: 'application/json', buffer}]);
  await form.locator('[name=vocoderEnabled]:checked').waitFor();
  assert.equal(await field('vcRelease').inputValue(), '180');
  assert.equal(await preset.inputValue(), '0');
  assert.ok(wet.equals(await preview()));
  if (process.env.CICADA_VOCAL_STUDIO_SCREENSHOT) {
    await page.screenshot({path: process.env.CICADA_VOCAL_STUDIO_SCREENSHOT, fullPage: true});
  }
  await page.setViewportSize({width: 390, height: 844});
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  assert.deepEqual(errors, []);
});
