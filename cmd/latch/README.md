## latch
Hold an agent's protected commands until the person approves them with Touch ID.

### Why
A coding agent runs shell commands for you, and some scripts cost too much to run by mistake, such as one that releases to a live site.
An agent's own permission rules match text, so a chain, a variable, a nested shell, or a link can carry a script past them.
`latch` reads each command with a real shell parser. When it finds a protected script, `latch` asks you for Touch ID or the login password through `nod`.
It also asks when it cannot tell what will run.

`latch` guards against an agent's mistake, not against an agent that works against you. It runs as your user, so such an agent could edit the policy or the hook, or run the same action another way.

### Setup
Each Mac has its own nod key, because a Secure Enclave key never leaves its Mac, and only nod's Developer ID-signed app can use it.
Once per Mac, install the signed app with `scripts/bundle.sh` in the nod repo, then create the key and pin its public key where `latch` reads it, `$XDG_CONFIG_HOME/nod/nod.pem`, by default `~/.config/nod/nod.pem`:

```text
mkdir -p "${XDG_CONFIG_HOME:-$HOME/.config}/nod"
nod key create > "${XDG_CONFIG_HOME:-$HOME/.config}/nod/nod.pem"
```

`nod key create` refuses when the key already exists, and the shell still leaves an empty `nod.pem`.
In that case, pin the existing key instead:

```text
nod key pub > "${XDG_CONFIG_HOME:-$HOME/.config}/nod/nod.pem"
```

`latch` records each used request under `$XDG_STATE_HOME/nod/nonces`, by default `~/.local/state/nod/nonces`, so an approval works once.

Then write a policy file in the repository, such as `.agents/latch.json`:

```json
{
  "version": 1,
  "repo": "owner/app",
  "scripts": [
    {
      "path": "../deploy/release.sh",
      "reason": "deploy/release.sh changes the live site",
      "read_only": [["status"], ["backup", "check"]]
    }
  ],
  "environment": [
    {"name": "APP_HOST"},
    {"prefix": "CLOUD_"},
    {"name": "CLOUD_PROFILE", "allow": "app"}
  ]
}
```

- `repo` is the name that nod's prompt shows.
- `scripts` lists each protected script, by its path from the policy file's folder, with the reason that `latch` shows when it blocks.
- `read_only` is optional. It lists the exact words after the script's path that need no approval. Use the script's own path, without assignments or other commands. Only a `timeout` prefix and safe trailing redirects are allowed.
- `environment` is optional. It lists the variables that make a read-only form need approval, by `name` or by `prefix`, because they could send the script somewhere else. A variable that holds its `allow` value does not count. A `name` entry decides before a `prefix` entry.

`latch` refuses a policy with an unknown, repeated, or misspelled field, and then blocks every command, so test each change with `-n`:

```text
latch -p .agents/latch.json -n -- "deploy/release.sh prod"
```

For Claude Code, add the hook to `.claude/settings.json`:

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "latch -p \"$CLAUDE_PROJECT_DIR/.agents/latch.json\" || exit 2",
            "timeout": 150,
            "onFailure": "block"
          }
        ]
      }
    ]
  }
}
```

For Codex, add it to `.codex/hooks.json`, then review and trust it with `/hooks`. Codex skips a new or changed hook until you trust it.

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "latch -p \"$(git rev-parse --show-toplevel)/.agents/latch.json\" || exit 2",
            "timeout": 150
          }
        ]
      }
    ]
  }
}
```

`|| exit 2` blocks the command when `latch` is missing from `PATH` or fails. Keep `timeout` well above `latch`'s own time, 100 seconds by default, because an agent can run the command when a hook times out.

### What needs approval
- Running a protected script, including through a shell or `source`. Its filename matches in any folder and any letter case.
- Giving a protected path to `ln`, `cp` or `mv`.
- Using a variable or other expansion where it could hide the command, script, wrapper options or shell command string.

`latch` checks links using the hook's starting folder and `PATH`. After `cd deploy`, it still catches
`./release.sh` by name. It can miss a link called `./run` in the new folder or flag one in the old folder.
It does not follow changes to folders or variables.

`latch` reads through `timeout`, `nohup`, `time`, `command`, `exec`, `nice` and `env`.
It reads up to three levels of `bash -c`, `sh -c` and `eval`. Deeper strings and `zsh` strings need approval.
It does not follow commands run by `sudo`, `xargs`, `find -exec` or other unlisted programs.
It also misses `trap` and `alias` strings, renamed copies and scripts read from standard input
such as `bash < deploy/release.sh`.

Approval leaves the agent's own rules in force. Refusal, timeout or a hook error blocks the command.
A request must fit on one line within 4096 bytes. If it does not fit, run the protected part separately.

### Usage

```text
latch v0.2.0
Hold an agent's protected commands until the person approves them with Touch ID
github.com/queone/gkit/tree/main/cmd/latch

Usage
  latch -p POLICY [-t DURATION]  Judge the shell command in the hook input on standard input
  latch -p POLICY -n -- COMMAND  Print what latch would do with COMMAND, and why

  Claude Code and Codex run latch as a PreToolUse hook before each shell command. When the command
  runs, links, copies, or moves a script that POLICY protects, or holds a part that latch cannot read
  for sure, latch asks the person for Touch ID, or the login password, through nod. With approval, and
  for every other command, it prints nothing, so the agent's own rules decide. Otherwise it blocks.

Options
  -p, --policy FILE       The repository's policy file, in JSON (required)
  -n, --dry-run           Judge the COMMAND after --, and never ask for approval
  -t, --timeout DURATION  The whole time latch may take, in whole seconds, 3s to 10m (default 100s)
  -v, --version           Print latch v0.2.0 and exit
  -h, -?, --help          Show this help and exit

  Keep -t below the hook's own timeout: an agent can run the command when a hook times out.

Exit
  0  latch answered: nothing on standard output, or the decision that blocks the command
  2  Blocked: latch was called wrongly or could not answer; with -n, latch would block COMMAND

Examples
  latch -p .agents/latch.json
  latch -p .agents/latch.json -n -- "deploy/release.sh prod"
```
