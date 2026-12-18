# Releasing forgectl

The full release recipe — goreleaser config, GitHub App auth, quarantine postflight, cask wiring — lives in the personal skill:

```
releasing-to-homebrew-tap
```

Load it in any Claude Code session with `/releasing-to-homebrew-tap` or via the Skill tool.

## How a release ships

Releases are driven by [Release Please](https://github.com/googleapis/release-please) reading Conventional Commits — there is no manual tag step.

1. Every push to `main` runs `.github/workflows/release-please.yml`, which opens or
   updates a standing release PR titled `chore(main): release X.Y.Z`. The PR body
   lists every Conventional Commit since the last release.
2. Merging that PR updates `CHANGELOG.md` and bumps
   `.release-please-manifest.json` — it does **not** tag or publish anything.
3. That manifest bump triggers `.github/workflows/auto-tag.yml`, which reads the
   new version out of `.release-please-manifest.json`, pushes the `vX.Y.Z` tag,
   and flips the release PR's `autorelease: pending` label to
   `autorelease: tagged`. It tags only when the pushed commit is the Forge
   Bellows App's own merge of its release PR: its `gate` job checks, by
   account login, that `artificer-forge-bellows[bot]` opened and merged a PR
   with the exact title and that the PR merged as this commit. The nightly
   `ship.yml` gate is that merge. A bump that reaches `main` any other way (a
   hand merge, a PR that edits the manifest) is left untagged with a notice;
   see "An ungated bump" below.
4. The pushed tag triggers `.github/workflows/release.yml`. Its first job,
   `verify`, fails closed unless the tagged commit is on `main` and the CI
   workflow's `push` run for that commit succeeded. Only then does it run
   `goreleaser release --clean` — builds all targets, signs the macOS bless
   helper, cuts the GitHub Release, and pushes the Homebrew cask to
   `cameronsjo/homebrew-tap/Casks/forgectl.rb`.

`release-please-config.json` sets `skip-github-release: true`, which is what hands
tagging off to `auto-tag.yml` instead of letting release-please tag directly —
this keeps the GoReleaser pipeline untouched, since a hand-pushed tag would fire
`release.yml` exactly the same way.

## Manual tagging is forbidden

Do not run `git tag vX.Y.Z && git push origin vX.Y.Z` by hand, even as a break-glass
option. A manually pushed tag does trigger `release.yml` and produces a working
build — that's exactly what makes it dangerous. It desyncs
`.release-please-manifest.json` from the tag that was actually shipped, and it
never flips the release PR's `autorelease: pending` label.

`auto-tag.yml` documents the resulting wedge directly (lines ~12-17): with
`skip-github-release: true`, release-please's own label flip is skipped too, so a
release PR that never gets tagged through the normal path stays
`autorelease: pending` forever. Every subsequent `release-please` run then aborts
with "There are untagged, merged release PRs outstanding" — inside an otherwise
green job — and no new release PR is ever opened again. Recovering from a
hand-pushed tag means manually reconciling the manifest and the PR label; avoid
creating the wedge in the first place by always releasing through the ship
gate's merge of the release PR. Merging the release PR by hand wedges it too;
see "An ungated bump" below.

The `v*` tag ruleset now enforces this: only the Forge Bellows App can create,
update, or delete a `v*` tag, so a hand-pushed tag is refused.

## An ungated bump

If the release PR is merged by hand, or another PR edits
`.release-please-manifest.json`, `auto-tag.yml` does not tag and logs a
notice. Nothing is released, and a hand-merged release PR stays
`autorelease: pending`, which wedges release-please as described above.

To recover (first run 2026-09-30, #887 → #900 → #902):

1. Remove the `autorelease: pending` label from the hand-merged release PR.
   Do this first: release-please runs on the revert's push to `main`, and while
   the label is still there it logs `There are untagged, merged release PRs
   outstanding - aborting` and opens nothing. If that happens anyway, re-run
   that Release Please run (`gh run rerun <id>`) once the label is gone.
2. Revert the bump commit on `main` through a normal PR. Its `lint` job fails
   the CHANGELOG ownership check by design, because the revert removes the
   release's CHANGELOG section and only the release bot may edit that file.
   That failure is expected; `main` requires no status checks, so the revert
   can still merge.
3. release-please reopens the release PR. Once its CI is green, let the nightly
   gate merge it, or run it now with
   `gh workflow run ship.yml -R cameronsjo/forgectl -f dry_run=false`. The
   gate's merge is what `auto-tag.yml` tags.

## Release notes

`CHANGELOG.md` is release-please-owned and CI-enforced
(`scripts/check-changelog-owner.sh`) — never hand-edit it in a feature or fix
branch, and never add an `[Unreleased]` section.

For a consumer-visible change that needs richer prose than the squash commit
title, put a `BEGIN_COMMIT_OVERRIDE` / `END_COMMIT_OVERRIDE` block in the PR body
before merge:

```text
BEGIN_COMMIT_OVERRIDE
fix(scope): describe the consumer-visible change
END_COMMIT_OVERRIDE
```

Release Please reads that block from the merged squash PR and generates the
versioned changelog entry from it. See `AGENTS.md` for the full contract.

## macOS signing and notarization

The `goreleaser` job in `release.yml` signs and notarizes the darwin
`forgectl` binaries and `forgectl-bless-helper`. Each stage stays dormant
until its secrets exist, all in the repo's `signing` environment:

| Secret                       | Stage    | Value                                    |
| ---------------------------- | -------- | ---------------------------------------- |
| `APPLE_CERTIFICATE_P12`      | signing  | base64 of the Developer ID `.p12`        |
| `APPLE_CERTIFICATE_PASSWORD` | signing  | the `.p12` export password               |
| `APPLE_TEAM_ID`              | signing  | Team ID (arms the goreleaser codesign)   |
| `APPLE_API_KEY_P8`           | notarize | full text of `AuthKey_<KEYID>.p8`        |
| `APPLE_API_KEY_ID`           | notarize | the key's Key ID                         |
| `APPLE_API_ISSUER_ID`        | notarize | the account's Issuer ID (a UUID)         |

- **Signing** (`APPLE_CERTIFICATE_P12` set): the helper is signed in the
  workflow and `forgectl` by the darwin build's goreleaser post-hook, both
  with the hardened runtime and a secure timestamp. Without the cert both are
  ad-hoc signed, and the Team ID pin check fails the release.
- **Notarization** (any `APPLE_API_*` secret set): `scripts/notarize-macos.sh`
  zips each signed binary, submits it with `xcrun notarytool submit --wait`,
  and fails the release unless the status is `Accepted`, printing the notary
  log on a rejection. The helper is notarized in its own step; each
  `forgectl` binary in a second goreleaser post-hook, after codesign. All of
  this runs before goreleaser publishes, so a failed notarization leaves no
  GitHub Release and no cask: fix the cause and re-run the failed `Release`
  run for the same tag. A partial set of `APPLE_API_*` secrets, or notary
  secrets without the signing cert, fails the job at `Write notary API key`.
- The `.p8` is written only to `$RUNNER_TEMP/notary/` (mode 600) and removed
  by `Delete notary API key` whether or not the release succeeded.
- A bare Mach-O binary cannot be stapled, so the ticket stays with Apple and
  Gatekeeper looks it up online at first launch. The cask's
  quarantine-strip `postflight_steps` stays for that reason and for releases
  built before notarization was armed.

Notarization uses `xcrun notarytool` rather than goreleaser's `notarize:`
block: that block signs through its own signer (quill) instead of the
keychain `codesign` flow above, and it cannot reach the bless helper, which
is built outside goreleaser.

### Arm notarization (one-time, operator)

1. In [App Store Connect → Users and Access → Integrations → App Store Connect
   API](https://appstoreconnect.apple.com/access/integrations/api), sign in as
   the Account Holder or an Admin of the team that owns the Developer ID
   certificate (Team ID `5H883FMW6H`). Request access first if the page asks.
2. Under **Team Keys**, click **+** (Generate API Key). Name it
   `forgectl-notary` and give it the **Developer** role, which is enough to
   submit to the notary service.
3. Copy the **Issuer ID** shown above the key list and the new key's
   **Key ID**.
4. Click **Download** on the key. Apple allows a single download, so keep the
   `AuthKey_<KEYID>.p8` file in a password manager.
5. Add the three secrets to the `signing` environment, from the directory
   holding the file:

   ```bash
   gh secret set APPLE_API_KEY_P8 -R cameronsjo/forgectl --env signing < AuthKey_<KEYID>.p8
   gh secret set APPLE_API_KEY_ID -R cameronsjo/forgectl --env signing --body '<KEYID>'
   gh secret set APPLE_API_ISSUER_ID -R cameronsjo/forgectl --env signing --body '<ISSUER-ID>'
   ```

6. Delete the local `.p8` once it is stored. The next release notarizes. To
   confirm, install it and run
   `spctl -a -vv "$(brew --prefix)/bin/forgectl"`; it should report
   `source=Notarized Developer ID` instead of
   `rejected (Unnotarized Developer ID)`.

To disarm, delete all three `APPLE_API_*` secrets; deleting only some fails
the next release on purpose.

## Verify a release build locally

mise installs `goreleaser` but not Go: you need a `go` on `PATH` at least as
new as `go.mod`'s `go` line (`brew install go` works).

```bash
mise exec -- goreleaser check
mise exec -- goreleaser release --snapshot --clean --skip=publish
cat dist/homebrew/Casks/forgectl.rb
```

A clean `check` plus a snapshot that writes `dist/homebrew/Casks/forgectl.rb`
means the next tag will build cleanly. This only proves the build works locally
— it does not ship anything. Merge the release PR to actually release.
