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
    // Reproduce a streamed panel whose recovery controls arrive in a later chunk.
    await page.waitForFunction(() => !!document.querySelector<HTMLElement>("#wb-play")?.onclick);
    await page.evaluate(async () => {
      const panel = document.getElementById("wingbeat")!;
      const next = panel.cloneNode(true) as HTMLElement;
      const recovery = next.querySelector("#wb-recovery")!;
      recovery.remove();
      panel.replaceWith(next);
      await new Promise((resolve) => setTimeout(resolve, 0));
      next.append(recovery);
    });
    await page.waitForFunction(() => !!document.querySelector<HTMLElement>("#wb-hide-recovery")?.onclick);
    assert.deepEqual(errors, []);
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
    // Block publication after a live checkpoint. An interrupted take must
    // survive the failed export and be recoverable from the panel.
    await record.click();
    await page.locator("#wb-play", { hasText: "Play" }).click();
    await page.locator("#wb-status", { hasText: "Saved" }).waitFor();
    await page.locator("#wb-play", { hasText: "Pause" }).click();
    const interrupted = agent().movie;
    assert.ok(interrupted.saved_samples >= interrupted.sample_rate / 2);
    const exportsDir = path.join(cwd, "exports");
    fs.renameSync(exportsDir, exportsDir + ".previous");
    fs.writeFileSync(exportsDir, "occupied");
    await page.locator("#wb-audio").click();
    await page.locator("#wb-sets").waitFor();
    await page.locator("#wb-status", { hasText: "Saved recording available" }).waitFor();
    assert.equal(await page.locator("#wb-sets").inputValue(), interrupted.id);
    assert.equal(agent({ mode: "recoveries" }).recoveries[0].id, interrupted.id);
    fs.unlinkSync(exportsDir);
    fs.renameSync(exportsDir + ".previous", exportsDir);
    await page.locator("#wb-forget").click();
    assert.equal(await page.locator("#wb-forget").textContent(), "Confirm discard");
    if (env.CICADA_WINGBEAT_RECOVERY_UI)
      await page.locator("#wingbeat").screenshot({ path: env.CICADA_WINGBEAT_RECOVERY_UI });
    // The score can stop compiling between the crash and recovery.
    // Keep the real job and export requests, just remove the live preview.
    await page.route("**/api/wingbeat", async (route) => {
      if (route.request().method() === "GET")
        return route.fulfill({ status: 422, json: { error: "score unavailable" } });
      await route.continue();
    });
    await page.locator("#wb-recover-audio").click();
    const wavLink = page.locator("#wb-files a", { hasText: "mix.wav" });
    await wavLink.waitFor();
    await page.unroute("**/api/wingbeat");
    const recovered = agent().movie;
    assert.equal(recovered.recording_id, interrupted.id);
    assert.ok(recovered.audio_only);
    assert.deepEqual(agent({ mode: "recoveries" }).recoveries, []);
    const [wavFile] = await Promise.all([page.waitForEvent("download"), wavLink.click()]);
    const wav = fs.readFileSync(await wavFile.path());
    assert.deepEqual(wav, fs.readFileSync(path.join(cwd, recovered.files[0])));
    assert.equal(wav.length, 44 + 8 * recovered.saved_samples);
    assert.deepEqual(fs.readFileSync(path.join(cwd, "main.cicada")), score);

    // Split the recovered WAV into two aligned parts of an older two-track export.
    // The real Studio write gate, take journal and waveform API handle it.
    const id = "ABCD2345EFGH2345IJKL2345MN";
    const set = path.join(exportsDir, "wingbeat-" + id);
    fs.mkdirSync(set);
    const middle = 44 + Math.floor(recovered.saved_samples / 2) * 8;
    const splitFiles: string[] = [];
    for (const [n, pcm] of [wav.subarray(44, middle), wav.subarray(middle)].entries()) {
      const piece = Buffer.concat([wav.subarray(0, 44), pcm]);
      piece.writeUInt32LE(piece.length - 8, 4);
      piece.writeUInt32LE(pcm.length, 40);
      for (const stem of ["program", "track-01-Keys", "track-02-Room"]) {
        const file = stem + "-00" + (n + 1) + ".wav";
        fs.writeFileSync(path.join(set, file), piece);
        splitFiles.push("exports/wingbeat-" + id + "/" + file);
      }
    }
    await page.locator("#wb-lane-toggle").click();
    const apply = page.locator("#wb-lane-apply");
    const expectPanel = async (el: typeof apply) =>
      el.waitFor({ timeout: 10000 }).catch(async (e) => {
        throw Error((await page.locator("#wb-lane-detail").innerText()) + " " + e);
      });
    await expectPanel(page.locator("#wb-lane-apply:enabled"));
    assert.equal(await page.locator("#wb-lane-group").inputValue(), id);
    assert.match(await page.locator("#wb-lane-rate").innerText(), /2 parts/);
    await apply.click();
    await expectPanel(page.locator("#wb-lane-detail", { hasText: "Placed in arrangement" }));
    const rail = page.locator(".wb-rail").first();
    await rail.locator('canvas[data-ready="true"]').waitFor({ timeout: 10000 });
    const box = await rail.boundingBox();
    await page.mouse.move(box.x + box.width * 0.25, box.y + 15);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width * 0.75, box.y + 15, { steps: 6 });
    await page.mouse.up();
    const a = Number(await page.locator("#wb-lane-from").inputValue()),
      b = Number(await page.locator("#wb-lane-to").inputValue());
    assert.ok(a > 0 && b > a);
    await page.locator("#wb-lane-gain").fill("-3");
    if (env.CICADA_LANES_UI) await page.locator("#wingbeat").screenshot({ path: env.CICADA_LANES_UI });
    await apply.click();
    await expectPanel(page.locator("#wb-lane-detail", { hasText: "Comp saved" }));
    const retained = agent({ mode: "lanes" }).groups.find((g) => g.id === id);
    assert.equal(retained.tracks.length, 2);
    assert.equal(retained.parts, 2);
    assert.equal(retained.frames, recovered.saved_samples);
    for (const lane of retained.tracks) assert.deepEqual(lane.selected[1], { from: a, to: b });
    await page.setViewportSize({ width: 390, height: 844 });
    assert.ok(retained.tracks.some((t) => t.track === "keys-in"));
    assert.equal(await page.locator("#wb-lane-from").inputValue(), String(a));
    assert.equal(await page.locator("#wb-lane-to").inputValue(), String(b));
    assert.equal(await page.locator("#wb-lane-gain").inputValue(), "-3");
    await page.locator("#wb-lane-scope").selectOption("keys-in");
    await page.locator("#wb-lane-gain").fill("-6");
    await apply.click();
    await expectPanel(page.locator("#wb-lane-apply:enabled"));
    await expectPanel(page.locator("#wb-lane-detail", { hasText: "Comp saved" }));
    await rail.locator('canvas[data-ready="true"]').waitFor();
    assert.equal(await page.locator("#wb-lane-scope").inputValue(), "keys-in");
    assert.equal(await page.locator("#wb-lane-gain").inputValue(), "-6");
    const phrases = fs
      .readFileSync(path.join(cwd, "main.cicada"), "utf8")
      .split("\n")
      .filter((line) => line.startsWith("// cicada-vocal-comp "))
      .map((line) => JSON.parse(line.slice("// cicada-vocal-comp ".length)));
    assert.equal(phrases.length, 2);
    for (const phrase of phrases) {
      const seg = phrase.segments[1];
      assert.equal(seg.startTick, a);
      assert.equal(seg.endTick, b);
      assert.equal(seg.gainDB, phrase.track === "keys-in" ? -6 : -3);
    }
    assert.equal(await page.locator(".wb-lane.excluded").count(), 1);
    assert.ok(await page.locator("#wb-lanes").evaluate((el) => el.scrollWidth <= el.clientWidth));
    await apply.scrollIntoViewIfNeeded();
    if (env.CICADA_LANES_PHONE)
      await page.locator("#wingbeat").screenshot({ path: env.CICADA_LANES_PHONE });
    await page.locator("#wb-lane-toggle").click();
    await page.setViewportSize({ width: 1390, height: 900 });

    // The null transport has no physical input. Exercise the UI separately
    // with an eight-channel inventory and inspect the outgoing record request.
    const fixture = agent();
    fixture.input = {
      name: "Studio interface",
      channels: 8,
      offset_ms: 0,
      source_rate: 48000,
      rate: 44100,
    };
    let posted;
    await page.route("**/api/wingbeat", async (route) => {
      if (route.request().method() === "POST") {
        const payload = route.request().postDataJSON();
        if (payload.mode === "recoveries")
          return route.fulfill({ json: { recoveries: [], movie: fixture.movie } });
        posted = payload;
        if (["route", "arm", "disarm", "unroute"].includes(payload.mode)) {
          const routing = fixture.routing;
          assert.equal(payload.revision, routing.revision);
          routing.revision += "x";
          const i = routing.tracks.findIndex((t) => t.track === payload.track);
          if (payload.mode === "route") {
            const [channel, right] = payload.input.split("+").map(Number);
            const track = { track: payload.track, channel, right, gain: payload.input_gain, armed: false };
            if (i < 0) routing.tracks.push(track);
            else routing.tracks[i] = track;
          } else if (payload.mode === "unroute") routing.tracks.splice(i, 1);
          else routing.tracks[i].armed = payload.mode === "arm";
          return route.fulfill({ json: fixture });
        }
        if (payload.mode === "finish_audio") {
          fixture.movie = { ...fixture.movie, id, state: "ready", files: splitFiles };
          fixture.cue.recording = false;
          return route.fulfill({ json: fixture });
        }
        const routed = payload.mode === "multitrack" && !payload.input;
        fixture.movie = {
          ...fixture.movie,
          state: "recording",
          multitrack: posted.mode === "multitrack",
          live: true,
          input: {
            source: routed ? "routed" : posted.input,
            ...(routed
              ? {
                  routes: fixture.routing.tracks.filter((t) => t.armed),
                  track_peaks: [0.45, 0.25],
                  punch: { from: posted.from, to: posted.to },
                }
              : {}),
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
    assert.equal(await source.locator("option[value=mono8]").count(), 1);
    await source.selectOption("mono2");
    await page.locator("#wb-gain").fill("65");
    await page.locator("#wb-separate").check();
    await record.click();
    await page.locator("#wb-meter").waitFor();
    assert.equal(posted.mode, "multitrack");
    assert.equal(posted.input, "mono2");
    assert.equal(await page.locator("#wb-separate").isDisabled(), true);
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
    assert.equal(await page.locator("#wb-separate").isChecked(), false);
    await page.locator("#wb-routes").click();
    const row = (name: string) => page.locator('[data-track="' + name + '"].wb-route-row');
    const add = async (name: string, left: string, right: string) => {
      await page.locator("#wb-route-name").fill(name);
      await page.locator("#wb-route-left").selectOption(left);
      await page.locator("#wb-route-right").selectOption(right);
      await page.locator("#wb-route-gain").fill("65");
      await page.locator("#wb-route-save").click();
      await row(name).waitFor();
      assert.equal(posted.input, left + (right === "0" ? "" : "+" + right));
      assert.equal(posted.input_gain, 0.65);
    };
    await source.selectOption("routed");
    assert.equal(await record.isDisabled(), true);
    await add("Guide", "2", "0");
    await row("Guide").getByRole("button", { name: "Arm Guide", exact: true }).click();
    await row("Guide").getByRole("button", { name: "Disarm Guide", exact: true }).waitFor();
    await row("Guide").getByRole("button", { name: "Edit Guide" }).click();
    assert.equal(await page.locator("#wb-route-name").isEditable(), false);
    await page.locator("#wb-route-left").selectOption("5");
    await page.locator("#wb-route-save").click();
    await row("Guide").getByRole("button", { name: "Arm Guide", exact: true }).waitFor();
    assert.equal(posted.input, "5");
    assert.equal(await record.isDisabled(), true);
    await row("Guide").getByRole("button", { name: "Remove Guide" }).click();
    await row("Guide").waitFor({ state: "detached" });
    await add("Vocal", "6", "0");
    await add("Keys", "8", "3");
    await add("Room", "4", "0");
    for (const name of ["Vocal", "Keys", "Room"]) {
      await row(name)
        .getByRole("button", { name: "Arm " + name, exact: true })
        .click();
      await row(name)
        .getByRole("button", { name: "Disarm " + name })
        .waitFor();
    }
    await row("Room").getByRole("button", { name: "Disarm Room" }).click();
    await row("Room").getByRole("button", { name: "Arm Room", exact: true }).waitFor();
    assert.equal(await source.inputValue(), "routed");
    assert.ok(await page.locator("#wb-routing").evaluate((el) => el.scrollWidth <= el.clientWidth));
    assert.ok(await page.locator("#wb-route-list").evaluate((el) => el.scrollWidth <= el.clientWidth));
    await record.scrollIntoViewIfNeeded();
    if (env.CICADA_WINGBEAT_ROUTES_MOBILE)
      await page.locator("#wingbeat").screenshot({ path: env.CICADA_WINGBEAT_ROUTES_MOBILE });
    await page.setViewportSize({ width: 1390, height: 900 });
    await page.locator("#wb-part-length").selectOption("600");
    await page.locator("#wb-punch-on").check();
    await page.locator("#wb-punch-from").fill("240");
    await page.locator("#wb-punch-to").fill("840");
    const revision = fixture.routing.revision;
    await record.click();
    await row("Keys").locator("meter").waitFor();
    assert.equal(posted.mode, "multitrack");
    assert.equal(posted.input, undefined);
    assert.equal(posted.revision, revision);
    assert.equal(posted.from, 240);
    assert.equal(posted.to, 840);
    assert.match(await page.locator("#wb-device").innerText(), /240–840 ticks/);
    assert.equal(await row("Room").locator("meter").isVisible(), false);
    assert.equal(await row("Vocal").locator(".wb-arm").isDisabled(), true);
    if (env.CICADA_WINGBEAT_ROUTES_UI)
      await page.locator("#wingbeat").screenshot({ path: env.CICADA_WINGBEAT_ROUTES_UI });
    await page.locator("#wb-audio").click();
    const picker = page.locator("#wb-files select");
    await picker.waitFor();
    assert.equal(posted.part_seconds, 600);
    assert.equal(posted.mode, "finish_audio");
    assert.equal(await page.locator("#wb-files a").count(), 3);
    await picker.selectOption({ index: 1 });
    const room = page.locator("#wb-files a").last();
    assert.equal(await room.innerText(), "track-02-Room-002.wav");
    assert.match(await room.getAttribute("href"), /track=5$/);
    assert.deepEqual(errors, []);
  },
);
