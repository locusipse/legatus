#!/bin/sh
# Put lgts on this machine and run `lgts install`.
#
# It downloads lgts-<platform> and SHA256SUMS from a release of
# locusipse/legatus, refuses a program whose checksum does not match, and
# runs `lgts install` with the options it was given. The repository is
# private: sign in with `gh auth login`, or set GH_TOKEN. Nothing is stored.
#
# POSIX sh only: it needs uname, sha256sum or shasum, and gh or curl.
set -eu

repo=${LEGATUS_REPO:-locusipse/legatus}
release=""
from_dir=""
tmp=""

say() { printf 'lgts-install: %s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }

# shellcheck disable=SC2329 # run by the trap below
cleanup() { if [ -n "$tmp" ]; then rm -rf "$tmp"; fi; }
trap cleanup EXIT INT TERM

usage() {
	cat <<'USAGE'
Put lgts on this machine and install Forma, Planar and Centurion.

  install.sh [--release NAME] [--from-dir DIR] [--modify-path]
             [--copy-from-centurion | --fresh]

Everything goes into ~/.legatus, or into the folder LEGATUS_HOME names.
With an install under ~/.centurion, lgts asks whether to copy its data.
Outside a terminal it changes nothing until one of the last two options
answers.
USAGE
}

# Read the options this script needs; all of them go to lgts.
n=$#
i=0
while [ "$i" -lt "$n" ]; do
	a=$1
	shift
	i=$((i + 1))
	case $a in
	--release | --from-dir)
		[ "$i" -lt "$n" ] || die "$a needs a value"
		v=$1
		shift
		i=$((i + 1))
		case $a in
		--release) release=$v ;;
		--from-dir) from_dir=$v ;;
		esac
		set -- "$@" "$a" "$v"
		;;
	--release=*)
		release=${a#*=}
		set -- "$@" "$a"
		;;
	--from-dir=*)
		from_dir=${a#*=}
		set -- "$@" "$a"
		;;
	-h | --help)
		usage
		exit 0
		;;
	*) set -- "$@" "$a" ;;
	esac
done

case $release in
*[!A-Za-z0-9._+-]* | .*) die "bad release name: $release" ;;
esac

platform() {
	os=$(uname -s)
	arch=$(uname -m)
	case $os in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) die "unsupported operating system: $os" ;;
	esac
	case $arch in
	arm64 | aarch64) arch=arm64 ;;
	x86_64 | amd64) arch=x86_64 ;;
	*) die "unsupported architecture: $arch" ;;
	esac
	printf '%s-%s\n' "$os" "$arch"
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		die "neither sha256sum nor shasum is installed"
	fi
}

have_gh() {
	command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1
}

# fetch FILE: put one file of the release in $tmp.
fetch() {
	if [ -n "$from_dir" ]; then
		[ -f "$from_dir/$1" ] || die "$from_dir/$1 not found"
		cp "$from_dir/$1" "$tmp/$1"
	elif have_gh; then
		if [ -n "$release" ]; then
			gh release download "v$release" -R "$repo" -p "$1" -D "$tmp" --clobber ||
				die "could not download $1 from $repo v$release"
		else
			gh release download -R "$repo" -p "$1" -D "$tmp" --clobber ||
				die "could not download $1 from the latest $repo release"
		fi
	elif command -v curl >/dev/null 2>&1; then
		if [ -n "$release" ]; then
			url="https://github.com/$repo/releases/download/v$release/$1"
		else
			url="https://github.com/$repo/releases/latest/download/$1"
		fi
		curl -fsSL --max-time 900 -o "$tmp/$1" "$url" ||
			die "could not download $url (a private repository needs the GitHub CLI: run 'gh auth login' or set GH_TOKEN)"
	else
		die "install the GitHub CLI and run 'gh auth login', or install curl"
	fi
}

program=lgts-$(platform)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/lgts-install.XXXXXX")
fetch SHA256SUMS
fetch "$program"
want=$(awk -v f="$program" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/SHA256SUMS")
[ -n "$want" ] || die "SHA256SUMS lists no $program; refusing to run it"
got=$(sha256 "$tmp/$program")
[ "$got" = "$want" ] || die "checksum mismatch for $program: expected $want, got $got"
chmod 755 "$tmp/$program"

# lgts reads later releases from where this one came from.
if [ -z "$from_dir" ]; then
	LEGATUS_REPO=$repo
	export LEGATUS_REPO
fi

status=0
"$tmp/$program" install "$@" || status=$?
exit "$status"
