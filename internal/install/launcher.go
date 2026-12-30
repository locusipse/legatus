package install

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/service"
)

// launcher is the content of bin/<name>: a script that sets the tool's home,
// unless the person has set it, and replaces itself with the program of the
// current release.
func launcher(dir, component, name string) []byte {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n# Written by lgs. An update does not replace a changed copy.\n")
	set := func(variable, value string) {
		fmt.Fprintf(&b, "[ -n \"${%s:-}\" ] || %s=%s\nexport %s\n", variable, variable, quote(value), variable)
	}
	if tool, ok := home.ToolOf(component); ok {
		set(tool.Setting, filepath.Join(dir, tool.Name))
	}
	// Forma starts Centurion for an extraction. It looks in ~/.centurion and
	// on PATH, which is not where this install's Centurion is.
	if component == "forma" {
		set("CENTURION_HOME", filepath.Join(dir, "centurion"))
		// Forma tells the steps of its workflows where Planar keeps its
		// registry, and takes ~/.planar when nothing says.
		set("PLANAR_HOME", filepath.Join(dir, "planar"))
		centurion := filepath.Join(dir, "bin", "centurion")
		set("FORMA_INSTALLED_CENTURION", centurion)
		// What Forma's workflows name as the program they run: the launcher,
		// whose path an update keeps, so that Centurion asks about it once.
		set("FORMA_LAUNCHER", filepath.Join(dir, "bin", name))
		// A Forma from before that variable has no config command, and is told
		// with the variable it knows. It is asked of no home: a command of
		// forma's puts back a change that was cut short and says so, which is
		// for the command that follows to do.
		fmt.Fprintf(&b, "[ -n \"${CENTURION:-}\" ] || FORMA_HOME=/dev/null %s config -h </dev/null >/dev/null 2>&1 || { CENTURION=%s; export CENTURION; }\n",
			quote(filepath.Join(dir, "current", component, "bin", name)), quote(centurion))
	}
	// Explorer's own launcher looks for the daemon in <home>/bin, and the
	// programs are not in Centurion's home. It finds Centurion's store
	// beside the database it reads from config.toml.
	if component == "centurion-explorer" {
		bin := filepath.Join(dir, "bin")
		set("EXPLORER_DAEMON_COMMAND", filepath.Join(bin, "centuriond"))
		set("EXPLORER_CENTURION", filepath.Join(bin, "centurion"))
		b.WriteString(explorerStore)
		onPath(&b, bin)
	}
	// Planar's web page is the program PLANAR_INSTALLED_EXPLORER names, unless
	// the person has set another. A Planar from before that variable finds it
	// on PATH below. An install of an earlier release has no page.
	if component == "planar" {
		page := quote(filepath.Join(dir, "bin", "planar-explorer"))
		fmt.Fprintf(&b, "[ -n \"${PLANAR_INSTALLED_EXPLORER:-}\" ] || [ ! -x %s ] || PLANAR_INSTALLED_EXPLORER=%s\n", page, page)
		b.WriteString("[ -z \"${PLANAR_INSTALLED_EXPLORER:-}\" ] || export PLANAR_INSTALLED_EXPLORER\n")
		// Its map opens a project with the forma on PATH.
		onPath(&b, filepath.Join(dir, "bin"))
	}
	// The page runs planar and forma, and forma looks for planar on PATH.
	if component == "planar-explorer" {
		bin := filepath.Join(dir, "bin")
		set("PLANAR_EXPLORER_PLANAR", filepath.Join(bin, "planar"))
		set("PLANAR_EXPLORER_FORMA", filepath.Join(bin, "forma"))
		onPath(&b, bin)
	}
	viewerSocket(&b, filepath.Join(dir, "run"), name)
	fmt.Fprintf(&b, "exec %s \"$@\"\n", quote(filepath.Join(dir, "current", component, "bin", name)))
	return []byte(b.String())
}

// onPath puts the install's programs first on PATH.
func onPath(b *strings.Builder, bin string) {
	fmt.Fprintf(b, "PATH=%s:$PATH\nexport PATH\n", quote(bin))
}

// explorerStore names Centurion's store beside the database Explorer reads,
// found as the launcher in Explorer's archive finds it. Not every archive's
// launcher sets the store itself.
const explorerStore = `if [ -z "${EXPLORER_CENTURION_STORE:-}" ]; then
	if [ -n "${CENTURION_STORE:-}" ]; then
		case $CENTURION_STORE in
		/*) EXPLORER_CENTURION_STORE=$CENTURION_STORE ;;
		*) EXPLORER_CENTURION_STORE=$PWD/$CENTURION_STORE ;;
		esac
	else
		database=${EXPLORER_CENTURION_DATABASE:-}
		if [ -z "$database" ] && [ -n "${CENTURION_DATABASE:-}" ]; then
			case $CENTURION_DATABASE in
			/*) database=$CENTURION_DATABASE ;;
			*) database=$PWD/$CENTURION_DATABASE ;;
			esac
		fi
		if [ -z "$database" ]; then
			database=$(awk '
				/^[[:space:]]*\[/ { s = $0; sub(/#.*$/, "", s); gsub(/[[:space:]\[\]]/, "", s); next }
				s == "daemon" && /^[[:space:]]*database[[:space:]]*=[[:space:]]*"/ {
					sub(/^[^"]*"/, ""); sub(/".*$/, ""); print; exit
				}
			' "$CENTURION_HOME/config.toml" 2>/dev/null || true)
			case $database in
			"") database=$CENTURION_HOME/data/centurion.db ;;
			/*) ;;
			*) database=$CENTURION_HOME/$database ;;
			esac
		fi
		stem=${database##*/}
		case $stem in
		?*.*) stem=${stem%.*} ;;
		esac
		EXPLORER_CENTURION_STORE=${database%/*}/$stem-store.db
	fi
fi
export EXPLORER_CENTURION_STORE
`

// viewerSocket gives a viewer a control socket in run, named for the
// process ID it will have, so that lgs ps and stop can reach it. Forma
// listens only for serve. A socket path the system cannot open is not set:
// the viewer would not start.
func viewerSocket(b *strings.Builder, run, name string) {
	prefix, only := "", ""
	switch name {
	case "forma":
		prefix, only = service.FormaPrefix, ` && [ "${1:-}" = serve ]`
	case "centurion-explorer":
		prefix = service.ExplorerPrefix
	case "planar-explorer":
		prefix = service.PlanarPrefix
	default:
		return
	}
	if !service.SocketsFit(run) {
		return
	}
	socket := quote(run+"/"+prefix) + `$$.sock`
	fmt.Fprintf(b, "if [ -z \"${CTRN_CONTROL:-}\" ]%s && (umask 077 && mkdir -p %s); then\n", only, quote(run))
	fmt.Fprintf(b, "\trm -f %s\n\tCTRN_CONTROL=%s\n\texport CTRN_CONTROL\nfi\n", socket, socket)
}

// quote makes s one word of a POSIX shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// regular reads p when it is a regular file, not a link or a directory.
func regular(p string) ([]byte, fs.FileMode, bool) {
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() {
		return nil, 0, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, 0, false
	}
	return data, st.Mode().Perm(), true
}
