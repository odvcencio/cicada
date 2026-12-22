#!/usr/bin/env bash
# Stage the native plugin worker before signing or archiving the desktop app.
set -euo pipefail
target="$1"
bin="$2"
licenses="$3"
repo="$(cd "$(dirname "$0")/.." && pwd)"
case "$target" in
darwin)
	compiler="${CC:-cc}"
	worker=cicada-clap-worker
	;;
windows)
	worker=cicada-clap-worker.exe
	if ! command -v make >/dev/null; then
		echo "Skipping Windows plugin worker. Install Make to include it." >&2
		exit 0
	fi
	# Desktop Windows packages are x64, even when built on ARM or Linux.
	if [[ -n "${CICADA_WINDOWS_CC:-}" ]]; then
		compiler="$CICADA_WINDOWS_CC"
	elif command -v x86_64-w64-mingw32-gcc >/dev/null; then
		compiler=x86_64-w64-mingw32-gcc
	elif command -v zig >/dev/null; then
		compiler="zig cc -target x86_64-windows-gnu"
	else
		echo "Skipping Windows plugin worker. Install MinGW-w64 or Zig, or set CICADA_WINDOWS_CC." >&2
		exit 0
	fi
	;;
*)
	echo "Unsupported plugin worker target $target" >&2
	exit 2
	;;
esac

# Keep compiler side products such as Windows debug symbols out of the app.
scratch="$(mktemp -d)"
trap 'rm -rf -- "$scratch"' EXIT
make -C "$repo" build-plugin-worker PLUGIN_OS="$target" CC="$compiler" PLUGIN_OUTPUT_DIR="$scratch"
mkdir -p "$bin" "$licenses"
mv "$scratch/$worker" "$bin/"
mv "$scratch/LICENSE-CLAP" "$scratch/LICENSE-VST3" "$licenses/"
