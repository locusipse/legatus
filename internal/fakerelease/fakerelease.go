// Package fakerelease writes a release of small shell scripts that stand in
// for the tools, for tests. No test runs a real tool.
package fakerelease

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/release"
)

// Components maps each component to its archive: path to content.
type Components map[string]map[string]string

// listing answers `centurion workflow list --json`: $CENTURION_HOME/listing.json
// if there is one, else a folder without problems for each table of config.toml.
const listing = `if [ "${1:-} ${2:-} ${3:-}" = "workflow list --json" ]; then
  [ -f "$CENTURION_HOME/listing.json" ] && exec cat "$CENTURION_HOME/listing.json"
  printf '{"format":"centurion.workflows.v1","folders":['
  sed -n 's/^\[workflow_folder\."\(.*\)"\]$/\1/p' "$CENTURION_HOME/config.toml" |
    awk '{printf "%s{\"entry\":\"%s\",\"problems\":[]}", sep, $0; sep=","}'
  printf '],"workflows":[]}\n'
  exit 0
fi
`

// digesting answers `centurion workflow digest <folder> --json` with digests
// that change with a workflow's files and with those of what it starts. With
// $FAKE_NO_DIGEST set it is a Centurion that has no such command.
const digesting = `sum() { printf '%064x' "$(cksum | cut -d' ' -f1)"; }
if [ "${1:-} ${2:-}" = "workflow digest" ]; then
  [ -z "${FAKE_NO_DIGEST:-}" ] || { echo "unknown command 'digest'" >&2; exit 2; }
  dir=$3
  prefix=$(sed -n 's/.*"prefix": *"\([^"]*\)".*/\1/p' "$dir/workflows.json")
  one() { cat "$dir/$1/bundle.json" "$dir/$1/main.lua" | sum; }
  version() { sed -n 's/.*"version": *\([0-9]*\).*/\1/p' "$dir/$1/bundle.json"; }
  printf '{"format":"centurion.workflow-digests.v1","workflows":['
  sep=
  for f in "$dir"/*/bundle.json; do
    [ -f "$f" ] || continue
    w=${f%/bundle.json}; w=${w##*/}
    printf '%s{"name":"%s/%s","version":%s,"content_sha256":"%s"' "$sep" "$prefix" "$w" "$(version "$w")" "$(one "$w")"
    sep=,
    lines= missing=
    for c in $(sed -n 's/.*"children": *\[\(.*\)\].*/\1/p' "$f" | tr -d '"' | tr ',' ' '); do
      n=${c%@*}; n=${n#*/}
      if [ -f "$dir/$n/bundle.json" ]; then lines="$lines$c $(one "$n");"; else missing="$missing${missing:+,}\"$c\""; fi
    done
    below=
    [ -z "$lines" ] || [ -n "$missing" ] || below=$(printf %s "$lines" | sum)
    printf ',"children_sha256":"%s","missing":[%s]}' "$below" "$missing"
  done
  printf ']}\n'
  exit 0
fi
`

// carrying answers `centurion grant carry --from <folder> --to <folder>`, in
// the words of Centurion: one added line, "not carried: $FAKE_NOT_CARRIED", and
// for $FAKE_PROBLEM, a workflow it could not read, a warning on stderr. It
// keeps the digests of both folders, as they were, in $CENTURION_HOME/carried.
const carrying = `if [ "${1:-} ${2:-}" = "grant carry" ]; then
  { echo "from $("$0" workflow digest "$4" --json)"; echo "to $("$0" workflow digest "$6" --json)"; } >>"$CENTURION_HOME/carried"
  [ -z "${FAKE_NO_CARRY:-}" ] || { echo "carry refused" >&2; exit 1; }
  [ -z "${FAKE_PROBLEM:-}" ] || echo "warning: $FAKE_PROBLEM" >&2
  echo "added folder legatus/build work: /a/path/of/yours for legatus/build@1"
  [ -z "${FAKE_NOT_CARRIED:-}" ] || echo "not carried: $FAKE_NOT_CARRIED"
  exit 0
fi
`

