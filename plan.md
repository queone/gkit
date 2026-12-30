# gkit Plan

## Ideas To Explore

Highest IE number used: 25

### Deferred

- IE23: Make `dl` native Go, so it no longer needs yt-dlp and the Python it runs on. First
  survey what exists: Go ports of yt-dlp's extractors, site-specific libraries such as a
  YouTube-only one, and Go wrappers that still drive the yt-dlp binary. Judge each by its
  site coverage, upkeep, and how fast it follows site changes, which is yt-dlp's main
  strength. `dl` would still need ffmpeg to merge split video and audio streams. Open
  decisions: replace yt-dlp fully, use Go only for some sites and fall back to yt-dlp, or
  stay with yt-dlp.

- IE24: Make an iPhone app that does what `dl` does: take a video page's link, such as
  from the share sheet, and save the video as a file in Files or as an item in Photos.
  yt-dlp is Python and does not run on iOS as is, so extraction needs another route.
  Options: native Swift extraction for a few sites, a helper on a Mac or server that
  the phone calls, or a Shortcuts flow. App Store review may refuse an app that downloads
  other sites' videos. Open decisions: App Store or personal install only; where
  extraction runs; which sites it must support first.

### Open

- IE25: Open finding from the cleanup of tests that proved withdrawn behavior stays gone.
  `TestPackageDocCarriesTheTrustWarning` in `approval/approval_test.go` checks only for
  the word "headline", so it would pass if the trust warning went but the word stayed;
  check the warning's own sentence instead.

- IE4: Probe with ICMP in lslan on Windows, which has no unprivileged ICMP socket, so it
  currently falls back to TCP-only probing there.

- IE9: Make mdv links and images work in browsers that refuse `file://` URLs from a local
  page, such as DuckDuckGo. mdv sets `<base href="file:///<source-dir>/">`, so every
  relative link and image resolves to a `file://` URL. Options: open pages in a chosen
  browser that allows `file://` (a flag or config file; `open -a NAME` on macOS), keeping
  the default browser when unset; inline local images as `data:` URIs; render linked local
  `.md` files as sibling pages; serve pages from a loopback-only server, which would drop
  mdv's no-server promise.

- IE10: Add lschan, a macOS tool that ranks Wi-Fi channels by how crowded they are,
  modeled on wifiscan (github.com/lucasdaddiego/wifiscan) and named to pair with lslan.
  Read scans from CoreWLAN through purego, so the build needs no cgo. A test on macOS 27
  returned signal in dBm, channel, width, and band for every nearby network without
  Location permission, sudo, or a prompt, but no names, router addresses, or information
  elements, so no load reports. The test code and its recorded scans live in
  `spikes/lschan`, a separate Go module that the build ignores. Score each channel by
  signal power weighted by spectrum overlap, as wifiscan does, and recommend a move only
  when another channel beats the current one by a clear margin, such as 6 dB; otherwise
  say to stay. Ship macOS only first. One fresh scan takes about 11 s; a scan right after
  another returns a stale cache, and a 10 s gap gave fresh results. Open decisions: skip
  the connected router automatically and offer a flag to skip more channels, since lschan
  cannot tell the user's other radios from a neighbor's (recommended), or show the
  per-channel view with no recommendation; default to 1 scan with a flag for more
  (recommended), or keep the earlier plan of averaging 3 scans, about 55 s.

- IE11: Scan Wi-Fi on Linux in lschan, which reads scans only through macOS CoreWLAN, with
  a Linux source such as `nmcli` or nl80211.

- IE12: Make lschan a periodic recommender: run it on a schedule, such as from a per-user
  launchd agent, log every scan, and recommend router settings for least interference,
  covering channel, channel width, and band. Base each recommendation on scans across
  hours and days, so a busy hour or one neighbor's channel change does not move it, and
  recommend a change only when it beats the current setup by a clear margin and holds over
  days. Test first whether CoreWLAN scans from a launchd agent; macwifi-cli reports that
  its scans fail from a system-wide launchd daemon. Open decision: whether the first
  lschan version already recommends width and band, or only channel.

- IE13: Add a Bluetooth equivalent of lschan that shows how crowded nearby Bluetooth
  traffic is. Open decision: what it measures and recommends, because Bluetooth hops
  across channels on its own and gives the user no channel to choose.

- IE15: Show colorized code in mdv pages: highlight fenced code blocks by language, and
  possibly render a source file, such as `main.go`, as a highlighted page. Options:
  highlight at render time in Go, such as with chroma through goldmark-highlighting, which
  adds a dependency but keeps pages free of scripts; or embed a browser highlighter, as
  mdv already embeds `mermaid.min.js`. Keep pages offline and serverless either way. Open
  decisions: fenced blocks only, or source files too; whether source-file support warrants
  renaming mdv to a short, more general name, and how to carry the old name, such as an
  alias or a release note.

- IE18: Let `certgen` finish a code-signing identity, such as the Apple Developer ID
  Application certificate that `nod` needs: `certgen -c` leaves the RSA 2048 private key
  as a PKCS #1 file in the current folder, while `codesign` needs that key in the login
  keychain. Add a step that imports the key and the issued certificate into the login
  keychain with `security import`, allowing `/usr/bin/codesign` to use the key (`-T`),
  checks that `security find-identity -v -p codesigning` lists the new identity, and then
  deletes the key file, so the key exists on disk only until the certificate arrives. Open
  decisions: whether to create the key directly in the keychain instead, which Go cannot
  do without cgo or a helper; whether an encrypted PKCS #8 key file is acceptable while
  waiting for the certificate. Until this ships, Keychain Access's Certificate Assistant
  makes such a CSR with the key already in the login keychain.

- IE21: Make `certgen` name its files with underscores instead of spaces, such as
  `Jane_Doe.key` for the common name `Jane Doe`, because spaces in file names need quoting
  in every shell command. Keep the spaces in the certificate's subject. Open decisions:
  whether to replace other characters that need quoting, such as `'` or `&`; whether `-s`
  still reads an existing file whose name has spaces.

- IE22: Let `certgen` make keys other than its fixed RSA 2048, such as RSA 3072 or 4096,
  and possibly ECDSA P-256 or P-384, through a new flag. Keep RSA 2048 the default,
  because Apple's Developer ID certificates need it. Open decisions: which key types and
  sizes to allow; the flag's name and values; how `-s` shows the key type.
