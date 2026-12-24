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
type TrackRoute = { track: string; channel: number; right?: number; gain: number };
type InputTrack = TrackRoute & { armed: boolean };
type Routing = { revision: string; tracks: InputTrack[]; max_channels: number; error?: string };
type RecordedInput = {
  punch?: { from: number; to: number };
  routes?: TrackRoute[];
  track_peaks?: number[];
  source: string;
  gain: number;
  timing: string;
  advance_frames: number;
  peak: number;
  dropouts: number;
};
type Recovery = {
  id: string;
  created: string;
  samples?: number;
  sample_rate?: number;
  multitrack?: boolean;
  input?: { source: string; routes?: TrackRoute[] };
  torn_tail?: boolean;
  error?: string;
};
type RecoveryStatus = Pick<Status, "movie" | "artifact"> & { recoveries: Recovery[] | null };
type Status = {
  routing: Routing;
  input: {
    name?: string;
    channels: number;
    reason?: string;
    offset_ms: number;
    source_rate?: number;
    rate?: number;
  };
  score: { title: string; tracks?: string[] };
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
    multitrack?: boolean;
    audio_only?: boolean;
    saved_samples?: number;
    recording_id?: string;
    files?: string[];
    sample_rate?: number;
    progress: { frames: number; total: number; samples: number };
  };
  artifact?: { id: string; source_revision: string };
};

