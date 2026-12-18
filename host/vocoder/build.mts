// Ship one offline document. No server, fetches or microphone permissions on load.
import { readFileSync, writeFileSync } from "node:fs";
import { stripTypeScriptTypes } from "node:module";

const source = (name: string) => readFileSync(new URL(name, import.meta.url), "utf8");
const dist = "build/vocoder/";
const js = (name: string) => stripTypeScriptTypes(source(name));
const payload = {
  patterns: JSON.parse(source("patterns.json")),
  catalog: JSON.parse(readFileSync(dist + "catalog.json", "utf8")),
  binary: readFileSync(dist + "voice.wasm").toString("base64"),
  example: process.env.VOCODER_DEMO ? readFileSync(process.env.VOCODER_DEMO).toString("base64") : "",
  processor: js("processor.ts") + "\n" + js("worklet.ts")
};
const script = 'const payload = ' + JSON.stringify(payload).replaceAll("<", "\\u003c") + ";\n" +
  js("processor.ts") + "\n" + js("instrument.ts") + "\n" + js("performance.ts");
writeFileSync(dist + "Cicada-Vocoder.html", source("index.html").replace("<!--instrument-->", () => "<script>" + script + "</script>"));
