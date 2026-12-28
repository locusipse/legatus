#!/bin/sh
# notices.sh FILE
#
# Write FILE, the licences of the third-party code built into lgs: the Go
# runtime and standard library of the toolchain that builds it, every module
# in vendor/modules.txt, and the texts in release/notices/ for code that no
# vendored licence file covers. It fails on a module without a licence.
set -eu
# shellcheck source=common.sh
. "$(dirname "$0")/common.sh"

[ $# -eq 1 ] || die "usage: notices.sh FILE"
# GO names the go program, "go" on PATH by default.
goroot=$(cd "$REPO_ROOT" && "${GO:-go}" env GOROOT)
# The Go distribution keeps LICENSE in GOROOT; Homebrew keeps it one above.
golicence="$goroot/LICENSE"
[ -f "$golicence" ] || golicence="$goroot/../LICENSE"
[ -f "$golicence" ] || die "no Go LICENSE in or above $goroot"

# section TITLE FILE...
section() {
	printf '\n%s\n%s\n\n' '--------------------------------------------------------------------------------' "$1"
	shift
	cat "$@"
}

# module PATH VERSION: its licence files, or stop.
module() {
	m_path=$1 m_version=$2
	set --
	for f in "$REPO_ROOT/vendor/$m_path"/LICENSE* "$REPO_ROOT/vendor/$m_path"/LICENCE* \
		"$REPO_ROOT/vendor/$m_path"/COPYING*; do
		if [ -f "$f" ]; then set -- "$@" "$f"; fi
	done
	[ $# -gt 0 ] || die "no licence for $m_path in vendor/"
	for f in "$REPO_ROOT/vendor/$m_path"/NOTICE* "$REPO_ROOT/vendor/$m_path"/PATENTS*; do
		if [ -f "$f" ]; then set -- "$@" "$f"; fi
	done
	section "$m_path $m_version" "$@"
}

# The SQLite text names the wasm2go version of one go-sqlite3-wasm release.
made=$(grep -o 'github\.com/ncruces/go-sqlite3-wasm/v6 v[0-9.]*[0-9]' "$RELEASE_DIR/notices/sqlite.txt") || made=
grep -qxF "# $made" "$REPO_ROOT/vendor/modules.txt" ||
	die "release/notices/sqlite.txt is for another go-sqlite3-wasm than vendor/modules.txt holds"

tmp=$(mktemp "${TMPDIR:-/tmp}/notices.XXXXXX")
trap 'rm -f "$tmp"' EXIT INT TERM
{
	printf 'lgs holds code of the following projects, each under its own licence.\n'
	section "The Go runtime and standard library" "$golicence" "$goroot/PATENTS"
	for d in "$goroot"/src/vendor/golang.org/x/*; do
		section "golang.org/x/${d##*/}, as the Go standard library holds it" "$d/LICENSE" "$d/PATENTS"
	done
	while read -r mark path version _; do
		[ "$mark" = "#" ] || continue
		module "$path" "$version"
	done <"$REPO_ROOT/vendor/modules.txt"
	section "Unicode data, in the Go standard library and in modules above" "$RELEASE_DIR/notices/unicode.txt"
	section "SQLite" "$RELEASE_DIR/notices/sqlite.txt"
	section "Code copied into modules and the Go runtime" "$RELEASE_DIR/notices/copied.txt"
} >"$tmp"
chmod 644 "$tmp"
mv "$tmp" "$1"
