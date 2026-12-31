# gkit History

One section per release that made a decision or accepted a risk, newest first, with the reason for each. What a release changed is in `CHANGELOG.md` and git, and settled design is in `arch.md`. Search this file before you ask to reopen a decision.

The full text up to v0.103.3, with the blocks that some bullets here refer to, is in `git show v0.103.3:./history.md`, run from this folder.

## v0.112.0

Decisions:
- A `cmdgate` finding shows each word it cannot read as one-line shell text from the parser's
  printer, not `...`, so nod's box names the word that caused the stop.
- Use the printer, not source bytes, since bytes need each nested string's offsets; its spacing can
  differ from the command.
- Raise its own version to 0.6.1, since nothing new is accepted or refused.

## v0.111.0

Decisions:
- `cmdgate` asks nod with request format v2 and puts its finding in the signed `finding` field, so
  nod shows why it asked apart from the agent's words.
- Bind each signature to one format: the v2 prefix counts only for a strict, canonical v2 body, and a
  v2 body under the v1 prefix gives `ErrBadSignature`. Other results stay.
- Add no fallback to v1, since an older nod refuses v2 and `cmdgate` then blocks, which is safe.
- Raise its own version to 0.6.0, since its requests changed.

Risks:
- `cmdgate` needs nod v0.8.0 or later.
- `Request` gains a field, so an importer that builds it with an unkeyed literal must add one.

## v0.110.0

Decisions:
- A `cmdgate` policy can name one base with `extends` and guard what it guards under its own `repo`, so a
  folder of repositories gets its own label without a copy.
- One base, one level, and no override but `repo`, since several bases would need an order for clashing
  environment rules.
- Links in the policy's path and in `extends` resolve before each `..`, as the shell opens the file.
- Raise its own version to 0.5.0, since policies gained a field.

## v0.109.0

Decisions:
- Rename `command-approval-gate` to `cmdgate`, with no alias, because people still read a name that only
  agents run, and the long one reads poorly aloud.
- Raise its own version to 0.4.0, since its visible name changed again.
- A Project Rule now asks for utility names that say their purpose and read well aloud; longer only when
  people rarely type them.

Risks:
- A hook that still runs `latch` or `command-approval-gate` works only while that old binary stays
  installed.

## v0.108.0

Decisions:
- Rename `latch` to `command-approval-gate`, because the old name told only the approval half; agents run
  it from hooks, so length costs nothing. Keep no `latch` alias. (replaced in v0.109.0)
- Raise its own version to 0.3.0, since its visible name changed.

Risks:
- A hook that still runs `latch` works only while the old binary stays installed; a fresh install has none,
  so such a hook blocks every command until it moves.

## v0.107.0

Decisions:
- Rename `repoctl` to `rep`, because the short name is easier to type. Keep no `repoctl` alias; users
  delete the old binary by hand.

## v0.106.6

Decisions:
- The trust-warning test requires both warning sentences in the package doc, in full, so a weakened
  warning fails. Rewording either sentence needs a matching test update.

## v0.106.4

Decisions:
- Tests no longer prove that the removed `utl` dependency, the old `~/.smsrc` path and the old key-file
  wording stay gone, by gavel's test rule.

## v0.106.0

Decisions:
- When yt-dlp fails on a `103 Early Hints` reply, `dl` fetches the page in Go and retries once with
  its `og:video` link, because Go skips 1xx replies.
- Do not install `curl_cffi` into Homebrew's Python for yt-dlp, because each Python upgrade breaks it.
- The page fetch sends no browser cookies, to keep it small.

Risks:
- The retry cannot help on pages that need a login or that add the video link with JavaScript.
- Size caps cannot shrink a bare mp4 link, because yt-dlp reads no height from it.

## v0.105.0

Decisions:
- Retire `nodgate`, since no caller uses it; `latch` asks `nod` itself.
- Keep the pinned `nod` key and used-request records under `nod/` in the XDG config and state folders, so no
  folder names a retired tool.
- Move the files once, with no fallback to the old path, since this Mac was the only install.

