#!/bin/sh
# build-planar.sh SRC TAG OUT PLATFORM...
#
# Build Planar from the checkout SRC at TAG with its own `make dist`, check
# the files against the SHA256SUMS it writes, and write
# OUT/planar-VERSION-PLATFORM.tar.gz, holding bin/planar, for each PLATFORM.
# The tag must have a `make dist` that writes dist/planar-<arch>-<system>.
set -eu
# shellcheck source=common.sh
. "$(dirname "$0")/common.sh"

[ "$#" -ge 4 ] || die "usage: build-planar.sh SRC TAG OUT PLATFORM..."
src=$(cd "$1" && pwd)
version=$(version_of "$2")
mkdir -p "$3"
out=$(cd "$3" && pwd)
shift 3
work=$(mktemp -d "${TMPDIR:-/tmp}/planar-release.XXXXXX")
trap 'rm -rf "$work"' EXIT INT TERM

make -C "$src" dist >&2
[ -f "$src/dist/SHA256SUMS" ] || die "make dist wrote no dist/SHA256SUMS"
[ -f "$src/dist/THIRD-PARTY-NOTICES.txt" ] ||
	say "no licence notices: Planar $version writes none"
for platform in "$@"; do
	check_platform "$platform"
	case $platform in
	darwin-arm64) file=planar-aarch64-macos ;;
	linux-arm64) file=planar-aarch64-linux-musl ;;
	linux-x86_64) file=planar-x86_64-linux-musl ;;
	*) die "no Planar file for $platform" ;;
	esac
	[ -f "$src/dist/$file" ] || die "make dist wrote no dist/$file"
	want=$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1; exit }' "$src/dist/SHA256SUMS")
	[ "$(sha256 "$src/dist/$file")" = "$want" ] || die "$file does not match dist/SHA256SUMS"
	rm -rf "$work/stage"
	mkdir -p "$work/stage/bin"
	cp "$src/dist/$file" "$work/stage/bin/planar"
	chmod 755 "$work/stage/bin/planar"
	# The licences of what planar holds, when its make dist writes them.
	files=bin
	if [ -f "$src/dist/THIRD-PARTY-NOTICES.txt" ]; then
		cp "$src/dist/THIRD-PARTY-NOTICES.txt" "$work/stage/"
		files="bin THIRD-PARTY-NOTICES.txt"
	fi
	archive="$out/planar-$version-$platform.tar.gz"
	# shellcheck disable=SC2086 # $files is one or two plain names
	COPYFILE_DISABLE=1 tar -czf "$archive" -C "$work/stage" $files
	say "wrote $archive ($(sha256 "$archive"))"
done
