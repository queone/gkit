# gkit History

One section per release, newest first: what the release added, changed, removed, or deferred in the product, its design, and its code, and why. Governance, toolchain, and release mechanics stay in `CHANGELOG.md` and git. Settled design is in `arch.md`. Search it to learn why a release changed the product.

## v0.103.2

Changed:
- The shared project files now come from `gavel` v0.16.0, and the guides moved from `govna/` to `gavel/`.
- `arch.md` and `.gitignore` no longer name the old folder or the old framework. No utility changed.

Risks:
- One check runs only after the release: the release tag must hold the old names in no file other than
  `history.md` and `CHANGELOG.md`.

## v0.103.0

Added:
- `nodgate`, a command-line gate over `approval` for callers not written in Go, such as a Claude Code or Codex hook.
- `nodgate` builds the request from its flags, asks nod under a deadline equal to the request's expiry,
  checks the signature against this Mac's pinned public key, and records the nonce.
- `nodgate` reads `$XDG_CONFIG_HOME/nodgate/nod.pem` and `$XDG_STATE_HOME/nodgate/nonces` by default.
- `NonceDir.Prepare` checks the nonce folder before nod asks the person, so a bad folder never wastes an approval.

Changed:
- `Ask(ctx, nodPath, req)` drops its key-file parameter, because nod v0.3.0 keeps its key in the keychain.
- The trust warning now says a signature proves Touch ID for the request's headline,
  not that the person read the target.
- `NonceDir` refuses a folder its owner cannot write or search.
- `Use` refuses an approval that expired before its nonce record was created,
  so a record that another process pruned cannot let an approval be used again.
- `Ask` reads only a regular signature file of at most 4 KiB, and reports a nod that cannot start as an error.

Decisions:
- `nodgate` exits 0 only on approval and 2 for every other outcome, because a Claude Code hook blocks only on exit 2.
- `nodgate` takes flags, not a JSON request on standard input.
- `-t` takes whole seconds from 1s to 15m, and the request's lifetime equals `-t`.
- `nodgate` stays, though no caller uses it yet, because Claude Code and Codex hooks can call it.

Risks:
- A hook-side gate stops an agent that errs, not one that attacks on purpose, since the agent keeps its credentials.
- Another user who can write a parent of a folder chosen with `-n` could replace the nonce folder (accepted).
- How Codex hooks treat exit codes is unchecked.
- Whether the Touch ID prompt closes when `nodgate`'s deadline ends is unchecked.

## v0.102.0

Added:
- `approval`, a public package that builds, asks for, and checks approval requests that nod signs after Touch ID or the login password.
- `NewRequest` and `Request.Bytes` build a request in nod's format v1 with a fresh 16-byte nonce.
- `Ask` runs `nod approve` under the caller's deadline and returns the signature.
- `Check` accepts only a valid signature over the canonical request, unexpired, that matches the expected action, repo,
  target, and scope, with an unused nonce.
- `NonceDir` records each used nonce as one file in a folder the caller names.
- `approval/testdata` holds nod v0.2.0's six signed test vectors.

Deferred:
- Trusting approvals, until nod binds its key to its code identity, which needs the Apple Developer Program.
- A command-line checker for guards not written in Go, such as mud's Python guard.

Decisions:
- nod owns the request format; gkit owns the production checker.
- `Check` also requires the repo to match, and refuses an `issued_at` more than 60 seconds ahead, as nod does.
- `Ask` needs a deadline, ignores nod's exit status, and denies when the deadline ends, even when nod wrote a signature.
- The caller names the nonce folder; `approval` has no default path.
- Each nonce record is named with the nonce's bytes in lowercase hex, because macOS file names ignore letter case.
- On macOS and Linux, `NonceDir` refuses a folder that group or other can write, or that another user owns.
- `NewRequest` takes a lifetime of 1 second to 15 minutes in whole seconds.

Risks:
- v1 approvals are not trusted authorization: any process that can read nod's key file can get a valid signature.
- A process running as the same user can delete nonce records and replay an approval.
- `Ask` is tested only with a fake nod, and the Windows build is not compiled by `./build.sh`.

## v0.101.2

