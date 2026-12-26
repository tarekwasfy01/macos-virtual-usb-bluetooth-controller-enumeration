# Notarized test build

The 0.1.0 speaker experiment was signed with Developer ID and accepted by
Apple's notarization service on 2026-12-26. The ticket was stapled and
validated locally; Gatekeeper reported `accepted` from `Notarized Developer
ID`.

The package contains the app, its Bluetooth helpers, and the virtual USB
controller host. It does not contain an AudioDriverKit extension or a local
TCC helper. Notarization confirms the submitted package's signing and security
checks. It does not confirm HFP microphone audio or compatibility beyond the
development Mac used for the A2DP measurement.

Submission ID: `c0165333-ed46-45c8-9933-a7b7d62a74a0`

The stapled archive's SHA-256 is
`9169b539276ed414898aa09a5e4cc4554b4fb41a5acfb4ce45f777ff461e1648`.
The public download is attached to the GitHub release for this version.

## Rebuild

Keep the Developer ID provisioning profile and signing identity outside Git.
Build without an audio driver:

```sh
macos/Build-Mac-Virtual-Cables.sh \
  DEVELOPER_ID_CERTIFICATE_SHA1 \
  /path/to/Virtual-Audio-Cables-Bluetooth-App-Developer-ID.provisionprofile
```

Check the signed app and create an archive with
`tools/Prepare-Notarization.sh`. Submit using `xcrun notarytool`, staple with
`xcrun stapler`, then run `xcrun stapler validate` and `spctl --assess`.
