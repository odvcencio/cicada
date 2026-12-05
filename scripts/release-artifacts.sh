#!/usr/bin/env bash
# Build deterministic cross-platform release archives, SHA256SUMS.txt, and the
# rendered Homebrew formula (cicada.rb).
#
# Usage:
#   scripts/release-artifacts.sh [--version v0.1.0] [--targets linux/amd64,...] [--out dist/release] [--base-url URL]
set -euo pipefail

usage() {
	cat <<'EOF'
Usage: scripts/release-artifacts.sh [options]

Options:
  --version <ver>    Release version (e.g. v0.1.0 or 0.1.0; default: v0.0.0-dev)
  --targets <list>   Comma-separated targets (default: linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64)
  --out <dir>        Output directory (default: dist/release)
  --base-url <url>   Download base URL for cicada.rb (default: GitHub release URL for --version)
  -h, --help         Show this help
EOF
}

repo="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
version="v0.0.0-dev"
targets_csv="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64"
out="$repo/dist/release"
base_url=""

while [[ $# -gt 0 ]]; do
	case "$1" in
	--version) version="$2"; shift 2 ;;
	--targets) targets_csv="$2"; shift 2 ;;
	--out) out="$2"; shift 2 ;;
	--base-url) base_url="$2"; shift 2 ;;
	-h | --help) usage; exit 0 ;;
	*) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
	esac
done

bare_version="${version#v}"
tag_version="v${bare_version}"
if ! [[ "$bare_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z][0-9A-Za-z.+-]*)?$ ]]; then
	echo "invalid --version: $version (expected semver such as v0.1.0)" >&2
	exit 2
fi

if [[ -z "$base_url" ]]; then
	base_url="https://github.com/odvcencio/cicada/releases/download/$tag_version"
fi
base_url="${base_url%/}"

IFS=',' read -r -a raw_targets <<< "$targets_csv"
targets=()
for t in "${raw_targets[@]}"; do
	[[ -n "$t" ]] || continue
	case "$t" in
	linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64 | windows/amd64)
		targets+=("$t")
		;;
	*)
		echo "unsupported target: $t (supported: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64)" >&2
		exit 2
		;;
	esac
done
if [[ "${#targets[@]}" -eq 0 ]]; then
	echo "no targets specified" >&2
	exit 2
fi

for tool in go tar gzip python3; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "$tool not found on PATH" >&2
		exit 1
	fi
done

mkdir -p -- "$out"
out="$(cd -- "$out" && pwd)"

work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT

export GOWORK=off
export CGO_ENABLED=0

sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

make_tar_gz() {
	local stage_parent="$1" dir_name="$2" dest="$3"
	if tar --version 2>/dev/null | grep -q 'GNU tar'; then
		tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - -C "$stage_parent" "$dir_name" | gzip -n >"$dest"
	else
		COPYFILE_DISABLE=1 tar -cf - -C "$stage_parent" "$dir_name" | gzip -n >"$dest"
	fi
}

