#!/bin/sh
# Notarize one Developer-ID-signed macOS binary with Apple's notary service.
#
# Usage: scripts/notarize-macos.sh <path-to-signed-binary>
#
# Called by the release workflow for the bless helper and by the darwin build's
# goreleaser post-hook for each forgectl binary, after codesign.
#
# Dormant unless the release workflow armed it: with HAS_NOTARY unset or not
# "true" (local and snapshot builds, or a release with no notary secrets) it
# prints a skip line and exits 0. Once armed, every failure exits non-zero,
# which fails the release rather than shipping an unnotarized binary.
#
# Inputs (environment):
#   HAS_NOTARY               "true" arms notarization (set by release.yml)
#   NOTARY_PROFILE           notarytool keychain profile name (Apple ID plus
#                            app-specific password, stored by release.yml's
#                            "Configure notarytool credentials" step)
#   NOTARY_PROFILE_KEYCHAIN  path of the keychain holding that profile (the
#                            release workflow's ephemeral signing keychain)
#
# A bare Mach-O binary cannot be stapled, so the ticket lives with Apple and
# Gatekeeper fetches it online on first launch. The notary service accepts a
# zip, not a bare binary, so the binary is zipped for the upload only.
set -eu

bin="${1:?usage: notarize-macos.sh <signed-binary>}"

if [ "${HAS_NOTARY:-}" != "true" ]; then
  echo "notarize: skipped for $bin (notarization secrets not set)"
  exit 0
fi

: "${NOTARY_PROFILE:?HAS_NOTARY is true but NOTARY_PROFILE is unset}"
: "${NOTARY_PROFILE_KEYCHAIN:?HAS_NOTARY is true but NOTARY_PROFILE_KEYCHAIN is unset}"
[ -f "$NOTARY_PROFILE_KEYCHAIN" ] || { echo "notarize: no keychain at NOTARY_PROFILE_KEYCHAIN ($NOTARY_PROFILE_KEYCHAIN)" >&2; exit 1; }
[ -f "$bin" ] || { echo "notarize: no binary at $bin" >&2; exit 1; }

# Notarization requires a Developer ID signature with the hardened runtime and
# a secure timestamp. Check here so the error names the real cause instead of
# an opaque "Invalid" from the service several minutes later. The requirement
# demands an Apple-anchored certificate, so the linker's ad-hoc signature on a
# darwin/arm64 Go binary (which passes a plain --verify) is refused too.
codesign --verify --strict -R '=anchor apple generic' "$bin" || {
  echo "notarize: $bin has no valid Developer ID signature; notarization needs one" >&2
  exit 1
}

work="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/notarize.XXXXXX")"
trap 'rm -rf "$work"' EXIT
zip="$work/$(basename "$bin").zip"
out="$work/submit.json"

ditto -c -k --keepParent "$bin" "$zip"

echo "notarize: submitting $bin"
# --wait blocks until the service reaches a final status; the timeout keeps a
# stuck submission from holding the runner, and stays under the goreleaser
# --timeout in release.yml so this script's error, not goreleaser's deadline,
# reports a slow queue. A non-zero exit does not stop here: the submission id
# may still be in the output, and the log fetch below needs it.
submit_rc=0
xcrun notarytool submit "$zip" \
  --keychain-profile "$NOTARY_PROFILE" \
  --keychain "$NOTARY_PROFILE_KEYCHAIN" \
  --wait --timeout 40m \
  --output-format json > "$out" || submit_rc=$?

status="$(plutil -extract status raw -o - "$out" 2>/dev/null || echo unknown)"
id="$(plutil -extract id raw -o - "$out" 2>/dev/null || echo unknown)"
echo "notarize: $bin submission $id finished with status $status (notarytool exit $submit_rc)"

if [ "$submit_rc" -ne 0 ] || [ "$status" != "Accepted" ]; then
  [ "$status" != "unknown" ] || cat "$out" >&2 || true
  # The log names each rejected file and why (unsigned, no hardened runtime,
  # no timestamp, ...).
  if [ "$id" != "unknown" ]; then
    xcrun notarytool log "$id" \
      --keychain-profile "$NOTARY_PROFILE" \
      --keychain "$NOTARY_PROFILE_KEYCHAIN" >&2 || true
  fi
  echo "notarize: $bin was not accepted (status: $status, notarytool exit $submit_rc); failing the release" >&2
  exit 1
fi
