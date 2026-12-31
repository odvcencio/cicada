"""Build Cicada for Apple silicon with the Darwin runtime and Cicada's DSP checkpoints."""
import argparse
import filecmp
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
KUDA = ROOT.parent / "kuda"
# Has libSystem sockets, mmap and disjoint field borrows, and still exports x.web.
DARWIN = "2941207e2b84b5b20e6163f8863f102d2bc4f1f0"


def replace_once(path, old, new):
    text = path.read_text()
    if text.count(old) != 1:
        raise SystemExit(f"Review the macOS compatibility edit in {path}: {old!r}")
    path.write_text(text.replace(old, new))


def build_compiler(work, seed, pin):
    """Carry the pin's fixed-layout storage operations into the Darwin compiler."""
    def pinned(path):
        return subprocess.check_output(
            ["git", "-C", KUDA, "show", f"{pin}:kudac/standalone/{path}"], text=True
        )

    archive = work / "compiler.tar"
    subprocess.run(["git", "-C", KUDA, "archive", "-o", archive, DARWIN, "--",
                    "kudac", "emit", "stdlib", "x", "grammar", "internal/apidoc",
                    "docs/IDIOMATIC_KUDA.md"], check=True)
    subprocess.run(["tar", "-xf", archive, "-C", work], check=True)
    src = work / "kudac/standalone"
    (src / "storage.kd").write_text(pinned("storage.kd"))
    # The Darwin revision exclusively uses the register backend.
    replace_once(src / "storage.kd", "if !stacked { settle() }", "settle()")
    hook, = [s for s in pinned("calls.kd").splitlines() if "return checkpointCall(name)" in s]
    marker = '    if group == "storage" && name == "select_bank" {'
    replace_once(src / "calls.kd", marker, hook + "\n" + marker)
    runtime = pinned("runtime/system.kd")
    ops = runtime[runtime.index("// storage.pack and storage.unpack"):runtime.index("func os_argc()")]
    replace_once(src / "runtime/system.kd", "func os_argc()", ops + "func os_argc()")

    compiler = seed
    for stage in ("stage1", "stage2", "stage3"):
        subprocess.run([compiler, "build", "--platform=darwin/arm64", "--bundle",
                        "kudac/standalone/native.libs", "-o", stage, "kudac/standalone"],
                       cwd=work, check=True)
        compiler = work / stage
    if not filecmp.cmp(work / "stage2", compiler, shallow=False):
        raise SystemExit("macOS compiler stages 2 and 3 differ")
    return compiler


def stage_inputs(work, shimu_rev):
    """Use the same relative paths and pinned sources as the regular build."""
    tree = work / "cicada"
    tree.mkdir()
    (work / "kuda").symlink_to(KUDA)
    (work / "shimu").symlink_to(ROOT.parent / "shimu")
    for name in ("Makefile", "notation", "kernel", "project", "examples"):
        (tree / name).symlink_to(ROOT / name)
    app = tree / "cmd/cicada-kuda"
    shutil.copytree(ROOT / "cmd/cicada-kuda", app)
    args = ["make", "kuda-shimu", f"SHIMU_REV={shimu_rev}"]
    if os.environ.get("SHIMU_ROOT"):
        args.append("SHIMU_ROOT=" + str(Path(os.environ["SHIMU_ROOT"]).resolve()))
    subprocess.run(args, cwd=tree, check=True)

    # This compiler has proc.fork on Darwin. Keep that branch of launch
    # and omit the Windows socket handoff intrinsics from this copy.
    (app / "render_worker.kd").unlink()
    replace_once(app / "main.kd", """    if os.windows() && argc == 2 && command == "--kuda-net-worker" {
        return render_worker()
    }
""", "")
    snapshot = app / "studio/snapshot.kd"
    source = snapshot.read_text()
    start = source.index("    if !os.windows() {", source.index("func launch("))
    end = source.index("\n}", start)
    if "return proc.fork()?" not in source[start:end] or "return net.start_worker(" not in source[start:end]:
        raise SystemExit("Review the macOS Studio launch path")
    replace_once(snapshot, source[start:end], "    return proc.fork()?")

    # The selected Shimu modules are already local. The newer module
    # resolver otherwise expects the entire remote package and its manifest.
    manifest = app / "kuda.toml"
    replace_once(manifest, f'shimu = "github.com/odvcencio/shimu@{shimu_rev}"',
                 'shimu = { path = "../../build/kuda-shimu" }')
    replace_once(manifest, '[replace]\nshimu = "../../build/kuda-shimu"\n', "")

    # Explicit success values for Promise callbacks with a rejection path,
    # and a numeric channel offset for the stricter browser type checker.
    audio = tree / "build/kuda-shimu/web/audio"
    for action in ("cue_publish(ui)", "player.load()"):
        end = "            " + action + "\n        }\n"
        replace_once(audio / "host/main.kd", end, end + "        return null\n")
    record = audio / "record/main.kd"
    replace_once(record, "part.selection = buffer\n            return\n",
                 "part.selection = buffer\n            return null\n")
    replace_once(record, "part.selection = padded\n", "part.selection = padded\n        return null\n")
    replace_once(audio / "capture/main.kd", "channel + (event.data.first || 0)",
                 "channel + env.Number(event.data.first || 0)")
    return tree


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("seed")
    parser.add_argument("compiler_rev")
    parser.add_argument("shimu_rev")
    parser.add_argument("--test", action="store_true")
    args = parser.parse_args()
    if (platform.system(), platform.machine()) != ("Darwin", "arm64"):
        parser.error("run this target from an Apple silicon Mac")
    seed = shutil.which(args.seed)
    if not seed:
        parser.error("set KUDA_SEED to a native Kuda compiler")
    build = ROOT / "build"
    build.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=build, prefix="macos-") as tmp:
        work = Path(tmp)
        tree = stage_inputs(work, args.shimu_rev)
        compiler = build_compiler(work, Path(seed).resolve(), args.compiler_rev)
        # Keep the staged Shimu source when building the six browser assets.
        subprocess.run(["make", "-o", "kuda-shimu", "build-kuda", f"KUDA={compiler}"],
                       cwd=tree, check=True)
        program = tree / "build/cicada-kuda"
        if args.test:
            # Exercise the published command and its embedded starter, too.
            for command in (["new", "smoke"], ["check", "smoke"],
                            ["render", "smoke", "-o", "smoke.wav"], ["measure", "smoke.wav"]):
                subprocess.run([program, *command], cwd=tree, check=True)
            for suite in ("drums", "keys", "strip", "acid", "wav", "playback", "engine"):
                cmd = [compiler, "run", f"cmd/cicada-kuda/tests/{suite}"]
                if suite in ("drums", "keys", "strip", "acid"):
                    cmd.extend(["--", "--compat"])
                print("Testing", suite, flush=True)
                subprocess.run(cmd, cwd=tree, check=True)
        target = build / "cicada-kuda-macos-arm64"
        program.replace(target)
        print(f"Built {target}")


if __name__ == "__main__":
    main()