make_zip() {
	local stage_parent="$1" dir_name="$2" dest="$3"
	python3 - "$stage_parent" "$dir_name" "$dest" <<'PY'
import os
import stat
import sys
import zipfile

parent, root_dir, dest = sys.argv[1], sys.argv[2], sys.argv[3]
src_root = os.path.join(parent, root_dir)

with zipfile.ZipFile(dest, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for base, dirs, files in os.walk(src_root):
        dirs.sort()
        files.sort()
        for fname in files:
            full = os.path.join(base, fname)
            rel = os.path.relpath(full, parent).replace(os.sep, "/")
            info = zipfile.ZipInfo(rel, date_time=(1980, 1, 1, 0, 0, 0))
            mode = os.stat(full).st_mode
            if mode & stat.S_IXUSR:
                info.external_attr = (0o755 & 0xFFFF) << 16
            else:
                info.external_attr = (0o644 & 0xFFFF) << 16
            with open(full, "rb") as fh:
                zf.writestr(info, fh.read())
PY
}

sha_darwin_arm64=""
sha_darwin_amd64=""
sha_linux_arm64=""
sha_linux_amd64=""
archives=()

for target in "${targets[@]}"; do
	os="${target%/*}"
	arch="${target#*/}"
	stem="cicada-${tag_version}-${os}-${arch}"
	stage="$work/$stem"
	rm -rf -- "$stage"
	mkdir -p -- "$stage"

	bin_name="cicada"
	if [[ "$os" == windows ]]; then
		bin_name="cicada.exe"
	fi

	echo "Building $target ($stem)..."
	(cd "$repo" && GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w -X m31labs.dev/cicada/internal/buildinfo.Version=${tag_version}" -o "$stage/$bin_name" ./cmd/cicada)
	chmod 0755 "$stage/$bin_name"
	if [[ -f "$repo/LICENSE" ]]; then
		cp "$repo/LICENSE" "$stage/LICENSE"
		chmod 0644 "$stage/LICENSE"
	fi

	if [[ "$os" == windows ]]; then
		archive="${stem}.zip"
		make_zip "$work" "$stem" "$work/$archive"
	else
		archive="${stem}.tar.gz"
		make_tar_gz "$work" "$stem" "$work/$archive"
	fi
	mv -f -- "$work/$archive" "$out/$archive"
	archives+=("$archive")
	sum="$(sha256_file "$out/$archive")"
	case "$target" in
	darwin/arm64) sha_darwin_arm64="$sum" ;;
	darwin/amd64) sha_darwin_amd64="$sum" ;;
	linux/arm64) sha_linux_arm64="$sum" ;;
	linux/amd64) sha_linux_amd64="$sum" ;;
	esac
done

# Emit deterministic sorted SHA256SUMS.txt covering all archives in this build.
: >"$work/SHA256SUMS.txt"
while IFS= read -r archive; do
	[[ -n "$archive" ]] || continue
	sum="$(sha256_file "$out/$archive")"
	printf '%s  %s\n' "$sum" "$archive" >>"$work/SHA256SUMS.txt"
done < <(printf '%s\n' "${archives[@]}" | LC_ALL=C sort)
mv -f -- "$work/SHA256SUMS.txt" "$out/SHA256SUMS.txt"

# Render Homebrew formula from packaging/homebrew/cicada.rb.tmpl.
tmpl="$repo/packaging/homebrew/cicada.rb.tmpl"
if [[ ! -f "$tmpl" ]]; then
	echo "missing Homebrew template: $tmpl" >&2
	exit 1
fi

placeholder_sha="0000000000000000000000000000000000000000000000000000000000000000"
python3 - "$tmpl" "$out/cicada.rb" \
	"$bare_version" \
	"$tag_version" \
	"$base_url" \
	"${base_url}/cicada-${tag_version}-darwin-arm64.tar.gz" "${sha_darwin_arm64:-$placeholder_sha}" \
	"${base_url}/cicada-${tag_version}-darwin-amd64.tar.gz" "${sha_darwin_amd64:-$placeholder_sha}" \
	"${base_url}/cicada-${tag_version}-linux-arm64.tar.gz" "${sha_linux_arm64:-$placeholder_sha}" \
	"${base_url}/cicada-${tag_version}-linux-amd64.tar.gz" "${sha_linux_amd64:-$placeholder_sha}" <<'PY'
import sys

tmpl_path, out_path = sys.argv[1], sys.argv[2]
replacements = {
    "{{VERSION}}": sys.argv[3],
    "{{TAG}}": sys.argv[4],
    "{{BASE_URL}}": sys.argv[5],
    "{{DARWIN_ARM64_URL}}": sys.argv[6],
    "{{DARWIN_ARM64_SHA256}}": sys.argv[7],
    "{{DARWIN_AMD64_URL}}": sys.argv[8],
    "{{DARWIN_AMD64_SHA256}}": sys.argv[9],
    "{{LINUX_ARM64_URL}}": sys.argv[10],
    "{{LINUX_ARM64_SHA256}}": sys.argv[11],
    "{{LINUX_AMD64_URL}}": sys.argv[12],
    "{{LINUX_AMD64_SHA256}}": sys.argv[13],
}
with open(tmpl_path, "r", encoding="utf-8") as fh:
    text = fh.read()
for key, val in replacements.items():
    text = text.replace(key, val)
with open(out_path, "w", encoding="utf-8") as fh:
    fh.write(text)
PY

echo "Release artifacts written to $out:"
cat "$out/SHA256SUMS.txt"