Changed:
- `Merge` writes `%` as `%25` and `@` as `%40` in the target and host of a `target TARGET@HOST` conflict key,
  because two pairs, such as `a@b` on `c` and `a` on `b@c`, shared one key, so one choice settled both.
- `Conflict.Key` documents both key forms.

Decisions:
- A target and host without `%` or `@` keep the same key, so keys in use today do not change.

Risks:
- A caller that builds its own key from the target and host, such as macfit's `TARGET@HOST`, keeps the old ambiguity.

## v0.101.1

Changed:
- `CheckLastSave` returns `SaveInStore` for a save that a logged merge took in,
  because macfit and attune showed `last save here: lost` on that save's Mac after a merge.

Decisions:
- `LookupSave` still reads only the store's own save rows; `CheckLastSave` also reads `merged_saves`, as `Divergence` does.

## v0.101.0

Added:
- `certgen -c` writes only a private key and a CSR with no DNS name or placeholder fields,
  such as for a code-signing certificate.
- `certgen -e EMAIL` adds an email address to the subject, as Apple's Developer ID request expects.
- `certgen -s CSR_FILE` shows a CSR's subject, email, DNS names, and key, and checks its signature.
- `certgen -y` skips the confirmation prompt.

Changed:
- `certgen` goes to v2.3.0.
- `certgen` refuses to run when any output file exists, because a second run replaced the only key for an issued certificate.
- `certgen` removes the files it created when a later write fails.
- `certgen` refuses a common name that the system cannot use as a file name, such as one with `/`,
  because a name like `../escape` wrote files into another folder.

Deferred:
- Importing the key and issued certificate into the login keychain, until Apple can issue a certificate to test with.

Decisions:
- CSR mode is a `certgen` option, not a separate command.
- Windows rules also refuse `\ : * ? " < > |` and device names; macOS and Linux keep wildcard names such as `*.example.com`.

Risks:
- `certgen -c` still leaves the private key as an unencrypted file in the current folder until the keychain step exists.

## v0.100.0

Added:
- `(*Store).Merge` applies the changes a diverged copy, such as a sync conflict copy, made since the newest shared save.
- `lockbox` schema 5: `merged_saves` records each other-copy save that a merge save took in.
- `Side`, `Conflict`, `MergeResult`, `ErrConflicts`, and `ErrMerged` support the merge.

Changed:
- `Divergence` counts merged saves as held, so it reports nothing left to merge after a merge.
- `Save` refuses with `ErrUnrecorded` while merged saves wait for a logged save.
- Version 4, 3, 2, and 1 stores migrate to version 5 in memory on `Load`.

Decisions:
- A merge runs only on request; macfit and attune warn when they detect a split.
- One entry changed on both copies, or a target collision, is a conflict: nothing changes until the caller picks a side.
- `KeepOther` on a target collision turns the blocking store entry into a tombstone, which `Restore` can bring back.
- A purge on either copy wins whatever the choice, so purged content never returns through a merge.
- One merge save records the other copy's save ids; the log stays one straight line.
- A copy is merged once; `Merge` refuses it with `ErrMerged` if it gets saves afterwards.

Risks:
- A copy that split before either store recorded its first full-history save cannot merge; `Merge` returns `ErrNoHistory`.
- Tools on gkit v0.99.0 or earlier reject a schema 5 store with `ErrSchema`.

## v0.99.0

Added:
- `lockbox` schema 4: each version carries a `purged` flag.
- `Purge` erases the content and digest of every version of a removed entry, such as a leaked secret.
- `ErrPurged`: `Restore` returns it for a save whose content was purged, before it changes anything.

Changed:
- The next save after a purge rebuilds the store image with `VACUUM`,
  so freed database pages keep no purged bytes.
- Version 3, 2, and 1 stores migrate to version 4 in memory on `Load`.

Decisions:
- Purge keeps the entry's recorded states, so history still shows each change; purged content cannot return.
- Purge accepts only removed entries; for a live file, remove it, purge it, and add the clean file again.
- Confirmation and warnings belong in the macfit and attune purge commands, not in `lockbox`.

