// Wingbeat drives the native renderer on demand. At most one frame is in
// flight. A slow display drops intermediate frames instead of slipping behind.
type Mix = { preset_a: string; preset_b: string; position: number };
type Cue = { id: number; mode: string; recording: boolean };
type Frame = {
  tick: number;
  bar: number;
  beat: number;
  voices: string[];
  live?: boolean;
  plugins?: number;
};
type RecordedInput = {
  source: string;
  gain: number;
  timing: string;
  advance_frames: number;
  peak: number;
  dropouts: number;
};
type Status = {
  input: {
    name?: string;
    channels: number;
    reason?: string;
    offset_ms: number;
    source_rate?: number;
    rate?: number;
  };
  score: { title: string };
  presets: string[];
  mix: Mix;
  cue: Cue;
  source_revision: string;
  playing: boolean;
  can_record: boolean;
  frame: Frame;
  movie: {
    input?: RecordedInput;
    id: string;
    state: string;
    error?: string;
    live?: boolean;
    sample_rate?: number;
    progress: { frames: number; total: number; samples: number };
  };
  artifact?: { id: string; source_revision: string };
};

// The shell can be reconciled or replaced without a document navigation.
let mounted: HTMLElement | null = null;
function connect() {
  const dialog = document.getElementById("wingbeat");
  if (dialog && dialog !== mounted && dialog.querySelector("#wb-export")) {
    mounted = dialog;
    mountWingbeat(dialog);
  }
}
new MutationObserver(connect).observe(document.documentElement, { childList: true, subtree: true });
connect();
function mountWingbeat(dialog: HTMLElement) {
  const node = <T extends HTMLElement = HTMLElement>(id: string) => dialog.querySelector<T>("#wb-" + id)!;
  const stage = node("stage"),
    image = node<HTMLImageElement>("frame");
  const presetA = node<HTMLSelectElement>("preset-A"),
    presetB = node<HTMLSelectElement>("preset-B");
  const position = node<HTMLInputElement>("position"),
    sweep = node<HTMLInputElement>("sweep");
  const input = node<HTMLSelectElement>("input"),
    gain = node<HTMLInputElement>("gain"),
    meter = node<HTMLMeterElement>("meter");
  const download = node<HTMLAnchorElement>("download"),
    record = node<HTMLButtonElement>("record"),
    render = node<HTMLButtonElement>("export");
  const status = node("status"),
    play = node("play");
  record.disabled = render.disabled = true;
  let recording = false,
    discardID = "",
    discardTimer = 0;
  const reduce = matchMedia("(prefers-reduced-motion: reduce)");
  let active: Status | undefined,
    lastCue = 0,
    playing = false,
    dirty = true;
  let disposed = false,
    fullscreen = false,
    hideTimer = 0,
    imageURL = "";
  let pendingMix: Mix | undefined,
    mixing = false,
    command = false,
    epoch = 0;
  let errorUntil = 0;
  let sleeping: AbortController | undefined;
  const visible = () => !dialog.hidden && !document.hidden;

  async function request<T>(query = "", payload?: object, signal?: AbortSignal): Promise<T> {
    const res = await fetch(
      "/api/wingbeat" + query,
      payload
        ? {
            method: "POST",
            headers: {
              "Content-Type": "application/json",
              "X-CSRF-Token":
                document.querySelector<HTMLInputElement>('#transport-form [name="csrf_token"]')?.value ||
                "",
            },
            body: JSON.stringify(payload),
          }
        : { signal },
    );
    if (!res.ok) {
      const problem = await res.json().catch(() => null);
      throw Error(problem?.error || "Wingbeat is unavailable (" + res.status + ")");
    }
    return res.json();
  }

  function report(reason: unknown) {
    errorUntil = performance.now() + 3500;
    status.textContent = reason instanceof Error ? reason.message : "Wingbeat disconnected";
  }

  function transport() {
    const action = playing ? "pause" : "play";
    document.querySelector<HTMLButtonElement>('#transport-form button[value="' + action + '"]')?.click();
    dirty = true;
  }

  function showPlay(on: boolean) {
    playing = on;
    play.textContent = on ? "Ⅱ  Pause" : "▶  Play";
  }

  function mix(): Mix {
    return { preset_a: presetA.value, preset_b: presetB.value, position: Number(position.value) / 100 };
  }

  function paintSlider() {
    node("amount").textContent = position.value + "%";
    position.setAttribute("aria-valuetext", position.value + "% toward " + presetB.value);
  }

  function indicate(on: boolean) {
    recording = on;
    dialog.toggleAttribute("data-recording", on);
    const trigger = document.querySelector<HTMLButtonElement>('[aria-controls="wingbeat"]');
    trigger?.toggleAttribute("data-recording", on);
    if (on) trigger?.setAttribute("aria-label", "Wingbeat · recording set");
    else trigger?.removeAttribute("aria-label");
  }

  function showInput(doc: Status) {
    const device = doc.input;
    const captured = recording ? doc.movie.input : undefined;
    for (const option of Array.from(input.options)) {
      option.disabled = option.value !== "" && device.channels < (option.value === "mono1" ? 1 : 2);
    }
    if (recording) {
      input.value = captured?.source || "";
      gain.value = String(Math.round((captured?.gain ?? 1) * 100));
    } else if (input.selectedOptions[0]?.disabled) input.value = "";
    input.disabled = recording || command || !device.channels;
    gain.disabled = recording || command;
    node("gain-label").hidden = !input.value;
    node("gain-value").textContent = gain.value + "%";
    meter.hidden = !captured;
    meter.value = captured?.peak || 0;
    const info = node("device");
    let text = device.reason || device.name || "Studio input";
    if (device.source_rate && device.rate && device.source_rate !== device.rate)
      text += " · " + device.source_rate / 1000 + " → " + device.rate / 1000 + " kHz";
    let warn = false;
    if (captured) {
      const parts = [text];
      if (captured.timing === "period") {
        parts.push("Device latency unknown");
        warn = true;
      }
      if (captured.advance_frames) parts.push("Shift " + -captured.advance_frames + " samples");
      if (captured.dropouts) {
        parts.push("Dropouts " + captured.dropouts);
        warn = true;
      }
      if (captured.peak >= 1) {
        parts.push("Input overload");
        warn = true;
      }
      text = parts.join(" · ");
    } else if (input.value) text += " · Dry signal";
    info.classList.toggle("warning", warn);
    info.textContent = info.title = text;
  }

  function movieStatus(doc: Status) {
    const job = doc.movie,
      p = job.progress;
    if (job.state === "recording") {
      if (!p.samples || !job.sample_rate) return "Armed · Press Play to start";
      const seconds = Math.floor(p.samples / job.sample_rate);
      const elapsed = Math.floor(seconds / 60) + ":" + String(seconds % 60).padStart(2, "0");
      return (doc.playing ? "Recording " : "Paused ") + elapsed + " · " + job.sample_rate / 1000 + " kHz";
    }
    if (job.state === "rendering") {
      if (p.total) return "Rendering " + Math.floor((100 * p.frames) / p.total) + "%";
      return job.live ? "Preparing live video…" : "Rendering audio…";
    }
    if (job.error) return job.error;
    return job.state === "cancelled" ? "Cancelled" : "MOV · 720p · 30 fps · Stereo";
  }

  function sync(doc: Status) {
    if (
      !active ||
      active.source_revision !== doc.source_revision ||
      active.frame.tick !== doc.frame.tick ||
      active.playing !== doc.playing ||
      JSON.stringify(active.mix) !== JSON.stringify(doc.mix)
    )
      dirty = true;
    if (active?.movie.state === "recording" && doc.movie.state !== "recording") input.value = "";
    active = doc;
    node("title").textContent = doc.score.title || "Untitled";
    showPlay(doc.playing);
    if (!presetA.options.length) {
      for (const name of doc.presets) {
        presetA.add(new Option(name, name));
        presetB.add(new Option(name, name));
      }
    }
    if (!mixing) {
      presetA.value = doc.mix.preset_a;
      presetB.value = doc.mix.preset_b;
      position.value = String(Math.round(doc.mix.position * 100));
      paintSlider();
    }
    const job = doc.movie,
      p = job.progress;
    const running = job.state === "rendering";
    indicate(job.state === "recording");
    showInput(doc);
    render.textContent = recording
      ? discardID === job.id
        ? "Confirm discard"
        : "Discard"
      : running
        ? "Cancel"
        : "Export video";
    render.disabled = command;
    record.textContent = recording ? "Finish & export" : "Record set";
    record.disabled = command || !doc.can_record || running || (recording && !p.samples);
    record.title = !doc.can_record
      ? "Live capture requires Studio’s native audio transport"
      : recording
        ? "Save the performance as a movie"
        : "Capture playback, including hosted plugins and visual changes";
    sweep.disabled = running || recording;
    download.hidden = !doc.artifact;
    if (doc.artifact) {
      download.href = "/api/wingbeat/movie/" + doc.artifact.id;
      download.textContent =
        doc.artifact.id === job.id && doc.artifact.source_revision === doc.source_revision
          ? "Download MOV"
          : "Previous MOV";
    }
    if (performance.now() >= errorUntil) status.textContent = movieStatus(doc);
  }

  // Coalesce sliders while a write is pending. The last pointer/keyboard value
  // always wins, and stale polling responses cannot reset the control.
  async function adjust() {
    if (!active) return;
    paintSlider();
    pendingMix = mix();
    if (mixing) return;
    mixing = true;
    epoch++;
    try {
      while (pendingMix) {
        const value = pendingMix;
        pendingMix = undefined;
        sync(await request<Status>("", { mode: "mix", ...value }));
      }
    } catch (e) {
      report(e);
    } finally {
      mixing = false;
      epoch++;
    }
  }

  async function exportVideo(live: boolean) {
    if (!active || command) return;
    const job = active.movie;
    // An agent can change the take while the panel is closed. Wait for
    // matching controls and job identity before sending a state change.
    if (recording !== (job.state === "recording")) return;
    if (recording && !live && discardID !== job.id) {
      discardID = job.id;
      render.textContent = "Confirm discard";
      clearTimeout(discardTimer);
      discardTimer = window.setTimeout(() => {
        discardID = "";
        if (recording) render.textContent = "Discard";
      }, 4000);
      return;
    }
    discardID = "";
    clearTimeout(discardTimer);
    command = render.disabled = record.disabled = input.disabled = gain.disabled = true;
    epoch++;
    const payload = live
      ? recording
        ? { mode: "finish", take_id: job.id }
        : {
            mode: "record",
            source_revision: active.source_revision,
            ...(input.value ? { input: input.value, input_gain: Number(gain.value) / 100 } : {}),
          }
      : recording || job.state === "rendering"
        ? { mode: "cancel", take_id: job.id }
        : {
            mode: "export",
            source_revision: active.source_revision,
            ...mix(),
            to: sweep.checked ? 1 : undefined,
          };
    try {
      errorUntil = 0;
      sync(await request<Status>("", payload));
    } catch (e) {
      report(e);
    } finally {
      command = false;
      if (active) sync(active);
      epoch++;
    }
  }

  function reveal() {
    if (!fullscreen) return;
    stage.classList.remove("quiet");
    clearTimeout(hideTimer);
    hideTimer = window.setTimeout(() => stage.classList.add("quiet"), 1500);
  }

  function performanceMode(on: boolean) {
    fullscreen = on;
    dirty = true;
    dialog.classList.toggle("perform", on);
    if (on) {
      node("leave").focus({ preventScroll: true });
      reveal();
    } else {
      if (document.fullscreenElement === stage) void document.exitFullscreen();
      clearTimeout(hideTimer);
      stage.classList.remove("quiet");
      if (visible()) node("full").focus({ preventScroll: true });
    }
  }

  function cue(c: Cue) {
    indicate(c.recording);
    if (c.id <= lastCue) return;
    lastCue = c.id;
    if (c.mode === "close") {
      performanceMode(false);
      if (!dialog.hidden) dialog.querySelector<HTMLButtonElement>("[data-gosx-disclosure-close]")?.click();
      return;
    }
    if (dialog.hidden) document.querySelector<HTMLButtonElement>('[aria-controls="wingbeat"]')?.click();
    performanceMode(c.mode === "perform");
  }

  async function poll() {
    if (disposed || !dialog.isConnected) return;
    const before = epoch;
    try {
      if (visible() && !mixing && !command) {
        const doc = await request<Status>();
        if (before === epoch) {
          sync(doc);
          cue(doc.cue);
        }
      } else if (!document.hidden && dialog.hidden) {
        sleeping = new AbortController();
        cue(
          await request<Cue>(
            "?cue&after=" + lastCue + "&recording=" + recording,
            undefined,
            sleeping.signal,
          ),
        );
      }
    } catch (e) {
      if (visible() && !sleeping?.signal.aborted) report(e);
    } finally {
      sleeping = undefined;
    }
    if (!disposed) window.setTimeout(poll, visible() ? 500 : 300);
  }

  async function draw() {
    if (disposed || !dialog.isConnected) return;
    const start = performance.now();
    if (visible() && active && (dirty || playing)) {
      dirty = false;
      try {
        const res = await fetch("/api/wingbeat/frame" + (fullscreen ? "?hd" : ""));
        if (!res.ok) throw Error("Frame unavailable");
        const f: Frame = JSON.parse(res.headers.get("X-Wingbeat-Frame")!);
        const url = URL.createObjectURL(await res.blob());
        if (disposed) {
          URL.revokeObjectURL(url);
          return;
        }
        const old = imageURL;
        image.src = imageURL = url;
        URL.revokeObjectURL(old);
        stage.dataset.tick = String(f.tick);
        node("notes").textContent = f.voices.join("  ·  ");
        const source = f.live
          ? "Live  ·  " +
            (f.plugins ? f.plugins + (f.plugins === 1 ? " plugin" : " plugins") + "  ·  " : "")
          : "";
        node("time").textContent = source + "Bar " + f.bar + "  ·  Beat " + f.beat;
        showPlay(res.headers.get("X-Wingbeat-Playing") === "true");
      } catch (e) {
        report(e);
      }
    }
    const period = !visible() ? 300 : reduce.matches ? 125 : 1000 / 30;
    if (!disposed) window.setTimeout(draw, Math.max(0, period - (performance.now() - start)));
  }

  function keys(e: KeyboardEvent) {
    if (!visible() || e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === "Escape" && fullscreen) performanceMode(false);
    else if (
      e.code === "Space" &&
      (fullscreen || !(e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement))
    ) {
      if (!e.repeat) transport();
    } else if (fullscreen && (e.key === "ArrowRight" || e.key === "ArrowLeft")) {
      position.value = String(Number(position.value) + (e.key === "ArrowRight" ? 2 : -2));
      void adjust();
    } else return;
    e.preventDefault();
    e.stopImmediatePropagation();
  }

  input.onchange = gain.oninput = () => {
    if (active) showInput(active);
  };
  for (const control of [presetA, presetB, position, sweep, input, gain])
    control.setAttribute("data-studio-view-control", "");
  for (const control of [presetA, presetB, position]) control.addEventListener("input", adjust);
  play.onclick = transport;
  record.onclick = () => void exportVideo(true);
  render.onclick = () => void exportVideo(false);
  node("full").onclick = () => {
    performanceMode(true);
    // Desktop webviews may only offer a borderless in-window performance.
    if (stage.requestFullscreen) void stage.requestFullscreen().catch(() => {});
  };
  node("leave").onclick = () => performanceMode(false);
  stage.onpointermove = reveal;
  stage.onpointerdown = reveal;
  const changed = () => {
    if (!document.fullscreenElement && fullscreen) performanceMode(false);
  };
  document.addEventListener("fullscreenchange", changed);
  window.addEventListener("keydown", keys, true);
  const observer = new MutationObserver((changes) => {
    if (!dialog.isConnected) {
      disposed = true;
      clearTimeout(discardTimer);
      sleeping?.abort();
      observer.disconnect();
      URL.revokeObjectURL(imageURL);
      document.removeEventListener("fullscreenchange", changed);
      window.removeEventListener("keydown", keys, true);
    } else if (!changes.some((change) => change.target === dialog)) return;
    else if (dialog.hidden && fullscreen) performanceMode(false);
    else if (!dialog.hidden) {
      sleeping?.abort();
      dirty = true;
      const before = epoch;
      void request<Status>()
        .then((doc) => {
          if (!disposed && before === epoch) sync(doc);
        })
        .catch(report);
    }
  });
  observer.observe(dialog, { attributes: true, attributeFilter: ["hidden"] });
  observer.observe(document.documentElement, { childList: true, subtree: true });
  void poll();
  void draw();
}
