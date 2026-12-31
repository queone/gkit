# gkit Architecture

## Purpose

A collection of small CLI utilities written in Go.

## System Summary

Document the system's major components, boundaries, runtime flow, storage model, and external integrations here.

## Current Platform

- Go

## Major Components

- entrypoints and user-facing surfaces
- core domain or business logic
- storage, messaging, or state boundaries
- external integrations and trust boundaries
- `rep`: consolidated local Git repository management through `git` and scoped GitHub operations through `gh`
- `oidctok`: GitHub Actions job helper that fetches the job's OIDC token and exchanges it at the Microsoft identity platform for Resource Manager and Graph tokens over HTTPS with the standard library only; it keeps no local state and writes tokens only to the `GITHUB_ENV` file

## Core Files

- `AGENTS.md`: base governance contract
- `plan.md`: prioritized roadmap and approved direction
- `build.sh`: self-contained build, release-prep, and release tooling
- `gavel/ac-template.md`: acceptance-criteria template for new work
- `gavel/build-release.md`: build, test, and release rules

## Data And Control Flow

Describe the main request, job, or publish path from entrypoint to output.

## Architecture Notes

- record stable system decisions here
- prefer durable structure and interfaces over transient implementation detail
- `help`, `color`, `lockbox`, `update`, and `approval` are public packages: `help` and `color` serve gkit's utilities, and all five stay public because tools in other repos import them; `lockbox` has no importer inside gkit. `update` tells a program, at most once a day and once more after an upgrade, whether a newer release of its Go module exists on the module proxy; it makes a network request only when a caller asks, prints nothing, and never installs anything. The root `gkit` package builds `CHANGELOG.md` into every binary and reads the gkit release from its first version row, because release prep writes that row before the release compiles. `internal/notice` is the only `update` caller in gkit: every utility calls `notice.Show()` first in `main`, which checks the gkit module once a day into one shared cache and prints a one-line update hint to stderr only when stderr is a terminal. `help` renders every utility's help screen from a `help.Doc`: the three-line header (name and version, description, repository URL), capitalized bold-white section headings, aligned rows, and the two standard `Options` rows, so no utility colors or aligns help by hand. `lockbox` names no tool: each caller sets its own Keychain service, and every store file keeps the `MACFIT` format tag. Each logged save in a `lockbox` store names its parent save, Mac, user, action, and message, and records the state of every entry it changed; a removed entry stays as a tombstone with its versions, so `Restore` can return any entry to a recorded save, and `Divergence` reports where two copies of a store split. `Purge` erases the content of every version of a removed entry, keeps its recorded states, and rebuilds the image before the next save, so the saved file holds no purged bytes; `Restore` refuses purged content. `Merge` applies the changes a diverged copy, such as a sync conflict copy, made since the newest shared save; when one entry changed on both copies or a target collides, it changes nothing and lists conflicts until the caller picks `KeepThis` or `KeepOther` for each, a purge on either copy always wins, and the next logged save records the other copy's saves in `merged_saves` so `Divergence` counts them as held. `approval` builds, asks for, and checks approval requests that `nod`, the separate Swift approver, signs after Touch ID or the login password; nod owns the request formats (v1, `nod-request-v1`, and v2, `nod-request-v2`, which adds the caller's signed `finding`), and gkit owns this production checker. `Ask` runs `nod approve` and denies when the caller's deadline ends, and `Check` accepts only a valid signature over the canonical request, made with the prefix of the request's own format, unexpired, matching the expected action, repo, target, and scope, with a nonce that `NonceDir` has not recorded. A v1 signature proves that nod's signed app got Touch ID or the login password for the request's headline, which nod builds from the action and repo only; only code signed with the Director's Developer ID team and carrying nod's provisioning profile can use nod's key. It does not prove that the person read the target, because a caller can run `nod approve` itself and the request fields then print to that caller's terminal. `cmdgate` checks shell commands before Claude Code or Codex runs them. `internal/approve` holds `cmdgate`'s approval steps: load the pinned key from `$XDG_CONFIG_HOME/nod/nod.pem`, ask nod under a deadline, and check the answer against the used requests in `$XDG_STATE_HOME/nod/nonces`. `internal/numfmt` and `internal/vedit` stay private to gkit: `numfmt` is the single thousands-separator implementation, and `vedit` is the shared ffmpeg/ffprobe driver behind `vkeep`, `vdrop`, `vconv`, and `vshrink`.

## Behavior

`cmdgate` reads the hook's command as Bash with `mvdan.cc/sh/v3`. It checks every call against a
repository's JSON policy, including calls in substitutions and function bodies. It reads through
`timeout`, `nohup`, `time`, `command`, `exec`, `nice` and `env`, and up to three nested strings of
`bash -c`, `sh -c` or `eval`. It asks for deeper strings, `zsh` strings and words it cannot resolve
in command, script or option positions. Ordinary arguments alone need no approval.
Script checks include Bash startup files and the file after `source -p PATH`. Shells with
other syntax (`zsh`, `dash`, `ksh`, `csh` and `tcsh`) require approval for calls with options.

A protected filename matches anywhere, ignoring case, including as a literal operand of `ln`,
`cp` or `mv`. For links, the hook's initial folder resolves relative paths and its initial `PATH`
resolves bare commands. A shell script can come from either. Changes to folders and variables
can cause missed or extra link matches. Other programs, unlisted wrappers, `trap`, `alias` and
renamed copies can hide actions. A hostile agent running as the same user can edit the hook or policy.
When names coincide, the matched file supplies the reason. A missing script remains protected by name.
A policy can name one base with `extends` and guard what the base guards under its own `repo`;
the base must not extend another, and any fault in it blocks every command.

Only an exact read-only form at the protected path can pass without approval. It must stand
alone without assignments, apart from one `timeout` prefix and safe trailing redirects.
Environment rules can cancel the pass. Exact names take priority over the longest matching prefix.

`cmdgate` asks `nod` once for the whole command, in format v2: the agent's description is the
reason, and its findings, on one line, are the finding that nod v0.8.0 or later shows in its own
box. A finding shows each word `cmdgate` cannot read as one-line shell text, such as `$x`,
as the shell parser prints it back, so its spacing can differ from the command.
An older nod refuses v2, so the command is blocked. Approval or a harmless command leaves the agent's
rules in force. Refusals, errors and late answers block the command. The deadline covers input
and approval, with one second reserved to stop `nod` and reply. Input over 32 MiB is rejected.
Dry runs never start `nod`. Checking the setup can create the folder for used approval IDs.

`dl` retries once when yt-dlp fails with an `ERROR:` line holding `Unable to download webpage:
HTTP Error 103`. yt-dlp's `urllib` client takes a `103 Early Hints` reply as the final one. `dl`
then fetches the page with Go, which skips 1xx replies, and runs yt-dlp on the page's
`og:video:secure_url`, else `og:video`, with the same options. The fetch reads a scheme-less URL
as https, sends no browser cookies, follows redirects, accepts only a final 200 of at most 5 MiB,
and stops after 30s. It takes only an absolute http or https link. A failed fetch ends with the
first run's error, and a failed retry with its own; there is no third run. Caps cannot shrink a
bare mp4 link, because yt-dlp reads no height from it, so the format floor takes the only format.

## Product Direction

A collection of small CLI utilities written in Go. Each utility is a single-purpose, composable tool — installable as a standalone binary via `go install`. The repo prioritizes correctness, stability, and low-friction install/use over feature breadth.

## Conventions

- update this document when architecture or major workflow changes materially
- keep implementation detail in code and stable architecture here
