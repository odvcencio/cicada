//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the real packaging script with fake compilers and signing tools.
// This keeps failure-path coverage independent of macOS and a local GoSX tree.
func packageFixture(t *testing.T) (root, output string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "repo with spaces")
	for _, dir := range []string{"desktop", "workstation", "bin", "tmp", "output/Cicada Studio.app"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("package.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("desktop/package.sh", string(script), 0o755)
	helper, err := os.ReadFile("stage-plugins.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("desktop/stage-plugins.sh", string(helper), 0o755)
	write("output/Cicada Studio.app/previous", "keep until verified", 0o644)
	write("bin/tool", `#!/bin/bash
set -euo pipefail
name="${0##*/}"
case "$name" in
go)
  [[ "$GOOS" == darwin && "$CGO_ENABLED" == 0 && "$GOWORK" == off ]] || exit 1
  [[ "$2" == -trimpath ]] || exit 1
  if [[ "$1" == run && "$3" == */check-platform.go && "$#" == 3 ]]; then
    [[ "${FAIL_AT:-}" != backend ]] || exit 1
  elif [[ "$1" == run && "$3" == -mod=mod ]]; then
    [[ "$GOWORK" == off && "$4" == m31labs.dev/gosx/cmd/gosx ]] || exit 1
    [[ "$5 $6 $7" == 'build --prod .' && "$#" == 7 ]] || exit 1
    [[ "${FAIL_AT:-}" != runtime ]] || exit 1
    mkdir -p dist/server dist/assets/runtime dist/public
    printf 'generated server\n' > dist/server/app
    chmod +x dist/server/app
    printf '{}\n' > dist/build.json
    printf 'runtime\n' > dist/assets/runtime/bootstrap.js
    printf 'engine\n' > dist/public/engine.wasm
  elif [[ "$1" == build ]]; then
    case "$PWD" in
      */desktop) [[ "${FAIL_AT:-}" != host ]] || exit 1 ;;
      */workstation) echo 'unexpected second workstation compilation' >&2; exit 1 ;;
      *) [[ "$GOWORK" == off ]] || exit 1 ;;
    esac
    while [[ "$1" != -o ]]; do shift; done
    printf 'compiled binary\n' > "$2"
    chmod +x "$2"
  else
    echo "unexpected go invocation: $*" >&2
    exit 1
  fi
  ;;
make)
  [[ "$1" == -C && "$3" == build-plugin-worker && "$6" == PLUGIN_OUTPUT_DIR=* ]] || exit 1
  [[ "${FAIL_AT:-}" != worker ]] || exit 1
  stage="${6#PLUGIN_OUTPUT_DIR=}"
  mkdir -p "$stage"
  case "$4" in
    PLUGIN_OS=darwin) file=cicada-clap-worker ;;
    PLUGIN_OS=windows) [[ "$5" == "CC=zig cc -target x86_64-windows-gnu" ]] || exit 1; file=cicada-clap-worker.exe ;;
    *) exit 1 ;;
  esac
  printf 'worker\n' > "$stage/$file"
  chmod +x "$stage/$file"
  touch "$stage/cicada-clap-worker.pdb"
  printf 'CLAP\n' > "$stage/LICENSE-CLAP"
  printf 'VST3\n' > "$stage/LICENSE-VST3"
  ;;
codesign)
  [[ -f "$PREVIOUS_APP/previous" ]] || exit 1
  if [[ "$1" == --verify ]]; then
    [[ "${FAIL_AT:-}" != verification ]] || exit 1
  else
    [[ "${FAIL_AT:-}" != signing ]] || exit 1
  fi
  ;;
esac
`, 0o755)
	for _, tool := range []string{"go", "tinygo", "wasm-opt", "cc", "make", "codesign", "plutil"} {
		if err := os.Symlink("tool", filepath.Join(root, "bin", tool)); err != nil {
			t.Fatal(err)
		}
	}
	output = filepath.Join(root, "output")
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", filepath.Join(root, "tmp")+string(os.PathSeparator))
	t.Setenv("GOWORK", filepath.Join(root, "go.work"))
	t.Setenv("PREVIOUS_APP", filepath.Join(output, "Cicada Studio.app"))
	t.Setenv("FAIL_AT", "")
	t.Setenv("WASMOPT", filepath.Join(root, "bin", "wasm-opt"))
	return root, output
}

func runPackage(t *testing.T, root, output, version string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join(root, "desktop", "package.sh"),
		"--target", "darwin", "--version", version, "--output", output)
	cmd.Dir = t.TempDir() // Packaging must work outside the repository.
	return cmd.CombinedOutput()
}

func assertPackageCleanedUp(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary packaging files left behind: %v, %v", entries, err)
	}
}