// helping answers `centurion grant carry --help`, which writes nothing, so it
// is answered before a call is recorded. With $FAKE_OLD_CENTURION set it is a
// Centurion without the command, which prints its general help; with
// $FAKE_BROKEN_HELP one that fails to answer.
const helping = `if [ "${1:-} ${2:-} ${3:-}" = "grant carry --help" ]; then
  [ -z "${FAKE_BROKEN_HELP:-}" ] || { echo "cannot read config.toml" >&2; exit 1; }
  if [ -n "${FAKE_OLD_CENTURION:-}" ]; then
    echo 'Usage: centurion [OPTIONS] <command>'
    exit 0
  fi
  echo 'Usage: centurion grant carry [OPTIONS]'
  exit 0
fi
`

// checking answers `centurion --json workflow check --installed --configured`
// with $CENTURION_HOME/check.json, or else with nothing to say. With
// $FAKE_OLD_CENTURION set it is a Centurion without the command.
const checking = `if [ "${1:-} ${2:-} ${3:-}" = "--json workflow check" ]; then
  if [ -n "${FAKE_OLD_CENTURION:-}" ]; then echo "error: unrecognized option '$4'" >&2; exit 2; fi
  if [ -f "${CENTURION_HOME:-}/check.json" ]; then
    all=
    while IFS= read -r line || [ -n "$line" ]; do all="$all$line "; done <"$CENTURION_HOME/check.json"
    printf '%s\n' "$all"
    [ -z "${FAKE_CHECK_KILLED:-}" ] || kill -KILL $$
    [ -z "${FAKE_CHECK_EXIT:-}" ] || exit "$FAKE_CHECK_EXIT"
    # Centurion exits 1 when something stops or could not be checked.
    case "$all" in *'"asks":true'*) exit 1 ;; esac
    exit 0
  fi
  echo '{"format":"centurion.workflow-check.v1","asks":false,"workflows":[],"unread":[],"installed":{"state":"no_database","asks":false,"say":[],"workflows":[]}}'
  exit 0
fi
`

