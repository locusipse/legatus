#!/bin/sh
# planar-explorer: start Planar Explorer with the Node.js runtime that ships
# beside it. Installed by build-planar-explorer.sh as bin/planar-explorer.
# Arguments are the page's own. It finds planar and forma as its README says.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
exec "$root/node/bin/node" --require "$root/control.cjs" "$root/app/dist/src/main.js" "$@"
