# Cutting a release

Releases are built on the owner's Apple silicon Mac and published by hand.
**Build and publish only on the owner's go-ahead**; `release-doctor` and the
publishing dry run are safe at any time.

Status (2026-12-24): the scripts are tested with fake sources and stand-in
tools. No real build has run.

## Contents

| Repository | Release | Assets |
|---|---|---|
| centurion | its tag `vX.Y.Z` | `centurion-X.Y.Z-<platform>.tar.gz`: `bin/`, `share/`, and on macOS `lib/` |
| centurion-explorer | its tag | `centurion-explorer-X.Y.Z-<platform>.tar.gz`: `bin/`, `app/`, `node/` |
| planar-explorer | its tag | `planar-explorer-X.Y.Z-<platform>.tar.gz`: `bin/`, `app/`, `node/`, `control.cjs` |
| forma | its tag | `forma-X.Y.Z-<platform>.tar.gz`: `bin/forma` with Forma Explorer embedded |
| planar | its tag | `planar-X.Y.Z-<platform>.tar.gz`: `bin/planar` |
| legatus | `v<release>` | `release.txt`, `install.sh`, `lgts-<platform>`, `legatus-<release>-<platform>.tar.gz` (`share/legatus/workflows/`), `SHA256SUMS` |

## release.txt

```
format 1
release <name>
forma-explorer <version>
asset <component> <version> <platform> <owner/repo> <tag> <file> <sha256>
```

`release/manifest.sh` writes one `asset` line for each platform and each of the
five components above and one for `legatus`, whose archive holds no program.
`lgts` also installs a release without a `legatus` or a `planar-explorer` line,
as releases made before them are. Names
hold only letters, digits and `. _ + -`. `#` starts a comment line.
`SHA256SUMS` covers `release.txt`, `install.sh`, each `lgts-<platform>` and
the archives.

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
   HOME="$trial" "$trial/.legatus/bin/lgts" check
   ```

6. Publish:

   ```sh
   make release-publish RELEASE=...             # dry run
   make release-publish RELEASE=... PUBLISH=1
   ```

   It uploads each component's archives to the release of its tag, then
   creates the legatus release at this checkout's pushed commit. A published
   file is never replaced. `PRERELEASE=1` marks new releases as pre-releases.