// copying answers `centurion db backup`, `db restore` and `db migrate` as
// Centurion does, on plain files: a database and its write-ahead log are copied,
// not read. The version that last used the files is kept in <database>.used;
// without it they are of $FAKE_UNRECORDED, else of release 1. A release named
// in $FAKE_NO_DB has none of these commands. It fails when a lock file it is
// passed is not open, and with $FAKE_DB_FAIL:
//
//	backup    the backup fails
//	restore   the restore is refused, nothing replaced
//	half      the restore stops with only the engine's database replaced
//	migrate   the database cannot be opened
//
// $FAKE_DB_ROOM=false says there is no room, and a database that begins with
// "damaged" is damaged.
const copying = `dbfail() { echo "error: $1: $2" >&2; exit 1; }
db=${CENTURION_DATABASE:-${CENTURION_HOME:-}/data/centurion.db}
words= from= check= status= help= fds= named=
for a in "$@"; do
  case "$named" in
    --database) db=$a ;; --from) from=$a ;; --daemon) ;;
    --serve-lock-fd|--work-lock-fd) fds="$fds $a" ;;
    *) case "$a" in
         --check) check=1 ;; --status) status=1 ;; --help) help=1 ;; --*) ;;
         *) words="$words $a" ;;
       esac ;;
  esac
  case "$named:$a" in
    :--database|:--from|:--daemon|:--serve-lock-fd|:--work-lock-fd) named=$a ;;
    *) named= ;;
  esac
done
case "$words" in
" db "*)
  case " ${FAKE_NO_DB:-} " in *" %REL% "*) echo "error: unknown command" >&2; exit 2 ;; esac
  store=${CENTURION_STORE:-${db%.*}-store.db}
  used=$db.used
  note=$db.restore.json
  backups=${db%/*}/backups
  version=${FAKE_UNRECORDED:-1}
  [ ! -f "$used" ] || read -r version <"$used"
  stands=sound
  [ -f "$db" ] || [ -f "$store" ] || stands=none
  for f in "$db" "$store"; do
    if [ -f "$f" ]; then
      first=; read -r first <"$f" 2>/dev/null || :
      case "$first" in damaged*) stands=damaged ;; esac
    fi
  done
  for fd in $fds; do [ -e "/dev/fd/$fd" ] || dbfail failed "descriptor $fd is not open"; done
  next() { n=1; while [ -e "$backups/$n" ]; do n=$((n+1)); done; new=$backups/$n; }
  keep() { # kind
    next
    /bin/mkdir -p "$new"
    for p in engine.db:"$db" store.db:"$store"; do
      n=${p%%:*} f=${p#*:}
      [ ! -f "$f" ] || /bin/cp "$f" "$new/$n"
      [ ! -f "$f-wal" ] || /bin/cp "$f-wal" "$new/$n-wal"
    done
    echo "$version" >"$new/$1"
  }
  put_in() { # folder, name in it, database
    /bin/rm -f "$3" "$3-wal" "$3-shm"
    [ ! -f "$1/$2" ] || /bin/cp "$1/$2" "$3"
    [ ! -f "$1/$2-wal" ] || /bin/cp "$1/$2-wal" "$3-wal"
  }
  ;;
esac
order() { [ -z "${FAKE_REJOIN:-}" ] || [ -z "${CENTURION_HOME:-}" ] || echo "$@" >>"$CENTURION_HOME/order"; }
joins() { case " ${FAKE_REJOIN:-} " in *" %REL% "*) return 0 ;; esac; return 1; }
case "$words" in
" db")
  [ -n "$help" ] || exit 2
  echo "Commands:"
  echo "  migrate   apply pending engine migrations"
  ! joins || echo "  rejoin    make the store belong to the database beside it"
  exit 0 ;;
" db rejoin")
  joins || { echo "error: unknown command" >&2; exit 2; }
  [ -n "$check" ] || [ ! -f "$db.nojoin" ] || { echo "error: failed: the fake cannot join" >&2; exit 1; }
  [ ! -f "$db.fails" ] || { echo "error: failed: the fake fails" >&2; exit 1; }
  [ ! -f "$db.notengine" ] || { echo "error: not_engine_database: not one of the engine" >&2; exit 1; }
  rem= runs= code=
  [ ! -f "$db.remembered" ] || read -r rem <"$db.remembered"
  [ ! -f "$db.unfinished" ] || read -r runs <"$db.unfinished" || :
  [ ! -f "$db.refuse" ] || read -r code <"$db.refuse"
  state=unnamed
  if [ -n "$rem" ]; then state=other_database; [ "$rem" != "$db" ] || state=belongs; fi
  [ ! -f "$db.nostore" ] || state=no_store
  if [ -z "$code" ] && [ "$state" = other_database ] && [ -x /usr/bin/lockf ] && [ -f "$rem.serve.lock" ] && ! /usr/bin/lockf -k -s -t 0 "$rem.serve.lock" /usr/bin/true; then
    code=old_in_use
  fi
  done=false
  if [ -z "$check" ] && [ -z "$code" ] && [ "$state" = other_database ]; then
    echo "$db" >"$db.remembered"
    order "rejoin $db"
    done=true state=belongs
  fi
  uncompared=0
  { [ -f "$db.nostore" ] || { [ -n "$rem" ] && [ ! -e "$rem" ]; }; } && [ -f "$db.unfinished" ] && uncompared=$(grep -o '"id"' "$db.unfinished" | wc -l | tr -d ' ')
  shared='[]'
  [ ! -f "$db.shared" ] || read -r shared <"$db.shared" || :
  refusal=null
  [ -z "$code" ] || refusal="{\"code\":\"$code\",\"message\":\"the fake refuses: $code\"}"
  printf '{"format":"centurion.db-rejoin.v1","done":%s,"database":"%s","remembered":"%s","state":"%s","refusal":%s,"uncompared_runs":%s,"shared":%s,"unfinished":%s}\n' "$done" "$db" "$rem" "$state" "$refusal" "$uncompared" "$shared" "${runs:-[]}"
  [ -z "$code" ] || { echo "error: $code: the fake refuses: $code" >&2; exit 1; }
  exit 0 ;;
" db backup")
  [ "${FAKE_DB_FAIL:-}" != backup ] || dbfail failed "disk full"
  [ "$stands" != none ] || dbfail no_database "there is nothing to back up"
  [ "$stands" != damaged ] || dbfail damaged "$db"
  keep version
  order backup
  [ -z "${FAKE_DB_SAYS:-}" ] || echo "$FAKE_DB_SAYS" >&2
  printf '{"format":"centurion.db-backup.v1","folder":"%s","version":"%s","removed":[],"kept":[]}\n' "$new" "$version"
  exit 0 ;;
" db restore")
  if [ -n "$status" ]; then
    if [ -f "$note" ]; then read -r u <"$note"; else u=null; fi
    printf '{"format":"centurion.db-restore.v1","unfinished":%s}\n' "$u"
    exit 0
  fi
  if [ -n "$check" ]; then
    list= n=1
    while [ -e "$backups/$n" ]; do
      if [ -f "$backups/$n/version" ]; then
        read -r v <"$backups/$n/version"
        list="{\"folder\":\"$backups/$n\",\"version\":\"$v\",\"made\":\"2026-01-02T03:04:05Z\",\"sound\":true,\"problem\":\"\",\"room\":${FAKE_DB_ROOM:-true}}${list:+,$list}"
      fi
      n=$((n+1))
    done
    v="\"$version\""
    [ "$stands" != none ] || v=null
    printf '{"format":"centurion.db-restore.v1","backups":[%s],"standing":"%s","standing_version":%s}\n' "$list" "$stands" "$v"
    [ -n "$list" ] || exit 1
    exit 0
  fi
  [ "${FAKE_DB_FAIL:-}" != restore ] || dbfail busy "a daemon is at work"
  [ -n "$from" ] || { [ -f "$note" ] || dbfail no_backup "none"; from=$(/usr/bin/sed 's/.*"from":"\([^"]*\)".*/\1/' "$note"); }
  [ "$stands" != damaged ] || dbfail damaged "$db"
  kind=set-aside to=
  [ ! -f "$from/version" ] || read -r to <"$from/version"
  [ -n "$to" ] || read -r to <"$from/set-aside"
  aside=
  if [ "$stands" != none ]; then keep set-aside; aside=$new; fi
  printf '{"from":"%s","for":"%s","set_aside":"%s"}\n' "$from" "$to" "$aside" >"$note"
  put_in "$from" engine.db "$db"
  [ "${FAKE_DB_FAIL:-}" != half ] || dbfail unfinished "stopped half way"
  put_in "$from" store.db "$store"
  echo "$to" >"$used"
  /bin/rm -f "$note"
  printf '{"format":"centurion.db-restore.v1","done":true,"set_aside":"%s"}\n' "$aside"
  exit 0 ;;
" db status")
  applied=true
  [ ! -f "$db.unapplied" ] || applied=false
  printf '[{"version":1,"description":"engine core","applied":%s}]\n' "$applied"
  exit 0 ;;
" db migrate")
  [ "${FAKE_DB_FAIL:-}" != migrate ] || dbfail busy "it cannot be opened"
  echo "%REL%" >"$used"
  # Cut off after its version is written and before the migrations are applied.
  if [ "${FAKE_DB_FAIL:-}" = cut ]; then : >"$db.unapplied"; dbfail failed "killed"; fi
  /bin/rm -f "$db.unapplied"
  order migrate
  echo "release=%REL% database=$db" >>"$CENTURION_HOME/migrated"
  exit 0 ;;
esac
`