Risks:
- Another Mac with a pinned key must move `nod.pem` and `nonces` by hand before `latch` can ask for approval there.

## v0.104.0

Decisions:
- Claude Code and Codex share one Go hook and one JSON policy per repository to keep rules consistent.
- Parse Bash with `mvdan.cc/sh/v3` because text matching misses nested commands.
- Share `nodgate`'s key and nonce records to reject repeated approvals. (replaced in v0.105.0)
- Ask once per command. Block failures and leave approved commands subject to agent rules.
- Limit read-only exemptions because arguments, redirects and environment variables can change the effect.

Risks:
- Filename matches can prompt for unrelated files. Fixed folder and `PATH` lookups can miss renamed links after shell state changes.
- Shell input, unlisted wrappers, renamed copies and other programs can hide actions from the parser.
- An agent can edit the hook or policy under its own account.

## v0.103.4

Decisions:
- Each top-level Go test calls `t.Parallel()`, or carries `//gavel:serial <reason>` when it changes
  process-wide state or shares an outside resource, because the gavel build fails a test with neither.
- A test that changes `os.Args` only in its child process stays serial, because the rule names `os.Args`.

Risks:
- The classifier followed helper functions but not methods, so a method that changes shared state can
  hide behind a parallel test; three race runs found none.

## v0.103.2

Risks:
- One check runs only after the release: the release tag must hold the old names in no file other than
  `history.md` and `CHANGELOG.md`.

## v0.103.0

Decisions:
- `nodgate` exits 0 only on approval and 2 for every other outcome, because a Claude Code hook blocks only on exit 2.
- `nodgate` takes flags, not a JSON request on standard input.
- `-t` takes whole seconds from 1s to 15m, and the request's lifetime equals `-t`.
- `nodgate` stays, though no caller uses it yet, because Claude Code and Codex hooks can call it. (replaced in v0.105.0)

Risks:
- A hook-side gate stops an agent that errs, not one that attacks on purpose, since the agent keeps its credentials.
- Another user who can write a parent of a folder chosen with `-n` could replace the nonce folder (accepted).
- How Codex hooks treat exit codes is unchecked.
- Whether the Touch ID prompt closes when `nodgate`'s deadline ends is unchecked.

## v0.102.0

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

Decisions:
- A target and host without `%` or `@` keep the same key, so keys in use today do not change.

Risks:
- A caller that builds its own key from the target and host, such as macfit's `TARGET@HOST`, keeps the old ambiguity.

## v0.101.1

Decisions:
- `LookupSave` still reads only the store's own save rows; `CheckLastSave` also reads `merged_saves`, as `Divergence` does.

## v0.101.0

Decisions:
- CSR mode is a `certgen` option, not a separate command.
- Windows rules also refuse `\ : * ? " < > |` and device names; macOS and Linux keep wildcard names such as `*.example.com`.

Risks:
- `certgen -c` still leaves the private key as an unencrypted file in the current folder until the keychain step exists.

## v0.100.0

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

Decisions:
- Purge keeps the entry's recorded states, so history still shows each change; purged content cannot return.
- Purge accepts only removed entries; for a live file, remove it, purge it, and add the clean file again.
- Confirmation and warnings belong in the macfit and attune purge commands, not in `lockbox`.

Risks:
- Conflict copies, backups, APFS local snapshots, and iCloud file versions still hold purged content.
- Paths and save messages stay in the store after a purge and can reveal what the content was.
- `AddVersion` still accepts a removed entry, so a caller can add content back to it.

## v0.98.0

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

Decisions:
- The new form uses calendar-day math in UTC, so daylight saving time cannot shift the result.

Risks:
- Two arguments with a bad first date still print nothing and exit 0, as before.

## v0.96.2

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

Decisions:
- A cache from the same or a newer version stays in use, because the newest proxy release does not depend on the asker.

Risks:
- gkit utilities on different versions share one cache, so the newer one can ask the proxy once more per interval.
- Each existing cache file without `current` costs one extra proxy request.
