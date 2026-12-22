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
2. Cameron approves that PR and does not merge it. `main` requires one approval,
   and the Forge Bellows App cannot approve its own PR. The next `ship.yml` run
   (nightly at 11:00 UTC, or dispatched by hand) then merges it. Without the
   approval, Ship passes its gate and fails at the merge with HTTP 405.
   An approval stays valid when later merges to `main` update the PR. The nightly
   run merges only while the repo variable `SHIP_NIGHTLY` is `on`; a run
   dispatched by hand ignores it.
3. Ship's merge updates `CHANGELOG.md` and bumps
   `.release-please-manifest.json` — it does **not** tag or publish anything.
4. That manifest bump triggers `.github/workflows/auto-tag.yml`, which reads the
   new version out of `.release-please-manifest.json`, pushes the `vX.Y.Z` tag,
   and flips the release PR's `autorelease: pending` label to
   `autorelease: tagged`. It tags only when the pushed commit is the Forge
   Bellows App's own merge of its release PR: its `gate` job checks, by
   account login, that `artificer-forge-bellows[bot]` opened and merged a PR
   with the exact title and that the PR merged as this commit. The nightly
   `ship.yml` gate is that merge. A bump that reaches `main` any other way (a
   hand merge, a PR that edits the manifest) is left untagged with a notice;
   see "An ungated bump" below.
5. The pushed tag triggers `.github/workflows/release.yml`. Its first job,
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
   That failure is expected; `lint` is not a required check on `main`, so the
   revert can still merge. The Auto Tag run on the revert's merge also fails, at
   `Flip the release PR label`, because the previous version is already tagged
   and has no release PR waiting. Its error says release-please will abort; once
   step 1 is done that is not true, and nothing needs fixing.
3. release-please reopens the release PR. Approve it, and once its CI is green,
   let the nightly gate merge it, or run it now with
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
| `APPLE_ID`                   | notarize | Apple ID email of the team's account     |
| `APPLE_APP_PASSWORD`         | notarize | app-specific password for that Apple ID  |

- **Signing** (`APPLE_CERTIFICATE_P12` set): the helper is signed in the
  workflow and `forgectl` by the darwin build's goreleaser post-hook, both
  with the hardened runtime and a secure timestamp. Without the cert both are
  ad-hoc signed, and the Team ID pin check fails the release.
- **Notarization** (`APPLE_ID` or `APPLE_APP_PASSWORD` set):
  `scripts/notarize-macos.sh` zips each signed binary, submits it with `xcrun notarytool submit --wait`,
  and fails the release unless the status is `Accepted`, printing the notary
  log on a rejection. The helper is notarized in its own step; each
  `forgectl` binary in a second goreleaser post-hook, after codesign. All of
  this runs before goreleaser publishes, so a failed notarization leaves no
  GitHub Release and no cask: fix the cause and re-run the failed `Release`
  run for the same tag. Only one of the two notary secrets, or notary secrets
  without the signing cert and `APPLE_TEAM_ID`, fails the job at
  `Configure notarytool credentials`.
- `Configure notarytool credentials` stores the Apple ID and password as a
  `notarytool` keychain profile (`forgectl-notary`) in the ephemeral
  signing keychain, never the login keychain. `Delete signing keychain`
  removes it with the certificate whether or not the release succeeded.
- A bare Mach-O binary cannot be stapled, so the ticket stays with Apple and
  Gatekeeper looks it up online at first launch. The cask's
  quarantine-strip `postflight_steps` stays for that reason and for releases
  built before notarization was armed.

Notarization uses `xcrun notarytool` rather than goreleaser's `notarize:`
block: that block signs through its own signer (quill) instead of the
keychain `codesign` flow above, and it cannot reach the bless helper, which
is built outside goreleaser.

### Arm notarization (one-time, operator)

Notarization signs in with an Apple ID and an app-specific password, the same
credential cadence-hooks and minute use. The password lives in the operator's
password manager; reuse it rather than generating a new one.

1. Find the Apple ID and app-specific password in the password manager. The
   Apple ID must belong to the team that owns the Developer ID certificate
   (Team ID `5H883FMW6H`). If no app-specific password exists, generate one at
   [account.apple.com → Sign-In and Security → App-Specific
   Passwords](https://account.apple.com/account/manage) and store it in the
   password manager first.
2. Add the two secrets to the `signing` environment. `gh secret set` without
   `--body` prompts for the value, so neither reaches shell history:

   ```bash
   gh secret set APPLE_ID -R cameronsjo/forgectl --env signing
   gh secret set APPLE_APP_PASSWORD -R cameronsjo/forgectl --env signing
   ```

3. The next release notarizes. To confirm, install it and run
   `spctl -a -vv "$(brew --prefix)/bin/forgectl"`; it should report
   `source=Notarized Developer ID` instead of
   `rejected (Unnotarized Developer ID)`.

To disarm, delete both secrets; deleting only one fails the next release on
purpose. Revoking the app-specific password disarms cadence-hooks and minute
too, so rotate it in all three repos at once.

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
— it does not ship anything. To release, approve the release PR and let Ship
merge it.