// waiting answers `centurion --daemon never run list` with what
// $CENTURION_HOME/runs.txt holds.
const waiting = `if [ "${1:-} ${2:-} ${3:-} ${4:-}" = "--daemon never run list" ]; then
  if [ -f "$CENTURION_HOME/runs.txt" ]; then
    while IFS= read -r line || [ -n "$line" ]; do printf '%s\n' "$line"; done <"$CENTURION_HOME/runs.txt"
  fi
  exit 0
fi
`

// Script is a fake program. It answers --version and version, records any
// other centurion command in $CENTURION_HOME/calls, prints its settings and
// arguments, and exits with $FAKE_EXIT.
func Script(name, rel string) string {
	s := "#!/bin/sh\ncase \"${1:-}\" in --version|version) echo '" + name + " " + rel + "'; exit 0 ;; esac\n"
	if name == "centurion" {
		s += listing + digesting + helping + checking + strings.ReplaceAll(copying, "%REL%", rel) + waiting
		s += `[ -z "${CENTURION_HOME:-}" ] || echo "$* database=${CENTURION_DATABASE:-}" >>"$CENTURION_HOME/calls"` + "\n" + carrying
	}
	s += "echo 'program=" + name + " release=" + rel + "'\n"
	for _, v := range []string{"FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME", "EXPLORER_DAEMON_COMMAND", "EXPLORER_CENTURION",
		"PLANAR_EXPLORER", "PLANAR_EXPLORER_PLANAR", "PLANAR_EXPLORER_FORMA", "PLANAR_INSTALLED_EXPLORER"} {
		s += `echo "` + v + `=${` + v + `:-}"` + "\n"
	}
	return s + "for a in \"$@\"; do printf 'arg=[%s]\\n' \"$a\"; done\nexit \"${FAKE_EXIT:-0}\"\n"
}

