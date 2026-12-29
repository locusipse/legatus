# Cutting a release

Releases are built on the owner's Apple silicon Mac and published by hand.
**Build and publish only on the owner's go-ahead**; `release-doctor` and the
publishing dry run are safe at any time.

Status (2026-12-29): releases 2027.1.0 and 2027.1.1 were built with these
scripts and installed from their folders on macOS and in Ubuntu 24.04
containers (x86-64 emulated) before publishing. For 2027.1.1 an update from
2027.1.0, and an approval answered on Centurion Explorer's page (with
`EXPLORER_ACTIONS=1`) and in `lgs follow`, were tried there too, with a workflow
that calls no model. It is a fix release: it reuses the other components'
archives of 2027.1.0, and its Explorer archives were built from the release
commit before its tag was pushed.

## Contents

| Repository | Release | Assets |
|---|---|---|
| centurion | its tag `vX.Y.Z` | `centurion-X.Y.Z-<platform>.tar.gz`: `bin/`, `share/`, and on macOS `lib/` |
| centurion-explorer | its tag | `centurion-explorer-X.Y.Z-<platform>.tar.gz`: `bin/`, `app/`, `node/` |
| planar-explorer | its tag | `planar-explorer-X.Y.Z-<platform>.tar.gz`: `bin/`, `app/`, `node/`, `control.cjs` |
| forma | its tag | `forma-X.Y.Z-<platform>.tar.gz`: `bin/forma` with Forma Explorer embedded |
| planar | its tag | `planar-X.Y.Z-<platform>.tar.gz`: `bin/planar` |
| legatus | `v<release>` | `release.txt`, `install.sh`, `lgs-<platform>`, `THIRD-PARTY-NOTICES.txt`, `legatus-<release>-<platform>.tar.gz` (`share/legatus/workflows/`, `share/legatus/plugins/legatus/` with `share/legatus/.claude-plugin/marketplace.json`, and `share/legatus/THIRD-PARTY-NOTICES.txt`), `SHA256SUMS` |

## Licence notices

`release/notices.sh` writes `THIRD-PARTY-NOTICES.txt`, the licences of the
third-party code in `lgs`, when `make dist-workflows` packs the `legatus`
archive, and the installer puts it in `share/legatus/`. It takes the Go
licences from the toolchain that builds, each module's licence from `vendor/`,
and the texts for Unicode, SQLite and copied code, which no vendored file holds,
from [release/notices/](../release/notices). A module without a licence stops
it, and so does the test that runs it. After a change to the vendored modules,
check whether a new one holds code or data of someone else that its licence
file does not cover, and add the text to `release/notices/`.

`release/manifest.sh` writes the same file beside the `lgs-<platform>` assets,
which are downloaded alone.

These notices cover `lgs` only. A component's notices are made in its
repository, and its archive holds them when the tag has them; a build script
says when it has none:

| Component | Where they are |
|---|---|
| forma | `THIRD-PARTY-NOTICES.txt`, from Forma's `scripts/notices.sh` with the Forma Explorer page's. A Forma that has the script needs a viewer tag that writes its notices |
| planar | `THIRD-PARTY-NOTICES.txt`, which Planar's `make dist` writes |
| centurion-explorer | `app/dist/THIRD-PARTY-NOTICES.txt`, which its build writes, and a licence in each package of `app/node_modules` |
| centurion | `share/`, which `cmake --install` fills |
| planar-explorer | the Node.js licence in `node/`; it has no other third-party code |

## release.txt

```
format 1
release <name>
forma-explorer <version>
asset <component> <version> <platform> <owner/repo> <tag> <file> <sha256>
```

`release/manifest.sh` writes one `asset` line for each platform and each of the
five components above and one for `legatus`, whose archive holds no program.
`lgs` also installs a release without a `legatus` or a `planar-explorer` line,
as releases made before them are. Names
hold only letters, digits and `. _ + -`. `#` starts a comment line.
`SHA256SUMS` covers `release.txt`, `install.sh`, each `lgs-<platform>`,
`THIRD-PARTY-NOTICES.txt` and the archives.

## Steps

1. Tag each component in its repository and push the tags.
2. Check the machine; this builds nothing:

   ```sh
   make release-doctor CENTURION_TAG=... EXPLORER_TAG=... FORMA_TAG=... \
     FORMA_EXPLORER_TAG=... PLANAR_TAG=... PLANAR_EXPLORER_TAG=...
   ```

3. Build the Linux toolchain images once, and after a pin in
   [versions.env](../release/versions.env) changes: `make toolchain-image`.
4. Build into `build/dist/<release>/` with `make release RELEASE=...` and the
   six tags. Sources are cloned at their tags into `build/src/`.

   A rebuilt archive differs from one already published under the same name,
   and publishing refuses it. To reuse a published archive, download it into
   the folder, skip that `dist-` target and run `make release-manifest`. For
   Forma also write its viewer's version to `forma-explorer.version`.
5. Try it in a throwaway home:

   ```sh
   trial=$(mktemp -d)
   HOME="$trial" sh "build/dist/$RELEASE/install.sh" --from-dir "$PWD/build/dist/$RELEASE" --fresh
   HOME="$trial" "$trial/.legatus/bin/lgs" check
   ```

6. Publish:

   ```sh
   make release-publish RELEASE=...             # dry run
   make release-publish RELEASE=... PUBLISH=1
   ```

   It uploads each component's archives to the release of its tag, then
   creates the legatus release at this checkout's pushed commit. A published
   file is never replaced. `PRERELEASE=1` marks new releases as pre-releases.