Risks:
- Conflict copies, backups, APFS local snapshots, and iCloud file versions still hold purged content.
- Paths and save messages stay in the store after a purge and can reveal what the content was.
- `AddVersion` still accepts a removed entry, so a caller can add content back to it.

## v0.98.0

Added:
- `lockbox` schema 3: each logged save records its parent save, Mac, user, action, message,
  and the state of each changed entry.
- `Saves`, `SaveEntries`, `EntryHistory`, `EntriesAt`, and `Restore` let a caller read history
  and return an entry to a recorded save.
- `Divergence` reports the newest shared save of two store copies and the saves only each copy holds.
- `AllEntries` lists removed entries with `Removed` set.

Changed:
- `SaveLogged` takes a `SaveInfo`, so each save can carry the reason for the change.
- The save log keeps every row; the 100-row limit is gone, because history needs every parent link.
- `RemoveEntry` keeps the entry as a tombstone with its versions, so `Restore` can bring it back.
- `Save` refuses with `ErrUnrecorded` while entry changes wait for a logged save.
- Version 1 and version 2 stores migrate in memory on `Load`;
  the first logged save after migration records every live entry.

Deferred:
- macfit and attune commands for log, diff, revert, and messages, to their own changes.
- Merging two diverged stores, until its conflict rules are settled.
- Touch ID approval of protected entries, until a spike shows an unsigned binary can require it.
- Purging a removed entry's content, such as a leaked secret.

Decisions:
- History lives in the existing SQLite store, not in an embedded Git repository.
- History covers content, mode, host, owner, renames, and removals.
- The change record extends the save log instead of adding a second log.
- `Restore` refuses with `ErrNoContent` when it would have to take content back out.

Risks:
- Builds on gkit v0.96.0 or earlier reject a schema 3 store with `ErrSchema`;
  every Mac needs upgraded macfit and attune first.
- macfit and attune must change their `SaveLogged` calls before they can build against this release.
- Removed entries keep their content in the store until a purge exists.

## v0.97.0

Added:
- `days DATE +N` prints the date N days after DATE, and `days DATE -N` prints the date N days before it.
- A bare N after DATE means +N, the same as with no date.

Changed:
- `days` goes to v1.4.0.
- A bad offset after a valid date now exits 1 with `days: bad offset`.

Decisions:
- The new form uses calendar-day math in UTC, so daylight saving time cannot shift the result.

Risks:
- Two arguments with a bad first date still print nothing and exit 0, as before.

## v0.96.2

Added:
- `spikes/lschan`, a test program that reads Wi-Fi scans from CoreWLAN through `purego`, built without cgo.
- Two recorded scan runs and `analyze.py`, which scores channel crowding from one run.

Deferred:
- lschan, a macOS tool that recommends Wi-Fi channel, width, and band, until its open decisions settle.
- Linux scans and periodic recommendations in lschan, until the first macOS version ships.

Decisions:
- lschan reads scans from CoreWLAN through `purego`, so it needs no cgo, no extra install, and no permission prompt.
- lschan scores channels by signal power weighted by spectrum overlap, the method that wifiscan uses.
- lschan recommends a move only when another channel wins by a clear margin, so scan noise does not move it.
- The test code is its own Go module, so the root `go.mod` gains no `purego` dependency and `./build.sh` skips it.

Risks:
- Without Location permission, CoreWLAN returns no network names or router addresses.
- So lschan cannot tell the user's own radios from a neighbor's radios, and can count them as interference.
- One fresh scan takes about 11 s, and a scan right after another returns a stale cache.
- `./build.sh` does not build, vet, or test the test code.

## v0.96.0

Changed:
- `update` records the running version in a new `current` field of its cache file.
- `update` treats a cache from an older version as empty, because a pre-upgrade cache reported an old release as the latest.
- `update` treats a cache with a missing or invalid `current` as empty.
- README and arch.md state that the update check also runs once after an upgrade.

Decisions:
- A cache from the same or a newer version stays in use, because the newest proxy release does not depend on the asker.

Risks:
- gkit utilities on different versions share one cache, so the newer one can ask the proxy once more per interval.
- Each existing cache file without `current` costs one extra proxy request.