// Standard is the full set of components of release rel, with Centurion's
// plugin in share/.
func Standard(rel string) Components {
	bin := func(names ...string) map[string]string {
		files := map[string]string{}
		for _, n := range names {
			files["bin/"+n] = Script(n, rel)
		}
		return files
	}
	c := Components{
		"forma":              bin("forma"),
		"planar":             bin("planar"),
		"centurion":          bin("centurion", "centuriond"),
		"centurion-explorer": bin("centurion-explorer"),
		"planar-explorer":    bin("planar-explorer"),
	}
	c["centurion"]["share/centurion/plugin.json"] = "plugin-" + rel
	return c
}

// WithoutPlanarExplorer makes c the components of a release made before
// Planar Explorer was one.
func WithoutPlanarExplorer(c Components) Components {
	delete(c, "planar-explorer")
	return c
}

// Own are the workflows of Legatus that lgs starts itself, and Children those
// one of them starts.
var (
	Own      = []string{"assess", "build"}
	Children = []string{"build-unit", "review", "build-draft"}
)

// WithWorkflows adds to c a folder of workflows for each tool: Legatus's in a
// component of its own, another tool's in that tool's component. Legatus's
// hold its workflows, whose files are those of c's release.
func WithWorkflows(c Components, tools ...string) Components {
	for _, tool := range tools {
		if tool == release.Workflows {
			c[tool] = map[string]string{}
		}
		at := "share/" + tool + "/workflows/"
		c[tool][at+"workflows.json"] = `{"schema_version":1,"prefix":"` + tool + `"}`
		if tool != release.Workflows {
			continue
		}
		of := c["centurion"]["share/centurion/plugin.json"]
		for _, w := range append(append([]string{}, Own...), Children...) {
			manifest := "{\n\"name\": \"" + w + "\",\n\"version\": 1,\n\"entry\": \"main.lua\"\n}\n"
			if w == "build" {
				manifest = strings.Replace(manifest, "\n}", ",\n\"children\": [\"legatus/build-unit@1\",\"legatus/review@1\",\"legatus/build-draft@1\"]\n}", 1)
			}
			c[tool][at+w+"/bundle.json"] = manifest
			c[tool][at+w+"/main.lua"] = "-- " + w + " of " + of + "\n"
		}
	}
	return c
}