// The shell can be reconciled or replaced without a document navigation.
let mounted: HTMLElement | null = null;
function connect() {
  const dialog = document.getElementById("wingbeat");
  // The HTML parser can yield after the export button, before the recovery
  // controls exist. Bind once the final button of the panel has arrived.
  if (dialog && dialog !== mounted && dialog.querySelector("#wb-hide-recovery")) {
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
    separate = node<HTMLInputElement>("separate"),
    audio = node<HTMLButtonElement>("audio"),
    sets = node<HTMLSelectElement>("sets"),
    recovery = node("recovery"),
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

  const routingPanel = node("routing"),
    routesButton = node<HTMLButtonElement>("routes"),
    routeList = node("route-list"),
    routeName = node<HTMLInputElement>("route-name"),
    routeLeft = node<HTMLSelectElement>("route-left"),
    routeRight = node<HTMLSelectElement>("route-right"),
    routeGain = node<HTMLInputElement>("route-gain"),
    routeSave = node<HTMLButtonElement>("route-save"),
    routeClear = node<HTMLButtonElement>("route-clear");
  let routeRevision = "",
    routeSource = "",
    editingTrack = "";
  function openRouting(on: boolean) {
    if (on) openLanes(false);
    routingPanel.hidden = !on;
    routesButton.setAttribute("aria-expanded", String(on));
    dialog.classList.toggle("routing", on);
  }

  function editTrack(track?: InputTrack) {
    editingTrack = track?.track || "";
    routeName.value = editingTrack;
    routeName.readOnly = !!track;
    routeLeft.value = String(track?.channel || 1);
    routeRight.value = String(track?.right || 0);
    routeGain.value = String(Math.round((track?.gain ?? 1) * 100));
    routeSave.textContent = track ? "Save & disarm" : "Add track";
    routeClear.hidden = !track;
    if (track) routeLeft.focus();
  }

  async function routeCommand(mode: string, track: string, fields: object = {}) {
    if (!active || command || recording || active.movie.state === "rendering") return;
    const revision = active.routing.revision;
    command = true;
    epoch++;
    sync(active);
    try {
      const doc = await request<Status>("", { mode, track, revision, ...fields });
      errorUntil = 0;
      if (mode === "route" || (mode === "unroute" && track === editingTrack)) editTrack();
      if (mode === "arm") input.value = "routed";
      sync(doc);
    } catch (e) {
      report(e);
    } finally {
      command = false;
      epoch++;
      if (active) sync(active);
    }
  }

  function trackRow(t: InputTrack) {
    const row = document.createElement("div");
    row.className = "wb-route-row";
    row.dataset.track = t.track;
    const action = (label: string, fn: () => void) => {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = label;
      button.setAttribute("aria-label", label + " " + t.track);
      button.onclick = fn;
      return button;
    };
    const name = document.createElement("strong");
    name.textContent = name.title = t.track;
    const selection = document.createElement("span");
    selection.textContent =
      "In " + t.channel + (t.right ? " + " + t.right : "") + " · " + Math.round(t.gain * 100) + "%";
    const arm = action(
      t.armed ? "Disarm" : "Arm",
      () => void routeCommand(t.armed ? "disarm" : "arm", t.track),
    );
    arm.className = "wb-arm";
    arm.setAttribute("aria-pressed", String(t.armed));
    const peak = document.createElement("meter");
    peak.min = 0;
    peak.max = 1;
    peak.high = 0.9;
    peak.optimum = 0.5;
    peak.setAttribute("aria-label", t.track + " recording level");
    row.append(
      arm,
      name,
      selection,
      peak,
      action("Edit", () => editTrack(t)),
      action("Remove", () => void routeCommand("unroute", t.track)),
    );
    return row;
  }

  function showRouting(doc: Status) {
    const options = doc.routing,
      tracks = options.tracks || [],
      channels = doc.input.channels;
    routesButton.disabled = !channels;
    const armed = tracks.filter((t) => t.armed);
    routesButton.textContent = "Input routing" + (armed.length ? " · " + armed.length + " armed" : "");
    node("route-count").textContent = options.error || channels + " in · " + armed.length + " armed";
    if (routeSource !== doc.source_revision) {
      routeSource = doc.source_revision;
      node("track-names").replaceChildren(...(doc.score.tracks || []).map((t) => new Option(t, t)));
    }
    if (routeLeft.options.length !== channels) {
      routeLeft.replaceChildren();
      routeRight.replaceChildren(new Option("Mono", "0"));
      for (let n = 1; n <= channels; n++) {
        routeLeft.add(new Option(String(n), String(n)));
        routeRight.add(new Option(String(n), String(n)));
      }
      editTrack();
    }
    if (routeRevision !== options.revision) {
      routeRevision = options.revision;
      routeList.replaceChildren(...tracks.map(trackRow));
      if (editingTrack) editTrack();
    }
    const locked = command || recording || doc.movie.state === "rendering" || !channels || !!options.error;
    for (const el of routingPanel.querySelectorAll<
      HTMLInputElement | HTMLSelectElement | HTMLButtonElement
    >("input,select,button"))
      el.disabled = locked;
    const recorded = recording ? doc.movie.input : undefined;
    for (const row of routeList.querySelectorAll<HTMLElement>(".wb-route-row")) {
      const n = recorded?.routes?.findIndex((r) => r.track === row.dataset.track) ?? -1;
      const peak = row.querySelector("meter")!;
      peak.value = n < 0 ? 0 : recorded?.track_peaks?.[n] || 0;
      peak.hidden = n < 0;
    }
    node("route-editor").hidden = recording;
  }

  routesButton.onclick = () => openRouting(routingPanel.hidden);
  routeClear.onclick = () => editTrack();
  routeSave.onclick = () => {
    const track = routeName.value.trim();
    if (!track) {
      routeName.focus();
      report(Error("Name the recording track"));
      return;
    }
    if (
      !editingTrack &&
      active?.routing.tracks.some((t) => t.track.toLowerCase() === track.toLowerCase())
    ) {
      report(Error("Use Edit to change an existing track"));
      return;
    }
    if (!routeGain.value || !routeGain.reportValidity()) return;
    const input = routeLeft.value + (routeRight.value === "0" ? "" : "+" + routeRight.value);
    void routeCommand("route", track, { input, input_gain: Number(routeGain.value) / 100 });
  };
  routeName.onkeydown = (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      routeSave.click();
    }
  };

  type TickRange = { from: number; to: number };
  type Lane = { track: string; file?: string; channels: number; take_id?: string; selected?: TickRange[] };
  type Group = {
    parts: number;
    frames: number;
    id: string;
    plan_id?: string;
    created: number;
    start: number;
    end: number;
    sample_rate: number;
    punch?: TickRange;
    tracks: Lane[];
    retained: boolean;
    legacy?: boolean;
    error?: string;
  };
  type LaneState = { revision: string; source_revision: string; generation: string; groups: Group[] };
  const lanePanel = node("lanes"),
    laneToggle = node<HTMLButtonElement>("lane-toggle"),
    laneGroup = node<HTMLSelectElement>("lane-group"),
    laneScope = node<HTMLSelectElement>("lane-scope"),
    laneFrom = node<HTMLInputElement>("lane-from"),
    laneTo = node<HTMLInputElement>("lane-to"),
    laneGain = node<HTMLInputElement>("lane-gain"),
    laneFade = node<HTMLInputElement>("lane-fade"),
    laneApply = node<HTMLButtonElement>("lane-apply"),
    laneRefresh = node<HTMLButtonElement>("lane-refresh"),
    laneDetail = node("lane-detail"),
    laneRows = node("lane-rows"),
    partLength = node<HTMLSelectElement>("part-length"),
    recoverLength = node<HTMLSelectElement>("recover-length"),
    punchOn = node<HTMLInputElement>("punch-on"),
    punchFrom = node<HTMLInputElement>("punch-from"),
    punchTo = node<HTMLInputElement>("punch-to");
  let laneDoc: LaneState | undefined,
    loadingLanes = false;
  const currentGroup = () => laneDoc?.groups.find((g) => g.id === laneGroup.value);
  laneGroup.setAttribute("aria-label", "Recording pass");
  laneGain.min = "-24";
  laneGain.max = "18";
  laneFade.min = "0";
  laneFade.max = "100";
  for (const el of [laneGroup, laneScope]) el.setAttribute("data-studio-view-control", "");
  function laneLock() {
    const group = currentGroup(),
      locked = command || recording || active?.movie.state === "rendering" || loadingLanes;
    laneToggle.disabled = locked && lanePanel.hidden;
    laneRefresh.disabled = locked;
    laneGroup.disabled = locked || !group;
    laneScope.disabled = locked || !group?.retained;
    for (const el of [laneFrom, laneTo, laneGain, laneFade, laneApply])
      el.disabled = locked || !group || !!group.error;
  }
  function showPunch() {
    const on = input.value === "routed" || (!!input.value && separate.checked);
    node("punch").hidden = !on || recording;
    node("part-length-label").hidden = !on;
    partLength.disabled = command;
    punchOn.disabled = command || recording;
    for (const el of [punchFrom, punchTo]) el.disabled = !punchOn.checked || command || recording;
  }
  punchOn.onchange = separate.onchange = showPunch;

  function highlight() {
    const g = currentGroup();
    if (!g) return;
    const frac = (v: number) => Math.max(0, Math.min(1, (v - g.start) / (g.end - g.start)));
    const a = frac(laneFrom.valueAsNumber),
      b = frac(laneTo.valueAsNumber);
    laneRows.style.setProperty("--wb-in", 100 * a + "%");
    laneRows.style.setProperty("--wb-width", 100 * Math.max(0, b - a) + "%");
    for (const row of laneRows.querySelectorAll<HTMLElement>(".wb-lane")) {
      row.classList.toggle("excluded", !!laneScope.value && laneScope.value !== row.dataset.name);
    }
  }
  laneFrom.oninput = laneTo.oninput = laneScope.onchange = highlight;
  async function waveform(canvas: HTMLCanvasElement, id: string) {
    try {
      const res = await fetch("/api/takes/" + encodeURIComponent(id) + "/waveform?bins=768");
      if (!res.ok) throw Error();
      const { peaks, peak } = (await res.json()) as { peaks: [number, number][]; peak: number };
      if (!canvas.isConnected) return;
      canvas.width = peaks.length;
      canvas.height = 80;
      const ctx = canvas.getContext("2d")!;
      ctx.fillStyle = "#93f0d3";
      const scale = 36 / Math.max(0.001, peak);
      peaks.forEach(([lo, hi], i) => ctx.fillRect(i, 40 - hi * scale, 1, Math.max(1, (hi - lo) * scale)));
      canvas.dataset.ready = "true";
    } catch {
      if (canvas.isConnected) canvas.replaceWith("Waveform unavailable");
    }
  }
  function laneRow(g: Group, t: Lane) {
    const row = document.createElement("div");
    row.className = "wb-lane";
    row.dataset.name = t.track;
    const name = document.createElement("strong");
    name.textContent = name.title = t.track;
    const format = document.createElement("small");
    format.textContent = t.channels === 2 ? "Stereo" : "Mono";
    const rail = document.createElement("div");
    rail.className = "wb-rail";
    rail.title = "Drag to select a range in song ticks";
    if (t.take_id) {
      const canvas = document.createElement("canvas");
      canvas.setAttribute("aria-label", t.track + " waveform");
      rail.append(canvas);
      void waveform(canvas, t.take_id);
    } else {
      const file = document.createElement("span");
      file.textContent = t.file || "";
      rail.append(file);
    }
    for (const seg of t.selected || []) {
      const block = document.createElement("i");
      block.style.left = ((seg.from - g.start) * 100) / (g.end - g.start) + "%";
      block.style.width = ((seg.to - seg.from) * 100) / (g.end - g.start) + "%";
      rail.append(block);
    }
    const tick = (x: number) => {
      const r = rail.getBoundingClientRect();
      return g.start + Math.round((g.end - g.start) * Math.max(0, Math.min(1, (x - r.left) / r.width)));
    };
    rail.onpointerdown = (e) => {
      if (e.button !== 0 || laneApply.disabled) return;
      const start = tick(e.clientX);
      rail.setPointerCapture(e.pointerId);
      rail.onpointermove = (p) => {
        const end = tick(p.clientX);
        if (end === start) return;
        laneFrom.value = String(Math.min(start, end));
        laneTo.value = String(Math.max(start, end));
        highlight();
      };
      rail.onlostpointercapture = () => {
        rail.onpointermove = null;
      };
    };
    row.append(name, format, rail);
    return row;
  }
  function showGroup() {
    const g = currentGroup();
    laneRows.replaceChildren();
    node("lane-rate").textContent = "";
    node("lane-form").hidden = !g || !!g.error;
    laneLock();
    if (!g || g.error) {
      laneDetail.textContent = g?.error || "Finish a multitrack recording to place its dry inputs here.";
      return;
    }
    laneScope.replaceChildren(
      new Option("All tracks", ""),
      ...g.tracks.map((t) => new Option(t.track, t.track)),
    );
    laneApply.textContent = g.retained ? "Comp selection" : "Place in arrangement";
    node("lane-rate").textContent = [
      g.sample_rate / 1000 + " kHz",
      g.parts > 1 ? g.parts + " parts · " + duration(g.frames / g.sample_rate) : "",
      g.start + "–" + g.end + " ticks",
    ]
      .filter(Boolean)
      .join(" · ");
    laneFrom.min = String(g.start);
    laneFrom.max = String(g.end - 1);
    laneTo.min = String(g.start + 1);
    laneTo.max = String(g.end);
    laneFrom.value = String(g.punch?.from ?? g.start);
    laneTo.value = String(g.punch?.to ?? g.end);
    laneGain.value = "0";
    laneRows.replaceChildren(...g.tracks.map((t) => laneRow(g, t)));
    laneDetail.textContent = g.retained
      ? "Green marks the current comp. Drag a range or enter song ticks. Other phrases stay in place."
      : (g.legacy ? "Older export starts at tick 0. " : "") +
        "Place the dry tracks together. A song of scenes becomes an arrangement.";
    highlight();
  }
  laneGroup.onchange = showGroup;
  async function refreshLanes(id = "") {
    if (loadingLanes) return;
    loadingLanes = true;
    laneLock();
    try {
      laneDoc = await request<LaneState>("", { mode: "lanes" });
      laneGroup.replaceChildren(
        ...laneDoc.groups.map(
          (g, i) =>
            new Option(
              (g.retained ? "Take " : "Export ") +
                (laneDoc!.groups.length - i) +
                " · " +
                new Date(g.created).toLocaleTimeString() +
                " · " +
                (g.tracks?.length || 0) +
                (g.tracks?.length === 1 ? " track" : " tracks"),
              g.id,
            ),
        ),
      );
      if (laneDoc.groups.some((g) => g.id === id)) laneGroup.value = id;
      showGroup();
    } catch (e) {
      laneDoc = undefined;
      showGroup();
      laneDetail.textContent = String(e);
    } finally {
      loadingLanes = false;
      laneLock();
    }
  }
  function openLanes(on: boolean) {
    lanePanel.hidden = !on;
    laneToggle.setAttribute("aria-expanded", String(on));
    dialog.classList.toggle("lanes", on);
    if (on) {
      openRouting(false);
      void refreshLanes(active?.movie.id);
    }
  }
  laneToggle.onclick = () => openLanes(lanePanel.hidden);
  laneRefresh.onclick = () => void refreshLanes(laneGroup.value);
  laneApply.onclick = async () => {
    const g = currentGroup();
    if (!laneDoc || !g || laneApply.disabled) return;
    for (const el of [laneFrom, laneTo, laneGain, laneFade]) {
      el.required = true;
      if (!el.reportValidity()) return;
    }
    if (laneFrom.valueAsNumber >= laneTo.valueAsNumber) {
      laneDetail.textContent = "Choose an end after the start.";
      return;
    }
    command = true;
    epoch++;
    laneLock();
    const request_id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) =>
      n.toString(16).padStart(2, "0"),
    ).join("");
    try {
      const selection = {
        track: laneScope.value || undefined,
        from: laneFrom.valueAsNumber,
        to: laneTo.valueAsNumber,
        value: laneGain.valueAsNumber,
        smooth_ms: laneFade.valueAsNumber,
      };
      await request("", {
        mode: g.retained ? "comp" : "place",
        take_id: g.id,
        plan_id: g.plan_id,
        ...selection,
        revision: laneDoc.revision,
        source_revision: laneDoc.source_revision,
        generation: laneDoc.generation,
        request_id,
      });
      await refreshLanes(g.id);
      if (currentGroup()?.retained && laneGroup.value === g.id) {
        // Keep a follow-up gain or fade edit inside the same phrase.
        laneScope.value = selection.track ?? "";
        laneFrom.valueAsNumber = selection.from;
        laneTo.valueAsNumber = selection.to;
        laneGain.valueAsNumber = selection.value;
        laneFade.valueAsNumber = selection.smooth_ms;
        highlight();
        laneDetail.textContent =
          (g.retained ? "Comp saved. " : "Placed in arrangement. ") + laneDetail.textContent;
      }
    } catch (e) {
      laneDetail.textContent = String(e);
    } finally {
      command = false;
      epoch++;
      laneLock();
    }
  };

  function showInput(doc: Status) {
    const device = doc.input;
    const captured = recording ? doc.movie.input : undefined;
    if (input.dataset.channels !== String(device.channels)) {
      const previous = input.value;
      for (const el of input.querySelectorAll("option[data-channel]")) el.remove();
      for (let n = 3; n <= device.channels; n++) {
        const option = new Option("Playback + input " + n, "mono" + n);
        option.dataset.channel = String(n);
        input.add(option, input.options.length - 2);
      }
      input.dataset.channels = String(device.channels);
      input.value = previous;
      if (input.selectedIndex < 0) input.value = "";
    }
    for (const option of Array.from(input.options)) {
      option.disabled =
        option.value !== "" &&
        device.channels < (option.value === "mono1" || option.value === "routed" ? 1 : 2);
    }
    if (recording) {
      input.value = captured?.source || "";
      gain.value = String(Math.round((captured?.gain ?? 1) * 100));
    } else if (input.selectedOptions[0]?.disabled) input.value = "";
    input.disabled = recording || command || !device.channels;
    gain.disabled = recording || command;
    node("gain-label").hidden = node("separate-label").hidden = !input.value || input.value === "routed";
    separate.disabled = command || recording;
    if (recording || !input.value || input.value === "routed")
      separate.checked = recording && !!doc.movie.multitrack && input.value !== "routed";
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
      if (captured.punch) {
        const { from, to } = captured.punch;
        parts.push(
          (doc.frame.tick < from ? "Before punch" : doc.frame.tick < to ? "In punch" : "Past punch") +
            " · " +
            from +
            "–" +
            to +
            " ticks",
        );
      }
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
    } else if (input.value === "routed") text += " · " + device.channels + " inputs";
    else if (input.value) text += " · Dry signal";
    info.classList.toggle("warning", warn);
    info.textContent = info.title = text;
  }

  function duration(seconds: number) {
    if (seconds > 0 && seconds < 1) return seconds.toFixed(2) + " s";
    return Math.floor(seconds / 60) + ":" + String(Math.floor(seconds % 60)).padStart(2, "0");
  }

  function movieStatus(doc: Pick<Status, "movie" | "playing">) {
    const job = doc.movie,
      p = job.progress;
    if (job.state === "recording") {
      if (!p.samples || !job.sample_rate) return "Armed · Press Play to start";
      const seconds = p.samples / job.sample_rate;
      const saved = job.saved_samples
        ? "Saved " + duration(job.saved_samples / job.sample_rate)
        : "Saving…";
      return (doc.playing ? "Recording " : "Paused ") + duration(seconds) + " · " + saved;
    }
    if (job.state === "rendering") {
      if (p.total)
        return (
          (job.audio_only ? "Writing WAVs " : "Rendering ") + Math.floor((100 * p.frames) / p.total) + "%"
        );
      if (job.audio_only) return "Writing WAVs…";
      return job.live ? "Preparing live video…" : "Rendering audio…";
    }
    if (job.error) {
      if (
        job.saved_samples &&
        job.recording_id &&
        interrupted.some((entry) => entry.id === job.recording_id)
      )
        return "Saved recording available in Recovery";
      return job.error;
    }
    if (job.state === "ready" && job.files?.length)
      return job.audio_only ? "WAVs saved" : "Video & WAVs saved";
    return job.state === "cancelled" ? "Cancelled" : "MOV · 720p · 30 fps · Stereo";
  }

  let fileJob = "",
    discovery = 0,
    forgetID = "",
    forgetTimer = 0;
  let interrupted: Recovery[] = [];
  const recoverVideo = node<HTMLButtonElement>("recover"),
    recoverAudio = node<HTMLButtonElement>("recover-audio"),
    forget = node<HTMLButtonElement>("forget");
  function showFiles(job: Status["movie"]) {
    if (job.state === "ready" && !job.files?.length && fileJob) {
      fileJob = "";
      node("files").replaceChildren();
    }
    if (!job.files?.length || fileJob === job.id) return;
    fileJob = job.id;
    const files = node("files");
    files.replaceChildren(document.createTextNode("Last WAV export"));
    const paths = job.files;
    const width = paths.findIndex((path) => /\/(program|mix)-002\.wav$/.test(path));
    const picker = document.createElement("select");
    if (width > 0) {
      picker.setAttribute("aria-label", "Download WAV part");
      for (let i = 0; i < paths.length; i += width)
        picker.add(new Option("Part " + (1 + i / width) + " of " + paths.length / width, String(i)));
      files.append(picker);
    }
    function links() {
      for (const link of files.querySelectorAll("a")) link.remove();
      const first = Number(picker.value);
      paths.slice(first, first + (width > 0 ? width : paths.length)).forEach((file, index) => {
        const link = document.createElement("a");
        link.textContent = file.split("/").pop()!;
        link.href = "/api/wingbeat/movie/" + encodeURIComponent(job.id) + "?track=" + (first + index);
        link.download = link.textContent;
        files.append(link);
      });
    }
    picker.onchange = links;
    links();
  }

  function showSet(busy: boolean) {
    const entry = interrupted[sets.selectedIndex];
    sets.hidden = !entry;
    busy ||= !!offlineJob;
    sets.disabled = command;
    node("recover-length-label").hidden = !entry?.multitrack;
    recoverLength.disabled = busy;
    recoverVideo.hidden = recoverAudio.hidden = forget.hidden = !entry;
    recoverVideo.disabled = recoverAudio.disabled = busy || !!entry?.error;
    forget.disabled = busy;
    forget.textContent = forgetID && forgetID === entry?.id ? "Confirm discard" : "Discard";
    let text = "No interrupted recordings";
    if (entry) {
      const source = entry.multitrack ? "Multitrack" : "Stereo mix";
      const time = duration((entry.samples || 0) / (entry.sample_rate || 1));
      text =
        entry.error ||
        [
          time,
          source,
          entry.input?.routes?.length ? entry.input.routes.length + " tracks" : entry.input?.source,
          entry.torn_tail ? "Incomplete ending skipped" : "",
        ]
          .filter(Boolean)
          .join(" · ");
    }
    node("detail").textContent = text;
  }

  function displaySets(entries: Recovery[], manual: boolean) {
    const previous = sets.value;
    interrupted = entries;
    if (active?.movie.error && performance.now() >= errorUntil) status.textContent = movieStatus(active);
    sets.replaceChildren(
      ...entries.map(
        (e) =>
          new Option(
            (e.error ? "Check recording" : new Date(e.created).toLocaleString()) + " · " + e.id.slice(0, 6),
            e.id,
          ),
      ),
    );
    if (entries.some((e) => e.id === previous)) sets.value = previous;
    forgetID = "";
    recovery.hidden = !manual && !entries.length;
    showSet(command || recording || active?.movie.state === "rendering");
  }

  async function loadSets(manual: boolean) {
    const token = ++discovery;
    try {
      const doc = await request<RecoveryStatus>("", { mode: "recoveries" });
      if (disposed || token !== discovery) return;
      displaySets(doc.recoveries || [], manual);
      showFiles(doc.movie);
    } catch (e) {
      if (manual) report(e);
    }
  }

  async function restore(mode: string) {
    const id = sets.value;
    if (!id || command || recording || offlineJob || active?.movie.state === "rendering") return;
    if (mode === "forget_recording" && forgetID !== id) {
      forgetID = id;
      showSet(false);
      clearTimeout(forgetTimer);
      forgetTimer = window.setTimeout(() => {
        forgetID = "";
        forget.textContent = "Discard";
      }, 4000);
      return;
    }
    forgetID = "";
    discovery++;
    epoch++;
    command = true;
    showSet(true);
    try {
      const doc = await request<RecoveryStatus>("", {
        mode,
        take_id: id,
        ...(mode !== "forget_recording" &&
        interrupted[sets.selectedIndex]?.multitrack &&
        Number(recoverLength.value)
          ? { part_seconds: Number(recoverLength.value) }
          : {}),
      });
      errorUntil = 0;
      if (mode === "forget_recording") displaySets(doc.recoveries || [], false);
      else {
        displaySets(
          interrupted.filter((e) => e.id !== id),
          false,
        );
        if (active) sync({ ...active, movie: doc.movie, artifact: doc.artifact });
        else showRecoveryJob(doc);
      }
    } catch (e) {
      report(e);
    } finally {
      epoch++;
      command = false;
      if (active) sync(active);
      else showSet(false);
    }
  }

  // A broken score can disable the preview. Keep the saved recording
  // and the export controls usable without polling the entire directory.
  let offlineJob = "",
    offlineFinished = "";
  function showRecoveryJob(doc: RecoveryStatus) {
    if (active) {
      errorUntil = 0;
      sync({ ...active, movie: doc.movie, artifact: doc.artifact });
      return;
    }
    const running = doc.movie.state === "rendering";
    offlineJob = running ? doc.movie.id : "";
    render.disabled = !running;
    render.textContent = running ? "Cancel" : "Export video";
    showSet(running);
    showFiles(doc.movie);
    status.textContent = movieStatus({ ...doc, playing: false });
    if (doc.artifact) {
      download.href = "/api/wingbeat/movie/" + doc.artifact.id;
      download.hidden = false;
    }
    if (!running) {
      offlineFinished = doc.movie.id;
      void loadSets(false);
    }
  }
  async function unavailableScore(error: unknown, before: number) {
    try {
      const doc = await request<RecoveryStatus>("", { mode: "recovery_status" });
      if (before !== epoch || !visible()) return;
      if (doc.movie.recording_id && doc.movie.id !== doc.movie.recording_id) {
        if (active || offlineJob || doc.movie.state === "rendering" || offlineFinished !== doc.movie.id)
          showRecoveryJob(doc);
        return;
      }
    } catch {
      /* Report the first failed request. */
    }
    report(error);
  }
  sets.onchange = () => {
    forgetID = "";
    showSet(command || recording || active?.movie.state === "rendering");
  };
  node("refresh").onclick = () => void loadSets(true);
  node("hide-recovery").onclick = () => {
    recovery.hidden = true;
    forgetID = "";
  };
  recoverVideo.onclick = () => void restore("recover");
  recoverAudio.onclick = () => void restore("recover_audio");
  forget.onclick = () => void restore("forget_recording");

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
    const ended =
      (active?.movie.state === "rendering" || active?.movie.state === "recording") &&
      doc.movie.state !== "rendering" &&
      doc.movie.state !== "recording";
    offlineJob = "";
    active = doc;
    if (ended) {
      void loadSets(false);
      if (!lanePanel.hidden) void refreshLanes(doc.movie.id);
    }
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
    showRouting(doc);
    showPunch();
    laneLock();
    audio.hidden = !recording;
    audio.disabled = command || !p.samples;
    showFiles(job);
    showSet(command || running || recording);
    render.textContent = recording
      ? discardID === job.id
        ? "Confirm discard"
        : "Discard"
      : running
        ? "Cancel"
        : "Export video";
    render.disabled = command;
    const routed = input.value === "routed";
    record.textContent = recording ? "Finish & export" : routed ? "Record armed" : "Record set";
    record.disabled =
      command ||
      !doc.can_record ||
      running ||
      (recording && !p.samples) ||
      (!recording && routed && !doc.routing.tracks?.some((t) => t.armed));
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
        doc.artifact.id === job.id && (job.live || doc.artifact.source_revision === doc.source_revision)
          ? "Download MOV"
          : "Previous MOV";
    }
    status.title = job.error || "";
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

  async function exportVideo(live: boolean, audioOnly = false) {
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
    const punching = live && !recording && punchOn.checked && !node("punch").hidden;
    if (
      punching &&
      (!Number.isInteger(punchFrom.valueAsNumber) ||
        !Number.isInteger(punchTo.valueAsNumber) ||
        punchFrom.valueAsNumber < 0 ||
        punchFrom.valueAsNumber >= punchTo.valueAsNumber)
    ) {
      report(Error("Choose punch in and out in whole song ticks"));
      return;
    }
    command = render.disabled = record.disabled = input.disabled = gain.disabled = true;
    epoch++;
    const payload = live
      ? recording
        ? {
            mode: audioOnly ? "finish_audio" : "finish",
            take_id: job.id,
            ...(job.multitrack && Number(partLength.value)
              ? { part_seconds: Number(partLength.value) }
              : {}),
          }
        : {
            mode: input.value === "routed" || (input.value && separate.checked) ? "multitrack" : "record",
            source_revision: active.source_revision,
            ...(punching ? { from: punchFrom.valueAsNumber, to: punchTo.valueAsNumber } : {}),
            ...(input.value === "routed"
              ? { revision: active.routing.revision }
              : input.value
                ? { input: input.value, input_gain: Number(gain.value) / 100 }
                : {}),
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
      if (visible() && !sleeping?.signal.aborted) await unavailableScore(e, before);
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
      !lanePanel.contains(e.target as Node) &&
      !node("punch").contains(e.target as Node) &&
      !routingPanel.contains(e.target as Node) &&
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

  input.onchange = () => {
    if (input.value === "routed") openRouting(true);
    if (active) sync(active);
  };
  gain.oninput = () => {
    if (active) showInput(active);
  };
  for (const control of [
    presetA,
    presetB,
    position,
    sweep,
    input,
    gain,
    separate,
    sets,
    routeName,
    routeLeft,
    routeRight,
    routeGain,
  ])
    control.setAttribute("data-studio-view-control", "");
  for (const control of [presetA, presetB, position]) control.addEventListener("input", adjust);
  play.onclick = transport;
  audio.onclick = () => {
    if (recording) void exportVideo(true, true);
  };
  record.onclick = () => void exportVideo(true);
  render.onclick = () => {
    if (offlineJob) {
      void request("", { mode: "cancel", take_id: offlineJob }).catch(report);
      return;
    }
    void exportVideo(false);
  };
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
      clearTimeout(forgetTimer);
      sleeping?.abort();
      observer.disconnect();
      URL.revokeObjectURL(imageURL);
      document.removeEventListener("fullscreenchange", changed);
      window.removeEventListener("keydown", keys, true);
    } else if (!changes.some((change) => change.target === dialog)) return;
    else if (dialog.hidden && fullscreen) performanceMode(false);
    else if (!dialog.hidden) {
      sleeping?.abort();
      void loadSets(false);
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
  if (visible()) void loadSets(false);
  void poll();
  void draw();
}
