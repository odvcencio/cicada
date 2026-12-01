#!/bin/sh
# Install the Cicada CLI with SHA-256 verification.
#
# Usage:
#   sh scripts/install.sh [--version v0.1.0] [--dir ~/.local/bin] [--base-url URL] [--dry-run]
set -eu

usage() {
	cat <<'EOF'
Usage: install.sh [options]

Options:
  --version <ver>    Release version (e.g. v0.1.0, or latest; default: latest)
  --dir <path>       Install directory (default: ~/.local/bin)
  --base-url <url>   Override release download base URL (supports https:// and file://)
  --dry-run          Print planned download and destination without writing files
  -h, --help         Show this help
EOF
}

version="${CICADA_VERSION:-latest}"
install_dir="${CICADA_INSTALL_DIR:-${HOME:-}/.local/bin}"
base_url="${CICADA_BASE_URL:-}"
dry_run=0

while [ "$#" -gt 0 ]; do
	case "$1" in
	--version)
		[ "$#" -ge 2 ] || { echo "error: --version requires a value" >&2; exit 2; }
		version="$2"
		shift 2
		;;
	--dir)
		[ "$#" -ge 2 ] || { echo "error: --dir requires a value" >&2; exit 2; }
		install_dir="$2"
		shift 2
		;;
	--base-url)
		[ "$#" -ge 2 ] || { echo "error: --base-url requires a value" >&2; exit 2; }
		base_url="$2"
		shift 2
		;;
	--dry-run)
		dry_run=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "error: unknown argument: $1" >&2
		usage >&2
		exit 2
		;;
	esac
done

if [ -z "$install_dir" ]; then
	echo "error: install directory is empty (set --dir or HOME)" >&2
	exit 2
fi

raw_os=$(uname -s)
case "$raw_os" in
Linux) os="linux" ;;
Darwin) os="darwin" ;;
*)
	echo "error: unsupported operating system: $raw_os (use Linux or macOS; on Windows run scripts/install.ps1)" >&2
	exit 1
	;;
esac

raw_arch=$(uname -m)
case "$raw_arch" in
x86_64 | amd64) arch="amd64" ;;
arm64 | aarch64) arch="arm64" ;;
*)
	echo "error: unsupported architecture: $raw_arch" >&2
	exit 1
	;;
esac

tag_version="latest"
if [ "$version" != "latest" ]; then
	bare_version="${version#v}"
	tag_version="v${bare_version}"
fi

if [ -z "$base_url" ]; then
	if [ "$tag_version" = "latest" ]; then
		base_url="https://github.com/odvcencio/cicada/releases/latest/download"
	else
		base_url="https://github.com/odvcencio/cicada/releases/download/$tag_version"
	fi
fi
base_url="${base_url%/}"

if [ "$tag_version" = "latest" ]; then
	planned_archive="cicada-<latest>-${os}-${arch}.tar.gz"
else
	planned_archive="cicada-${tag_version}-${os}-${arch}.tar.gz"
fi

if [ "$dry_run" -eq 1 ]; then
	echo "Dry run:"
	echo "  platform:     ${os}/${arch}"
	echo "  version:      ${tag_version}"
	echo "  base-url:     ${base_url}"
	echo "  checksums:    ${base_url}/SHA256SUMS.txt"
	echo "  archive:      ${base_url}/${planned_archive}"
	echo "  destination:  ${install_dir}/cicada"
	exit 0
fi

fetch() {
	src="$1"
	dst="$2"
	case "$src" in
	file://*)
		local_path="${src#file://}"
		if [ ! -f "$local_path" ]; then
			echo "error: local file not found: $local_path" >&2
			return 1
		fi
		cp "$local_path" "$dst"
		;;
	*)
		if command -v curl >/dev/null 2>&1; then
			curl -fsSL --retry 3 -o "$dst" "$src"
		elif command -v wget >/dev/null 2>&1; then
			wget -qO "$dst" "$src"
		else
			echo "error: curl or wget is required to download $src" >&2
			return 1
		fi
		;;
	esac
}

