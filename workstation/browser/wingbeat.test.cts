// From the checkout, after building Studio, run
// node --test workstation/browser/wingbeat.test.cts
// CICADA_BIN, CICADA_PLAYWRIGHT_MODULE and CICADA_CHROME_PATH override local defaults.
const assert = require("node:assert/strict");
const { spawn, execFileSync } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { setTimeout: delay } = require("node:timers/promises");

test(
  "Wingbeat records a performance across panel changes and exports the saved score",
  { timeout: 120_000 },
  async (t) => {
    const root = path.resolve(__dirname, "../..");
    const cli = path.resolve(
      process.env.CICADA_BIN ||
        path.join(root, "build", process.platform === "win32" ? "cicada.exe" : "cicada"),
    );
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "cicada-wingbeat-"));
    const cwd = path.join(tmp, "project");
    const env = { ...process.env, CICADA_STATE_DIR: path.join(tmp, "state"), CICADA_TELEMETRY: "off" };
    const run = (args: string[]) => execFileSync(cli, args, { env, cwd, encoding: "utf8", timeout: 15000 });
    const agent = (fields = {}) =>
      JSON.parse(
        run([
          "mcp",
          "--root",
          cwd,
          "--call",
          "studio_sound",
          JSON.stringify({ action: "wingbeat", ...fields }),
        ]),
      ).result;
    let studio, browser;
    t.after(async () => {
      if (browser) await browser.close();
      if (studio?.pid && studio.exitCode === null && studio.signalCode === null) {
        const exit = once(studio, "exit");
        studio.kill();
        await exit;
      }
      fs.rmSync(tmp, { force: true, recursive: true, maxRetries: 4, retryDelay: 300 });
    });
    fs.mkdirSync(cwd);
    const score = fs.readFileSync(path.join(root, "examples/detail/side-street.cicada"));
    fs.writeFileSync(path.join(cwd, "main.cicada"), score);
    fs.writeFileSync(path.join(cwd, "cicada.mod"), 'project test\ncicada 2\nentry "main.cicada"\n');
    studio = spawn(cli, ["studio", "main.cicada", "--audio", "null"], {
      env,
      cwd,
      stdio: ["ignore", "pipe", "inherit"],
    });
    let output = "";
    studio.stdout.on("data", (data) => (output += data));
    for (
      let i = 0;
      i < 200 && !/Cicada Studio: http:\/\/\S+\n/.test(output) && studio.exitCode === null;
      i++
    )
      await delay(100);
    const url = output.match(/Cicada Studio: (http:\/\/\S+)/)?.[1];
    assert.ok(url, "Studio failed to open");
    const { chromium } = require(process.env.CICADA_PLAYWRIGHT_MODULE || "playwright");
    browser = await chromium.launch({
      headless: true,
      executablePath: process.env.CICADA_CHROME_PATH,
      args: ["--mute-audio"],
    });
    const page = await browser.newPage({ viewport: { width: 1390, height: 900 } });
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    await page.goto(url, { waitUntil: "domcontentloaded" });
    await page.goto(new URL("/studio", url).href, { waitUntil: "domcontentloaded" });
    await page.locator('[aria-controls="wingbeat"]').click();
    await page.locator("#wb-frame[src]").waitFor();
    const record = page.locator("#wb-record");
    const source = page.locator("#wb-input");
    assert.equal(await source.inputValue(), "");
    assert.equal(await source.isDisabled(), true);
    await record.click();
    await page.locator("#wb-status", { hasText: "Armed" }).waitFor();
    assert.equal(agent().movie.state, "recording");
    await page.locator("#wb-play").click();
    await page.waitForFunction(
      () => Number(document.querySelector<HTMLElement>("#wb-stage")?.dataset.tick) > 960,
    );
    await page.locator("#wb-time", { hasText: "Live" }).waitFor();
    await page.locator("#wb-status", { hasText: "Recording" }).waitFor();
    await page.locator("#wingbeat [data-gosx-disclosure-close]").first().click();
    const indicator = page.locator('[aria-controls="wingbeat"][data-recording]');
    await indicator.waitFor();
    const before = agent().movie.progress.samples;
    await delay(180);
    assert.ok(agent().movie.progress.samples > before);
    await indicator.click();
    await page.locator("#wb-play", { hasText: "Pause" }).click();
    await page.getByRole("button", { name: "▶ Play", exact: true }).waitFor();
    await page.locator("#wb-preset-B").selectOption("Halo");
    await page.locator("#wb-position").fill("63");
    await page.waitForFunction(
      async () => (await (await fetch("/api/wingbeat")).json()).mix.position === 0.63,
    );
    assert.equal(agent().mix.preset_b, "Halo");
    await page.locator("#wb-full").click();
    await page.waitForFunction(() => document.fullscreenElement?.id === "wb-stage");
    await page.keyboard.press("ArrowRight");
    await page.waitForFunction(
      async () => (await (await fetch("/api/wingbeat")).json()).mix.position === 0.65,
    );
    await page.evaluate(() => document.exitFullscreen());
    await page.locator("#wingbeat:not(.perform)").waitFor();
    agent({ mode: "perform" });
    await page.locator("#wingbeat.perform").waitFor();
    agent({ mode: "open" });
    await page.locator("#wingbeat:not(.perform)").waitFor();
    await page.locator("#wb-play").click();
    await page.locator("#wb-status", { hasText: "Recording" }).waitFor();
    await page.waitForFunction(
      () => (document.querySelector("#wb-notes")?.textContent?.split("·").length ?? 0) >= 4,
    );
    if (env.CICADA_WINGBEAT_SCREENSHOT) {
      await page.locator("#wingbeat").screenshot({ path: env.CICADA_WINGBEAT_SCREENSHOT });
    }
    await record.click();
    await page.locator("#wb-play", { hasText: "Pause" }).click();
    const download = page.locator("#wb-download");
    await download.waitFor({ timeout: 30000 });
    const live = agent();
    assert.equal(live.movie.state, "ready");
    assert.equal(live.movie.live, true);
    assert.ok(live.movie.progress.samples > before);
    assert.equal(
      live.movie.progress.frames,
      Math.ceil((live.movie.progress.samples * 30) / live.movie.sample_rate),
    );
    const [performanceFile] = await Promise.all([page.waitForEvent("download"), download.click()]);
    assert.deepEqual(
      fs.readFileSync(await performanceFile.path()),
      fs.readFileSync(path.join(cwd, live.artifact.path)),
    );
    if (env.CICADA_WINGBEAT_VIDEO) await performanceFile.saveAs(env.CICADA_WINGBEAT_VIDEO);
    await page.locator("#wb-sweep").check();
    await page.locator("#wb-export").click();
    await page.locator("#wb-download", { hasText: "Previous MOV" }).waitFor();
    await page.locator("#wb-download", { hasText: "Download MOV" }).waitFor({ timeout: 80000 });
    const { movie, artifact } = agent();
    assert.equal(artifact.id, movie.id);
    assert.equal(movie.look.to, 1);
    assert.equal(movie.progress.frames, 330);
    assert.equal(movie.progress.samples, 528000);
    const [file] = await Promise.all([page.waitForEvent("download"), download.click()]);
    assert.deepEqual(fs.readFileSync(await file.path()), fs.readFileSync(path.join(cwd, artifact.path)));
    await page.locator("#wb-export").click();
    await page.locator("#wb-export", { hasText: "Cancel" }).click();
    await page.locator("#wb-status", { hasText: "Cancelled" }).waitFor();
    assert.equal(agent().artifact.id, artifact.id);
    await page.locator("#wingbeat [data-gosx-disclosure-close]").first().click();
    const armed = agent({ mode: "record", source_revision: live.source_revision });
    await indicator.waitFor();
    await indicator.click();
    await page.locator("#wb-export", { hasText: "Discard" }).click();
    assert.equal(agent().movie.id, armed.movie.id);
    assert.equal(agent().movie.state, "recording");
    await page.locator("#wb-export", { hasText: "Confirm discard" }).click();
    await indicator.waitFor({ state: "detached" });
    await page.locator("#wb-status", { hasText: "Cancelled" }).waitFor();
    assert.equal(agent().artifact.id, artifact.id);
    assert.deepEqual(fs.readFileSync(path.join(cwd, "main.cicada")), score);
    // The null transport has no physical input. Exercise the UI separately
    // with a two-channel inventory and inspect the outgoing record request.
    const fixture = agent();
    fixture.input = {
      name: "Studio interface",
      channels: 2,
      offset_ms: 0,
      source_rate: 48000,
      rate: 44100,
    };
    let posted;
    await page.route("**/api/wingbeat", async (route) => {
      if (route.request().method() === "POST") {
        posted = route.request().postDataJSON();
        fixture.movie = {
          ...fixture.movie,
          state: "recording",
          live: true,
          input: {
            source: posted.input,
            gain: posted.input_gain,
            timing: "reported",
            advance_frames: 96,
            peak: 0.4,
            dropouts: 0,
          },
        };
        fixture.cue.recording = true;
      }
      await route.fulfill({ json: fixture });
    });
    await page.locator("#wb-input:enabled").waitFor();
    assert.match(await page.locator("#wb-device").textContent(), /48 → 44\.1 kHz/);
    await source.selectOption("mono2");
    await page.locator("#wb-gain").fill("65");
    await record.click();
    await page.locator("#wb-meter").waitFor();
    assert.equal(posted.input, "mono2");
    assert.equal(posted.input_gain, 0.65);
    assert.equal(await source.isDisabled(), true);
    assert.match(await page.locator("#wb-device").textContent(), /Shift -96 samples/);
    if (env.CICADA_WINGBEAT_INPUT_UI)
      await page.locator("#wingbeat").screenshot({ path: env.CICADA_WINGBEAT_INPUT_UI });
    await page.setViewportSize({ width: 390, height: 844 });
    assert.ok(await page.locator("#wb-source").evaluate((el) => el.scrollWidth <= el.clientWidth));
    fixture.movie.state = "cancelled";
    fixture.cue.recording = false;
    await page.locator("#wb-input:enabled").waitFor();
    assert.equal(await source.inputValue(), "");
    assert.equal(await page.locator("#wb-gain").isVisible(), false);
    assert.deepEqual(errors, []);
  },
);
