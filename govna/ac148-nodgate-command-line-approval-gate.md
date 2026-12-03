# AC148 nodgate lets any guard require nod approval from the command line

## Summary

Add `nodgate`, a gkit utility that wraps the `approval` package for callers not written in Go, such as mud's Python agent guard.
One command builds the approval request from its flags, asks `nod` to sign it under a deadline, checks the signature against this Mac's pinned nod public key, records the nonce, and exits 0 only when the person approved.
Because `nodgate` builds the request itself, a caller cannot swap in a different request, and checking stays separate from signing.
Each Mac has its own nod key, so `nodgate` reads this Mac's pinned public key from a file and never asks nod for it.

This change follows nod's AC4 command line, which binds nod's key to nod's Developer ID-signed app: nod keeps no key file, so `nod approve` takes only the request and signature files.
`approval.Ask` drops its key-file parameter to match, and the trust warning in `approval`, `arch.md`, and `nodgate` follows nod AC4's: a signature proves that nod's signed app got Touch ID or the login password for the request's headline, not that the person read the target.
This AC ships only after nod AC4 ships, so the released command line and warning match the released nod; that release covers plan item IE19.

## In Scope

- `cmd/nodgate/main.go` (new), `nodgate` v0.1.0:
  - Usage: `nodgate [options] -a ACTION -r OWNER/NAME -s SCOPE -- TARGET`, with exactly one `TARGET`, the exact command or entry.
  - `-a, --action ACTION`: `run-command`, `release`, `read-secret`, or `write-secret`. Required.
  - `-r, --repo OWNER/NAME`: required.
  - `-s, --scope SCOPE`: a caller-defined value, such as a hook session id. Required.
  - `-R, --reason TEXT`: the agent's stated reason, which nod shows labeled as the agent's. Optional.
  - `-t, --timeout DURATION`: how long to wait for approval, in Go duration form, such as `90s`. Default `120s`; whole seconds only, at least `1s` and at most `15m`. The request's lifetime equals the timeout, and `Ask`'s deadline is the request's `expires_at`, so the prompt and the request end at the same moment.
  - `-p, --pub FILE`: this Mac's pinned nod public key. Default `$XDG_CONFIG_HOME/nodgate/nod.pem`.
  - `-n, --nonces DIR`: the nonce folder. Default `$XDG_STATE_HOME/nodgate/nonces`.
  - `-x, --nod PATH`: the nod binary. Default `nod` on `PATH`.
  - An unset or empty `XDG_CONFIG_HOME` or `XDG_STATE_HOME` means `~/.config` or `~/.local/state`.
  - Flow: parse flags; build the request with `approval.NewRequest`; read and parse the public key; find nod; run `NonceDir.Prepare`; run `approval.Ask` with the deadline at `expires_at`; run `approval.Check` with the `NonceDir`.
  - Exit 0 and print `nodgate: approved` to standard error when `Check` accepts.
  - Exit 1 and print `nodgate: denied: <reason>` when the person declines, the deadline ends, nod writes no signature, or `Check` refuses.
  - Exit 2 and print `nodgate: <problem>` plus a fix for a usage or setup error: a missing or unknown flag, a missing or extra `TARGET`, an invalid field, a timeout out of range, a missing or invalid public key, nod not found, or a nonce folder that `NonceDir` refuses.
  - The help states the exit codes, the trust warning, and that `-t` must stay below the agent harness's hook timeout, which is 600 s by default in Claude Code and Codex, because a timed-out hook lets the tool run.