// WithFormaLoops makes c's forma one that writes its folder of workflows into
// its home with `forma workflows --json`, as Forma does.
func WithFormaLoops(c Components) Components {
	of := c["centurion"]["share/centurion/plugin.json"]
	c["forma"]["bin/forma"] = strings.Replace(c["forma"]["bin/forma"], "#!/bin/sh\n", `#!/bin/sh
if [ "${1:-}" = workflows ]; then
  d=$FORMA_HOME/workflows
  mkdir -p "$d"
  echo '{"schema_version": 1, "prefix": "forma"}' >"$d/workflows.json"
  sum() { { sha256sum "$1" 2>/dev/null || shasum -a 256 "$1"; } | cut -d' ' -f1; }
  out=
  for w in extract extract-draft queue queue-brief queue-group intake intake-draft repair repair-propose catch-up catch-up-draft onboard onboard-propose; do
    mkdir -p "$d/$w"
    c=
    case $w in
      extract) c='"forma/extract-draft@1"' ;;
      queue) c='"forma/queue-brief@1","forma/queue-group@1"' ;;
      intake) c='"forma/intake-draft@1"' ;;
      repair) c='"forma/repair-propose@1"' ;;
      catch-up) c='"forma/catch-up-draft@1"' ;;
      onboard) c='"forma/onboard-propose@1"' ;;
    esac
    printf '{\n"name": "%s",\n"version": 1,\n"entry": "main.lua",\n"children": [%s]\n}\n' "$w" "$c" >"$d/$w/bundle.json"
    echo "-- $w of `+of+` for ${FORMA_LAUNCHER:-no launcher}" >"$d/$w/main.lua"
    files=
    if [ -z "${FAKE_NO_FILES:-}" ]; then
      files=",\"files\":[{\"path\":\"bundle.json\",\"sha256\":\"$(sum "$d/$w/bundle.json")\"},{\"path\":\"main.lua\",\"sha256\":\"$(sum "$d/$w/main.lua")\"}]"
    fi
    if [ "${FAKE_WRONG_SUM:-}" = "$w" ]; then echo '-- changed since' >>"$d/$w/main.lua"; fi
    out="$out${out:+,}{\"name\":\"forma/$w\",\"version\":1$files}"
  done
  printf '{"path":"%s","prefix":"forma","workflows":[%s]}\n' "$d" "$out"
  exit 0
fi
`, 1)
	return c
}

// Sum is the SHA-256 of data.
func Sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Archive packs files, all executable, as a gzipped tar.
func Archive(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		body := []byte(files[n])
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Write writes release rel into dir: one archive per component,
// release.txt, program as lgs for platform, and SHA256SUMS. It replaces the
// release already there.
func Write(t testing.TB, dir, rel, platform string, comps Components, program []byte) string {
	t.Helper()
	write := func(name string, data []byte, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	lines := []string{fmt.Sprintf("format %d", release.Format), "release " + rel, "forma-explorer " + rel}
	names := make([]string, 0, len(comps))
	for c := range comps {
		names = append(names, c)
	}
	sort.Strings(names)
	for _, c := range names {
		file := fmt.Sprintf("%s-%s-%s.tar.gz", c, rel, platform)
		data := Archive(t, comps[c])
		write(file, data, 0o644)
		lines = append(lines, fmt.Sprintf("asset %s %s %s locusipse/%s v%s %s %s", c, rel, platform, c, rel, file, Sum(data)))
	}
	text := []byte(strings.Join(lines, "\n") + "\n")
	write("release.txt", text, 0o644)
	write("lgs-"+platform, program, 0o755)
	write("SHA256SUMS", []byte(Sum(text)+"  release.txt\n"+Sum(program)+"  lgs-"+platform+"\n"), 0o644)
	return dir
}
