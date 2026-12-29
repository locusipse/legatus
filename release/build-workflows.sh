#!/bin/sh
# build-workflows.sh RELEASE OUT PLATFORM...
#
# Write OUT/legatus-RELEASE-PLATFORM.tar.gz for each PLATFORM, holding
# share/legatus/workflows, Legatus's own workflows from workflows/,
# share/legatus/plugins/legatus and share/legatus/.claude-plugin, the plugin
# for Claude Code and Codex with the marketplace file that lists it, and
# share/legatus/THIRD-PARTY-NOTICES.txt, the licences of the third-party code
# in lgs (notices.sh).
set -eu
# shellcheck source=common.sh
. "$(dirname "$0")/common.sh"

[ "$#" -ge 3 ] || die "usage: build-workflows.sh RELEASE OUT PLATFORM..."
release=$1
case $release in '' | *[!A-Za-z0-9._+-]* | .*) die "bad release name: $release" ;; esac
mkdir -p "$2"
out=$(cd "$2" && pwd)
shift 2
[ -f "$REPO_ROOT/workflows/workflows.json" ] || die "no workflows/workflows.json"
work=$(mktemp -d "${TMPDIR:-/tmp}/legatus-release.XXXXXX")
trap 'rm -rf "$work"' EXIT INT TERM
mkdir -p "$work/stage/share/legatus"
cp -R "$REPO_ROOT/workflows" "$work/stage/share/legatus/workflows"
# The evals, their recordings and the rehearsals check the source; an install
# does not run them.
find "$work/stage/share/legatus/workflows" -name '*_eval.lua' -exec rm {} +
find "$work/stage/share/legatus/workflows" -name rehearsal.json -exec rm {} +
find "$work/stage/share/legatus/workflows" -depth -type d -name testdata -exec rm -r {} +
# The plugin, laid out as in a checkout, so one marketplace file serves both.
mkdir -p "$work/stage/share/legatus/plugins" "$work/stage/share/legatus/.claude-plugin"
cp -R "$REPO_ROOT/plugins/legatus" "$work/stage/share/legatus/plugins/legatus"
cp "$REPO_ROOT/.claude-plugin/marketplace.json" "$work/stage/share/legatus/.claude-plugin/marketplace.json"
find "$work/stage/share/legatus/plugins" -name .DS_Store -exec rm {} +
find "$work/stage/share/legatus/plugins" -depth -type d -name __pycache__ -exec rm -r {} +
sh "$RELEASE_DIR/notices.sh" "$work/stage/share/legatus/THIRD-PARTY-NOTICES.txt"
for platform in "$@"; do
	check_platform "$platform"
	archive="$out/legatus-$release-$platform.tar.gz"
	COPYFILE_DISABLE=1 tar -czf "$archive" -C "$work/stage" share
	say "wrote $archive ($(sha256 "$archive"))"
done