func TestStageWindowsPluginWorker(t *testing.T) {
	root, output := packageFixture(t)
	t.Setenv("CICADA_WINDOWS_CC", "zig cc -target x86_64-windows-gnu")
	cmd := exec.Command("bash", filepath.Join(root, "desktop", "stage-plugins.sh"), "windows", output, filepath.Join(output, "licenses"))
	cmd.Dir = t.TempDir()
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stage Windows worker: %v\n%s", err, log)
	}
	if _, err := os.Stat(filepath.Join(output, "cicada-clap-worker.pdb")); !os.IsNotExist(err) {
		t.Fatal("compiler debug symbols entered the package")
	}
	for _, file := range []string{"cicada-clap-worker.exe", "licenses/LICENSE-CLAP", "licenses/LICENSE-VST3"} {
		if _, err := os.Stat(filepath.Join(output, file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageDarwinIgnoresLocalWorkspace(t *testing.T) {
	root, output := packageFixture(t)
	if log, err := runPackage(t, root, output, "1.2.3-rc.1+build.8"); err != nil {
		t.Fatalf("package: %v\n%s", err, log)
	}
	app := filepath.Join(output, "Cicada Studio.app")
	if _, err := os.Stat(filepath.Join(app, "previous")); !os.IsNotExist(err) {
		t.Fatalf("previous app was not replaced: %v", err)
	}
	for _, file := range []string{"cicada-studio", "cicada", "cicada-workstation", "cicada-clap-worker"} {
		info, err := os.Stat(filepath.Join(app, "Contents", "MacOS", file))
		if err != nil || info.Mode()&0o111 == 0 {
			t.Fatalf("missing executable %s: %v", file, err)
		}
	}
	for file, want := range map[string]string{
		"Info.plist":                                    "<string>1.2.3</string>",
		"MacOS/cicada-workstation":                      "generated server",
		"Resources/licenses/LICENSE-CLAP":               "CLAP",
		"Resources/licenses/LICENSE-VST3":               "VST3",
		"MacOS/workstation/build.json":                  "{}",
		"MacOS/workstation/assets/runtime/bootstrap.js": "runtime",
		"MacOS/workstation/public/engine.wasm":          "engine",
	} {
		contents, err := os.ReadFile(filepath.Join(app, "Contents", file))
		if err != nil || !strings.Contains(string(contents), want) {
			t.Fatalf("bundle file %s = %q, %v; want %q", file, contents, err, want)
		}
	}
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"<key>NSMicrophoneUsageDescription</key>",
		"<key>CFBundleDocumentTypes</key>",
		"<string>Editor</string>",
		"<key>UTExportedTypeDeclarations</key>",
		"<string>dev.cicada.score</string>",
		"<key>public.filename-extension</key>",
		"<array><string>cicada</string></array>",
	} {
		if !strings.Contains(string(plist), required) {
			t.Errorf("macOS bundle is missing %s", required)
		}
	}
	assertPackageCleanedUp(t, root)
}

func TestPackageDarwinExplainsMicrophoneUse(t *testing.T) {
	root,output:=packageFixture(t)
	if log,err:=runPackage(t,root,output,"1.2.3");err!=nil {t.Fatalf("package: %v\n%s",err,log)}
	data,err:=os.ReadFile(filepath.Join(output,"Cicada Studio.app","Contents","Info.plist"))
	if err!=nil || !strings.Contains(string(data),"NSMicrophoneUsageDescription") || !strings.Contains(string(data),"record voices, instruments, and samples") {t.Fatalf("microphone purpose is missing from the bundle: %v",err)}
}

func TestPackageDarwinFailurePreservesPreviousApp(t *testing.T) {
	for _, stage := range []string{"backend", "host", "worker", "runtime", "signing", "verification", "prerequisite"} {
		t.Run(stage, func(t *testing.T) {
			root, output := packageFixture(t)
			t.Setenv("FAIL_AT", stage)
			if stage == "prerequisite" {
				t.Setenv("WASMOPT", filepath.Join(root, "missing-wasm-opt"))
			}
			if log, err := runPackage(t, root, output, "1.2.3"); err == nil {
				t.Fatalf("expected %s failure, got success:\n%s", stage, log)
			}
			contents, err := os.ReadFile(filepath.Join(output, "Cicada Studio.app", "previous"))
			if err != nil || string(contents) != "keep until verified" {
				t.Fatalf("previous app changed after %s failure: %q, %v", stage, contents, err)
			}
			assertPackageCleanedUp(t, root)
		})
	}
}

func TestPackageDarwinRejectsInvalidBundleVersion(t *testing.T) {
	for _, version := range []string{"dev", "1.2", "1.2.3.4", "1_2_3", "1.2.3-", "1.2.3<"} {
		t.Run(version, func(t *testing.T) {
			root, output := packageFixture(t)
			log, err := runPackage(t, root, output, version)
			if err == nil || !strings.Contains(string(log), "invalid --version") {
				t.Fatalf("version %q accepted or failed for another reason: %v\n%s", version, err, log)
			}
		})
	}
}

func linuxPackageFixture(t *testing.T) (root, output string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "repo with spaces")
	for _, dir := range []string{"desktop", "workstation", "bin", "tmp", "output/cicada-studio-linux-amd64"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("package.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("desktop/package.sh", string(script), 0o755)
	write("LICENSE", "MIT\n", 0o644)
	write("output/cicada-studio-linux-amd64/previous", "keep until verified", 0o644)
	write("bin/tool", `#!/bin/bash
set -euo pipefail
name="${0##*/}"
case "$name" in
uname)
  if [[ "$1" == -m ]]; then echo x86_64; else echo Linux; fi
  ;;
make)
  [[ "$1" == -C && "$3" == build-plugin-worker && "$4" == PLUGIN_OUTPUT_DIR=* ]] || exit 1
  stage="${4#PLUGIN_OUTPUT_DIR=}"
  touch "$stage/cicada-clap-worker" "$stage/LICENSE-CLAP" "$stage/LICENSE-VST3"
  chmod +x "$stage/cicada-clap-worker"
  ;;
go)
  [[ "$CGO_ENABLED" == 0 && "$GOWORK" == off ]] || exit 1
  if [[ "$1" == run && "$2" == -trimpath && "$3" == -mod=mod ]]; then
    [[ -z "${GOOS:-}" && -z "${GOARCH:-}" ]] || exit 1
    [[ "$4" == m31labs.dev/gosx/cmd/gosx && "$5 $6 $7" == 'build --prod .' ]] || exit 1
    [[ "${FAIL_AT:-}" != runtime ]] || exit 1
    mkdir -p dist/server dist/assets/runtime dist/public
    printf 'generated server\n' > dist/server/app
    chmod +x dist/server/app
    printf '{}\n' > dist/build.json
    printf 'runtime\n' > dist/assets/runtime/bootstrap.js
    printf 'engine\n' > dist/public/engine.wasm
  elif [[ "$1" == build ]]; then
    [[ "$GOOS" == linux && "$2" == -trimpath ]] || exit 1
    case "$PWD" in
      */desktop) [[ "${FAIL_AT:-}" != host ]] || exit 1 ;;
    esac
    while [[ "$1" != -o ]]; do shift; done
    printf 'compiled %s binary\n' "${GOARCH:-}" > "$2"
    chmod +x "$2"
  else
    echo "unexpected go invocation: $*" >&2
    exit 1
  fi
  ;;
esac
`, 0o755)
	for _, tool := range []string{"go", "tinygo", "wasm-opt", "make", "uname", "cc"} {
		if err := os.Symlink("tool", filepath.Join(root, "bin", tool)); err != nil {
			t.Fatal(err)
		}
	}
	output = filepath.Join(root, "output")
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", filepath.Join(root, "tmp")+string(os.PathSeparator))
	t.Setenv("GOWORK", filepath.Join(root, "go.work"))
	t.Setenv("FAIL_AT", "")
	t.Setenv("CC", "cc")
	t.Setenv("WASMOPT", filepath.Join(root, "bin", "wasm-opt"))
	return root, output
}

func runLinuxPackage(t *testing.T, root, output, version, arch string) ([]byte, error) {
	t.Helper()
	args := []string{filepath.Join(root, "desktop", "package.sh"),
		"--target", "linux", "--version", version, "--output", output}
	if arch != "" {
		args = append(args, "--arch", arch)
	}
	cmd := exec.Command("bash", args...)
	cmd.Dir = t.TempDir()
	return cmd.CombinedOutput()
}

func TestPackageLinuxStagesBundleAndTarball(t *testing.T) {
	for _, tc := range []struct {
		name     string
		arch     string
		withWASM bool
	}{
		{name: "amd64_with_runtime", arch: "amd64", withWASM: true},
		{name: "arm64_without_runtime", arch: "arm64", withWASM: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, output := linuxPackageFixture(t)
			if !tc.withWASM {
				t.Setenv("WASMOPT", filepath.Join(root, "missing-wasm-opt"))
			}
			if log, err := runLinuxPackage(t, root, output, "1.2.3-rc.1+build.8", tc.arch); err != nil {
				t.Fatalf("package linux: %v\n%s", err, log)
			}
			bundleName := "cicada-studio-linux-" + tc.arch
			bundleDir := filepath.Join(output, bundleName)
			if _, err := os.Stat(filepath.Join(bundleDir, "previous")); !os.IsNotExist(err) {
				t.Fatalf("previous bundle was not replaced: %v", err)
			}
			for _, exe := range []string{"cicada", "cicada-studio", "cicada-workstation", "run-studio.sh"} {
				info, err := os.Stat(filepath.Join(bundleDir, exe))
				if err != nil || info.Mode()&0o111 == 0 {
					t.Fatalf("missing executable %s: %v", exe, err)
				}
			}
			desktopEntry, err := os.ReadFile(filepath.Join(bundleDir, "cicada.desktop"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"[Desktop Entry]", "Name=Cicada Studio", "Exec=run-studio.sh %f"} {
				if !strings.Contains(string(desktopEntry), want) {
					t.Errorf("cicada.desktop missing %q", want)
				}
			}
			if tc.withWASM {
				if _, err := os.Stat(filepath.Join(bundleDir, "workstation", "build.json")); err != nil {
					t.Fatalf("missing workstation runtime build.json: %v", err)
				}
			}
			tarball := filepath.Join(output, bundleName+".tar.gz")
			out, err := exec.Command("tar", "-tzf", tarball).CombinedOutput()
			if err != nil {
				t.Fatalf("tar -tzf %s: %v\n%s", tarball, err, out)
			}
			for _, file := range []string{"cicada-clap-worker", "LICENSE-CLAP", "LICENSE-VST3"} {
				inArchive := strings.Contains(string(out), bundleName+"/"+file+"\n")
				if inArchive != (tc.arch == "amd64") {
					t.Errorf("%s in %s archive = %t, expected only on native builds", file, tc.arch, inArchive)
				}
			}
			for _, want := range []string{
				bundleName + "/cicada",
				bundleName + "/cicada-studio",
				bundleName + "/cicada-workstation",
				bundleName + "/cicada.desktop",
				bundleName + "/run-studio.sh",
			} {
				if !strings.Contains(string(out), want) {
					t.Errorf("tarball missing %q:\n%s", want, out)
				}
			}
			assertPackageCleanedUp(t, root)
		})
	}
}

func TestPackageLinuxFailurePreservesPreviousBundle(t *testing.T) {
	for _, stage := range []string{"host", "runtime"} {
		t.Run(stage, func(t *testing.T) {
			root, output := linuxPackageFixture(t)
			t.Setenv("FAIL_AT", stage)
			if log, err := runLinuxPackage(t, root, output, "1.2.3", "amd64"); err == nil {
				t.Fatalf("expected %s failure, got success:\n%s", stage, log)
			}
			contents, err := os.ReadFile(filepath.Join(output, "cicada-studio-linux-amd64", "previous"))
			if err != nil || string(contents) != "keep until verified" {
				t.Fatalf("previous bundle changed after %s failure: %q, %v", stage, contents, err)
			}
			assertPackageCleanedUp(t, root)
		})
	}
}

func TestPackageLinuxRejectsInvalidVersionAndArch(t *testing.T) {
	root, output := linuxPackageFixture(t)
	if log, err := runLinuxPackage(t, root, output, "dev", "amd64"); err == nil || !strings.Contains(string(log), "invalid --version") {
		t.Fatalf("invalid version accepted: %v\n%s", err, log)
	}
	if log, err := runLinuxPackage(t, root, output, "1.2.3", "mips64"); err == nil || !strings.Contains(string(log), "unsupported --arch") {
		t.Fatalf("invalid arch accepted: %v\n%s", err, log)
	}
}
