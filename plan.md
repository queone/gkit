# gkit Plan

## Ideas To Explore

Ideas captured for future reference. [`govna/development-cycle.md`](govna/development-cycle.md) `## Notes` holds the
rules for these items.

### Deferred

### Open

- IE4: Probe with ICMP in lslan on Windows, which has no unprivileged ICMP socket, so it currently falls back to
  TCP-only probing there.

- IE9: Make mdv links and images work in browsers that refuse `file://` URLs from a local page, such as DuckDuckGo. mdv
  sets `<base href="file:///<source-dir>/">`, so every relative link and image resolves to a `file://` URL. Options:
  open pages in a chosen browser that allows `file://` (a flag or config file; `open -a NAME` on macOS), keeping the
  default browser when unset; inline local images as `data:` URIs; render linked local `.md` files as sibling pages;
  serve pages from a loopback-only server, which would drop mdv's no-server promise.

- IE10: Add lschan, a macOS tool that ranks Wi-Fi channels by how crowded they are, modeled on wifiscan
  (github.com/lucasdaddiego/wifiscan) and named to pair with lslan. Read scans from CoreWLAN through purego, so the
  build needs no cgo. A test on macOS 27 returned signal in dBm, channel, width, and band for every nearby network
  without Location permission, sudo, or a prompt, but no names, router addresses, or information elements, so no load
  reports. The test code and its recorded scans live in `spikes/lschan`, a separate Go module that the build ignores.
  Score each channel by signal power weighted by spectrum overlap, as wifiscan does, and recommend a move only when
  another channel beats the current one by a clear margin, such as 6 dB; otherwise say to stay. Ship macOS only first.
  One fresh scan takes about 11 s; a scan right after another returns a stale cache, and a 10 s gap gave fresh results.
  Open decisions: skip the connected router automatically and offer a flag to skip more channels, since lschan cannot
  tell the user's other radios from a neighbor's (recommended), or show the per-channel view with no recommendation;
  default to 1 scan with a flag for more (recommended), or keep the earlier plan of averaging 3 scans, about 55 s.

- IE11: Scan Wi-Fi on Linux in lschan, which reads scans only through macOS CoreWLAN, with a Linux source such as
  `nmcli` or nl80211.

- IE12: Make lschan a periodic recommender: run it on a schedule, such as from a per-user launchd agent, log every scan,
  and recommend router settings for least interference, covering channel, channel width, and band. Base each
  recommendation on scans across hours and days, so a busy hour or one neighbor's channel change does not move it, and
  recommend a change only when it beats the current setup by a clear margin and holds over days. Test first whether
  CoreWLAN scans from a launchd agent; macwifi-cli reports that its scans fail from a system-wide launchd daemon. Open
  decision: whether the first lschan version already recommends width and band, or only channel.

- IE13: Add a Bluetooth equivalent of lschan that shows how crowded nearby Bluetooth traffic is. Open decision: what it
  measures and recommends, because Bluetooth hops across channels on its own and gives the user no channel to choose.

- IE14: Add a tool that manages macOS `defaults` settings, such as the Shift-Cmd-4 screen-capture keys that
  `scripts/mac_screencap.sh` hardcodes. Read the wanted settings from a file that lists domain, key, type, and value;
  apply them with `defaults write`; restart the process each domain needs, such as `SystemUIServer`; and report drift by
  reading only the listed keys. macfit cannot do this by syncing the plist file: macOS rewrites volatile keys, such as
  `last-selection`, on every capture, so the file drifts constantly; `cfprefsd` caches settings, so a written file may
  not apply; and binary plist diffs are unreadable. Also give screenshots hyphenated names, such as `screenshot-1.jpg`,
  by binding Shift-Cmd-4 to a command that runs `screencapture -i` with a name it picks itself: macOS builds each name
  from the format `%@ %@`, a space then a counter, in all 44 languages; the format lives on the sealed system volume;
  and no `defaults` key changes it. The custom command may lose the floating thumbnail preview. Open decisions: a
  standalone gkit tool or a macfit feature that stores the settings file; whether the tool replaces
  `scripts/mac_screencap.sh`; how to bind Shift-Cmd-4 to the custom command.

- IE15: Show colorized code in mdv pages: highlight fenced code blocks by language, and possibly render a source file,
  such as `main.go`, as a highlighted page. Options: highlight at render time in Go, such as with chroma through
  goldmark-highlighting, which adds a dependency but keeps pages free of scripts; or embed a browser highlighter, as mdv
  already embeds `mermaid.min.js`. Keep pages offline and serverless either way. Open decisions: fenced blocks only, or
  source files too; whether source-file support warrants renaming mdv to a short, more general name, and how to carry
  the old name, such as an alias or a release note.

- IE18: Let `certgen` finish a code-signing identity, such as the Apple Developer ID Application certificate that `nod`
  needs: `certgen -c` leaves the RSA 2048 private key as a PKCS #1 file in the current folder, while `codesign` needs
  that key in the login keychain. Add a step that imports the key and the issued certificate into the login keychain
  with `security import`, allowing `/usr/bin/codesign` to use the key (`-T`), checks that
  `security find-identity -v -p codesigning` lists the new identity, and then deletes the key file, so the key exists on
  disk only until the certificate arrives. Open decisions: whether to create the key directly in the keychain instead,
  which Go cannot do without cgo or a helper; whether an encrypted PKCS #8 key file is acceptable while waiting for the
  certificate. Until this ships, Keychain Access's Certificate Assistant makes such a CSR with the key already in the
  login keychain.

- IE19: Trust `approval` approvals once nod binds its key to its code identity, which needs the Apple Developer Program.
  Pin each Mac's bound nod public key in each caller, since a Secure Enclave key never leaves its Mac; drop the trust
  warning from `approval` and `arch.md`; add format v2 only if key binding changes the request format; delete nod's
  `spikes/goverify` once nod no longer needs it.

- IE20: Add a small command-line checker that wraps the `approval` package for callers not written in Go, such as mud's
  Python agent guard, so every guard can require nod approval while checking stays separate from signing. It builds the
  request, asks nod under a deadline shorter than the agent harness's hook timeout, checks the signature, request, and
  expected action, repo, target, and scope, records the nonce, and exits 0 only for a valid approval. Each Mac has its
  own nod key, so it checks against this Mac's public key. Wait until `approval` ships. Open decisions: its name; flags
  or a JSON request on standard input; where it reads each Mac's nod public key and its nonce folder, such as a
  host-bound macfit entry; exit codes and output that fit Claude Code and Codex hooks.