- `approval/ask.go`: `Ask(ctx, nodPath, req)` runs `nod approve <request-file> <signature-file>`; the key-file parameter is gone. Its other behavior is unchanged.
- `approval/ask_test.go`: the fake nod receives `approve`, the request file, and the signature path.
- `approval/approval.go`: the package doc's trust warning follows nod AC4's wording.
- `approval/nonce.go`: add `(NonceDir).Prepare() error`, which creates the folder with mode 0700 when absent and, on macOS and Linux, refuses an existing or new folder that group or other can write or that another user owns; `Use` calls `Prepare` instead of its own folder check, so one check serves both.
- `approval/approval_test.go`: `Prepare` tests, and the trust-warning check for the new wording.
- `cmd/nodgate/main_test.go` (new): the tests below. The test binary acts as a fake nod when an environment variable says so, and signs with a key the test makes.
- `cmd/nodgate/README.md` (new): what `nodgate` is for, setup (`scripts/bundle.sh` in the nod repo, then `nod key create` into the pinned file), and the help text.
- `README.md`: add `nodgate` to the utility list.
- `arch.md`: add `nodgate` to the `approval` description as its command-line gate, and replace the trust warning with nod AC4's wording.
- `plan.md`: delete IE19 and IE20.

## Out Of Scope

- Changing mud's guard, macfit entries, or nod.
- A JSON request on standard input.
- Deleting nod's `spikes/goverify`.

## Acceptance Tests

**AT1** [Automated] [Pre-release gate] — With a fake nod that signs the request file with the pinned key, `nodgate -a run-command -r example/app -s s1 -R why -- 'make test'` exits 0, prints `nodgate: approved`, and records one nonce in the nonce folder.

**AT2** [Automated] [Pre-release gate] — The request file the fake nod receives holds `action`, `repo`, `scope`, `reason`, and `target` equal to the flags and `TARGET`, and `expires_at` exactly `-t` after `issued_at`. The fake nod receives exactly `approve`, the request file, and a signature path. `approval.Ask`'s own fake nod receives the same three arguments.

**AT3** [Automated] [Pre-release gate] — `nodgate` exits 1 with `nodgate: denied:` when the fake nod writes no signature, signs with another key, signs a request with a different `target`, or sleeps past `-t 1s`; the last case returns within 3 seconds of starting. No denial records a nonce.

**AT4** [Automated] [Pre-release gate] — `nodgate` exits 2 and runs no nod for each of these: a missing `-a`, `-r`, or `-s`; an unknown flag, including `-k`; an unknown action; a repo without a slash; no `TARGET`; two `TARGET`s; `-t 0s`; `-t 1500ms`; `-t 16m`; a missing public key file; a public key file that is not a P-256 key; a `-x` path that does not exist; and, except on Windows, a nonce folder with mode 0770.

**AT5** [Automated] [Pre-release gate] — With `XDG_CONFIG_HOME` and `XDG_STATE_HOME` set to temporary folders, `nodgate` reads `nodgate/nod.pem` and records the nonce under `nodgate/nonces` in them. With both unset and `HOME` set to a temporary folder, it uses `.config` and `.local/state` under it. `-p` and `-n` override each default.

**AT6** [Automated] [Pre-release gate] — Except on Windows, `NonceDir.Prepare` creates a missing folder with mode 0700, accepts an existing 0700 folder, and refuses existing folders with mode 0770 and 0702 with an error that says `chmod 700`; `Use` on a 0770 folder returns the same refusal and records nothing.

**AT7** [Automated] [Pre-release gate] — `nodgate -h` lists every flag above, the three exit codes, the trust warning (`headline`), and the hook-timeout advice; `./build.sh` checks that `cmd/nodgate/README.md` holds the same help text. `rg -n 'headline' approval/approval.go arch.md` finds the new warning, and `rg -n 'key file' -g '!*_test.go' approval/ arch.md cmd/nodgate/` finds nothing.

**AT8** [Manual] [Pre-release gate] — After nod AC4 ships and `scripts/bundle.sh` has installed the signed `nod.app`, with `~/.config/nodgate` created and no file at `~/.config/nodgate/nod.pem`: `nod key create > ~/.config/nodgate/nod.pem`, then `nodgate -a run-command -r queone/gkit -s test -- 'echo hi'`. Approving with Touch ID exits 0; cancelling exits 1; a run with `-t 10s` that nobody answers exits 1 after about 10 seconds.

**AT9** [Automated] [Pre-release gate] — `./build.sh` passes.

## Status

`IN PROGRESS` — Implement complete; AT8 and Ratify wait for nod AC4 to ship.
