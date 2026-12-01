#!/usr/bin/env bash
# End-to-end test for release packaging, SHA-256 verification, Homebrew formula
# rendering, and POSIX install.sh behavior.
set -euo pipefail

repo="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

fail() {
	echo "release_packaging_test: $*" >&2
	exit 1
}

export GOWORK=off

host_os="$(uname -s)"
host_arch_raw="$(uname -m)"
case "$host_arch_raw" in
x86_64 | amd64) host_arch="amd64" ;;
aarch64 | arm64) host_arch="arm64" ;;
*) fail "unsupported host arch for test: $host_arch_raw" ;;
esac

release_dir="$tmp/release"
echo "==> Running scripts/release-artifacts.sh --targets linux/amd64 --version v0.0.0-test"
bash "$repo/scripts/release-artifacts.sh" \
	--targets linux/amd64 \
	--version v0.0.0-test \
	--out "$release_dir"

archive="$release_dir/cicada-v0.0.0-test-linux-amd64.tar.gz"
sums="$release_dir/SHA256SUMS.txt"
formula="$release_dir/cicada.rb"

[[ -f "$archive" ]] || fail "missing archive: $archive"
[[ -f "$sums" ]] || fail "missing checksums file: $sums"
[[ -f "$formula" ]] || fail "missing rendered Homebrew formula: $formula"

# Verify archive contents and SHA256SUMS.txt.
tar_listing="$(tar -tzf "$archive")"
grep -qx "cicada-v0.0.0-test-linux-amd64/cicada" <<<"$tar_listing" || fail "archive missing cicada binary: $tar_listing"
grep -qx "cicada-v0.0.0-test-linux-amd64/LICENSE" <<<"$tar_listing" || fail "archive missing LICENSE: $tar_listing"

if command -v sha256sum >/dev/null 2>&1; then
	(cd "$release_dir" && sha256sum -c SHA256SUMS.txt >/dev/null) || fail "sha256sum -c failed"
	expected_sha="$(sha256sum "$archive" | awk '{print $1}')"
else
	(cd "$release_dir" && shasum -a 256 -c SHA256SUMS.txt >/dev/null) || fail "shasum -a 256 -c failed"
	expected_sha="$(shasum -a 256 "$archive" | awk '{print $1}')"
fi

# Verify rendered Homebrew formula.
if grep -q '{{' "$formula"; then
	fail "rendered cicada.rb still contains unexpanded template placeholders:\n$(cat "$formula")"
fi
grep -q 'version "0.0.0-test"' "$formula" || fail "cicada.rb missing rendered version"
grep -q "$expected_sha" "$formula" || fail "cicada.rb missing linux/amd64 SHA-256 ($expected_sha)"
grep -q 'system "#{bin}/cicada", "--help"' "$formula" || fail "cicada.rb missing test do check"
if command -v ruby >/dev/null 2>&1; then
	ruby -c "$formula" >/dev/null || fail "ruby syntax check failed for cicada.rb"
fi

# If host is not linux/amd64, also build host target for live install.sh execution.
install_release_dir="$release_dir"
if [[ "$host_os" != Linux || "$host_arch" != amd64 ]]; then
	host_target="$(printf '%s' "$host_os" | tr '[:upper:]' '[:lower:]')/$host_arch"
	install_release_dir="$tmp/release-host"
	bash "$repo/scripts/release-artifacts.sh" \
		--targets "$host_target" \
		--version v0.0.0-test \
		--out "$install_release_dir"
fi

# Verify install.sh --dry-run writes nothing.
dry_dir="$tmp/dry-bin"
/bin/sh "$repo/scripts/install.sh" \
	--base-url "file://$install_release_dir" \
	--version v0.0.0-test \
	--dir "$dry_dir" \
	--dry-run >/dev/null
[[ ! -e "$dry_dir/cicada" ]] || fail "install.sh --dry-run created $dry_dir/cicada"

# Verify real install.sh from file:// and run installed cicada --help.
install_dir="$tmp/bin"
echo "==> Installing via POSIX /bin/sh scripts/install.sh"
/bin/sh "$repo/scripts/install.sh" \
	--base-url "file://$install_release_dir" \
	--version v0.0.0-test \
	--dir "$install_dir"

[[ -x "$install_dir/cicada" ]] || fail "installed binary missing or not executable: $install_dir/cicada"
help_out="$("$install_dir/cicada" --help)"
grep -q 'Usage: cicada' <<<"$help_out" || fail "cicada --help output unexpected: $help_out"

# Verify --version latest auto-resolution from SHA256SUMS.txt.
latest_dir="$tmp/latest-bin"
/bin/sh "$repo/scripts/install.sh" \
	--base-url "file://$install_release_dir" \
	--version latest \
	--dir "$latest_dir" >/dev/null
[[ -x "$latest_dir/cicada" ]] || fail "install.sh --version latest failed"

# Verify corrupted checksum is rejected before extraction.
corrupt_dir="$tmp/corrupt-release"
cp -R "$install_release_dir" "$corrupt_dir"
sed -E 's/^[0-9a-fA-F]{64}/0000000000000000000000000000000000000000000000000000000000000000/' \
	"$install_release_dir/SHA256SUMS.txt" >"$corrupt_dir/SHA256SUMS.txt"

bad_bin="$tmp/bad-bin"
if /bin/sh "$repo/scripts/install.sh" \
	--base-url "file://$corrupt_dir" \
	--version v0.0.0-test \
	--dir "$bad_bin" >"$tmp/bad.out" 2>"$tmp/bad.err"; then
	fail "install.sh accepted corrupted checksum!"
fi
grep -qi 'checksum mismatch' "$tmp/bad.err" || fail "unexpected error message for corrupted checksum: $(cat "$tmp/bad.err")"
[[ ! -e "$bad_bin/cicada" ]] || fail "install.sh extracted binary despite corrupted checksum"

# Verify missing checksum entry is rejected.
missing_dir="$tmp/missing-release"
cp -R "$install_release_dir" "$missing_dir"
: >"$missing_dir/SHA256SUMS.txt"

missing_bin="$tmp/missing-bin"
if /bin/sh "$repo/scripts/install.sh" \
	--base-url "file://$missing_dir" \
	--version v0.0.0-test \
	--dir "$missing_bin" >"$tmp/missing.out" 2>"$tmp/missing.err"; then
	fail "install.sh accepted missing checksum!"
fi
[[ ! -e "$missing_bin/cicada" ]] || fail "install.sh extracted binary despite missing checksum"

echo "release_packaging_test: all checks passed"
