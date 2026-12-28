#!/bin/sh
# manifest.sh RELEASE DIST
#
# Write DIST/release.txt (format 1, docs/release.md) for Legatus release
# RELEASE from the archives in DIST, named COMPONENT-VERSION-PLATFORM.tar.gz,
# and DIST/SHA256SUMS. Each component's tag is vVERSION in its own
# repository. A release holds one archive of each component and lgs itself,
# lgs-PLATFORM (`make dist-lgs`), for every platform. Copies install.sh into
# DIST, so DIST is a complete release that `install.sh --from-dir DIST` can
# install, and writes DIST/THIRD-PARTY-NOTICES.txt, the licences of the
# third-party code in lgs (notices.sh), since lgs-PLATFORM is downloaded alone.
set -eu
# shellcheck source=common.sh
. "$(dirname "$0")/common.sh"

[ $# -eq 2 ] || die "usage: manifest.sh RELEASE DIST"
release=$1
dist=$(cd "$2" && pwd)
case $release in '' | *[!A-Za-z0-9._+-]* | .*) die "bad release name: $release" ;; esac

out="$dist/release.txt.tmp"
{
	printf '# Legatus release %s, written by release/manifest.sh\n' "$release"
	printf 'format 1\n'
	printf 'release %s\n' "$release"
} >"$out"

found=0
for archive in "$dist"/*.tar.gz; do
	[ -e "$archive" ] || continue
	file=${archive##*/}
	base=${file%.tar.gz}
	component=""
	for c in centurion-explorer centurion forma planar-explorer planar legatus; do
		case $base in "$c"-*) component=$c; break ;; esac
	done
	[ -n "$component" ] || die "not a component archive: $file"
	rest=${base#"$component"-}
	platform=""
	for p in $PLATFORMS; do
		case $rest in *-"$p") platform=$p; break ;; esac
	done
	[ -n "$platform" ] || die "no known platform in $file"
	version=${rest%-"$platform"}
	case $component in
	forma) repo=$FORMA_REPO ;;
	centurion) repo=$CENTURION_REPO ;;
	centurion-explorer) repo=$EXPLORER_REPO ;;
	planar) repo=$PLANAR_REPO ;;
	planar-explorer) repo=$PLANAR_EXPLORER_REPO ;;
	legatus)
		repo=$LEGATUS_REPO
		[ "$version" = "$release" ] || die "$file is not of release $release"
		;;
	esac
	printf 'asset %s %s %s %s v%s %s %s\n' "$component" "$version" "$platform" "$repo" \
		"$version" "$file" "$(sha256 "$archive")" >>"$out"
	found=$((found + 1))
done
[ "$found" -gt 0 ] || die "no archives in $dist"

[ -f "$dist/forma-explorer.version" ] || die "missing Forma Explorer version"
viewer=$(version_of "v$(cat "$dist/forma-explorer.version")")
printf 'forma-explorer %s\n' "$viewer" >>"$out"
for p in $PLATFORMS; do
	for component in forma planar centurion centurion-explorer planar-explorer legatus; do
		awk -v p="$p" -v c="$component" '$1=="asset" && $2==c && $4==p {n++} END {exit n!=1}' "$out" ||
			die "expected one $component archive for $p"
	done
done

for p in $PLATFORMS; do
	[ -f "$dist/lgs-$p" ] ||
		die "no lgs-$p in $dist; run make dist-lgs RELEASE=$release"
done

mv "$out" "$dist/release.txt"
cp "$REPO_ROOT/install.sh" "$dist/install.sh"
sh "$RELEASE_DIR/notices.sh" "$dist/THIRD-PARTY-NOTICES.txt"
(
	cd "$dist"
	for f in *.tar.gz lgs-* release.txt install.sh THIRD-PARTY-NOTICES.txt; do
		printf '%s  %s\n' "$(sha256 "$f")" "$f"
	done
) >"$dist/SHA256SUMS"
say "wrote $dist/release.txt with $found archives"
