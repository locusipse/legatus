#!/bin/sh
# build-planar-explorer.sh SRC VERSION OUT PLATFORM...
#
# Build Planar Explorer from the checkout SRC once (it is JavaScript), then
# write OUT/planar-explorer-VERSION-PLATFORM.tar.gz for each PLATFORM:
#
#   bin/planar-explorer   the launcher (planar-explorer-launcher.sh)
#   app/                  dist/src and dist/web without their tests,
#                         package.json and the production node_modules
#   control.cjs           the control socket (planar-explorer-control.cjs)
#   node/                 the pinned Node.js runtime for PLATFORM
#
# Runs on the macOS host and needs Node.js 22 or later there to build.
set -eu
# shellcheck source=common.sh
. "$(dirname "$0")/common.sh"

[ $# -ge 4 ] || die "usage: build-planar-explorer.sh SRC VERSION OUT PLATFORM..."
src=$(cd "$1" && pwd)
version=$2
out=$3
shift 3
mkdir -p "$out"
out=$(cd "$out" && pwd)
work="$REPO_ROOT/build/planar-explorer-$version"
rm -rf "$work"
mkdir -p "$work/app/dist"

say "building Planar Explorer $version from $src"
(cd "$src" && npm ci && npm run build)
cp "$src/package.json" "$src/package-lock.json" "$work/app/"
cp -R "$src/dist/src" "$src/dist/web" "$work/app/dist/"
find "$work/app/dist" -name '*.test.js' -exec rm {} +
(cd "$work/app" && npm ci --omit=dev --ignore-scripts)

for platform in "$@"; do
	stage="$work/stage-$platform"
	stage_node "$platform" "$stage"
	mkdir -p "$stage/bin"
	cp -R "$work/app" "$stage/app"
	cp "$RELEASE_DIR/planar-explorer-control.cjs" "$stage/control.cjs"
	cp "$RELEASE_DIR/planar-explorer-launcher.sh" "$stage/bin/planar-explorer"
	chmod 755 "$stage/bin/planar-explorer"

	archive="$out/planar-explorer-$version-$platform.tar.gz"
	# No ._ files from macOS tar: each in bin/ would become a program.
	COPYFILE_DISABLE=1 tar -czf "$archive" -C "$stage" bin app node control.cjs
	say "wrote $archive ($(sha256 "$archive"))"
done