sha256_file() {
	target_file="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$target_file" | awk '{print tolower($1)}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$target_file" | awk '{print tolower($1)}'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$target_file" | awk '{print tolower($NF)}'
	else
		echo "error: sha256sum, shasum, or openssl is required to verify checksums" >&2
		return 1
	fi
}

tmp_dir=$(mktemp -d)
cleanup() {
	rm -rf "$tmp_dir"
}
trap cleanup EXIT INT TERM

sums_file="$tmp_dir/SHA256SUMS.txt"
echo "Fetching checksums from ${base_url}/SHA256SUMS.txt..."
fetch "${base_url}/SHA256SUMS.txt" "$sums_file"

if [ "$tag_version" = "latest" ]; then
	matches=$(awk -v pat="-${os}-${arch}[.]tar[.]gz$" '
		NF >= 2 {
			name = $2
			sub(/^\*/, "", name)
			if (name ~ /^cicada-/ && name ~ pat) {
				print tolower($1) " " name
			}
		}
	' "$sums_file")
	match_count=$(printf '%s\n' "$matches" | awk 'NF > 0 { c++ } END { print c + 0 }')
	if [ "$match_count" -ne 1 ]; then
		echo "error: expected 1 checksum entry for ${os}-${arch} in SHA256SUMS.txt, found $match_count" >&2
		exit 1
	fi
	expected_sha=$(printf '%s\n' "$matches" | awk '{print $1}')
	archive=$(printf '%s\n' "$matches" | awk '{print $2}')
else
	archive="cicada-${tag_version}-${os}-${arch}.tar.gz"
	matches=$(awk -v target="$archive" '
		NF >= 2 {
			name = $2
			sub(/^\*/, "", name)
			if (name == target) {
				print tolower($1)
			}
		}
	' "$sums_file")
	match_count=$(printf '%s\n' "$matches" | awk 'NF > 0 { c++ } END { print c + 0 }')
	if [ "$match_count" -ne 1 ]; then
		echo "error: checksum entry for $archive not found (or duplicated) in SHA256SUMS.txt" >&2
		exit 1
	fi
	expected_sha=$(printf '%s\n' "$matches" | head -n 1)
fi

case "$expected_sha" in
*[!0-9a-f]*)
	echo "error: invalid SHA-256 digest in SHA256SUMS.txt for $archive: $expected_sha" >&2
	exit 1
	;;
esac
if [ "${#expected_sha}" -ne 64 ]; then
	echo "error: invalid SHA-256 digest length in SHA256SUMS.txt for $archive" >&2
	exit 1
fi

archive_path="$tmp_dir/$archive"
echo "Downloading ${base_url}/${archive}..."
fetch "${base_url}/${archive}" "$archive_path"

actual_sha=$(sha256_file "$archive_path")
if [ "$actual_sha" != "$expected_sha" ]; then
	echo "error: SHA-256 checksum mismatch for $archive (expected $expected_sha, got $actual_sha)" >&2
	exit 1
fi
echo "Verified SHA-256 checksum for $archive."

extract_dir="$tmp_dir/extract"
mkdir -p "$extract_dir"
tar -xzf "$archive_path" -C "$extract_dir"

bin_src=""
if [ -f "$extract_dir/cicada" ]; then
	bin_src="$extract_dir/cicada"
else
	for candidate in "$extract_dir"/*/cicada; do
		if [ -f "$candidate" ]; then
			bin_src="$candidate"
			break
		fi
	done
fi

if [ -z "$bin_src" ]; then
	echo "error: cicada binary not found inside $archive" >&2
	exit 1
fi

mkdir -p "$install_dir"
tmp_bin="$install_dir/.cicada.tmp.$$"
cp "$bin_src" "$tmp_bin"
chmod 0755 "$tmp_bin"
mv -f "$tmp_bin" "$install_dir/cicada"

echo "Installed cicada to $install_dir/cicada"
case ":${PATH:-}:" in
*":$install_dir:"*) ;;
*)
	echo "Add $install_dir to your PATH:"
	echo "  export PATH=\"$install_dir:\$PATH\""
	;;
esac
