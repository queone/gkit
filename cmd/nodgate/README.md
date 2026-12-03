## nodgate
Ask for the person's approval through nod and check it before a protected action.

### Why
An agent guard, a release runner, or any script can require the person's Touch ID approval before an action, even when it is not written in Go.
`nodgate` builds the approval request itself, asks nod, the separate Touch ID approver, to sign it, and checks the signature against this Mac's pinned nod public key with gkit's `approval` package.
A caller acts only when `nodgate` exits 0.
Because `nodgate` builds the request, a caller cannot swap in a different one, and checking stays separate from signing.

An approval proves that nod's signed app got Touch ID or the login password for the request's headline, which nod builds from the action and repo. It does not prove that the person read the target: a caller can run `nod approve` itself, and the request fields then print to that caller's terminal.

### Setup
Each Mac has its own nod key, because a Secure Enclave key never leaves its Mac, and only nod's Developer ID-signed app can use it.
Once per Mac, install the signed app with `scripts/bundle.sh` in the nod repo, then create the key and pin its public key where `nodgate` reads it:

```text
mkdir -p ~/.config/nodgate
nod key create > ~/.config/nodgate/nod.pem
```

### Usage

```text
nodgate v0.1.0
Ask for the person's approval through nod and check it before a protected action
github.com/queone/gkit/tree/main/cmd/nodgate

Usage
  nodgate [options] -a ACTION -r OWNER/NAME -s SCOPE -- TARGET  Ask nod to approve TARGET, then check the approval

  TARGET is the exact command or entry to approve. nod shows it, with the reason, before Touch ID.
  nodgate checks the approval against this Mac's pinned nod public key, never one that nod reports.
  An approval proves that nod's signed app got Touch ID or the password for the request's headline,
  which nod builds from ACTION and the repo; it does not prove that the person read TARGET.

Options
  -a, --action ACTION     run-command, release, read-secret, or write-secret (required)
  -r, --repo OWNER/NAME   The repository the action is for (required)
  -s, --scope SCOPE       A value the caller defines, such as a hook session id (required)
  -R, --reason TEXT       The agent's stated reason, which nod labels as the agent's
  -t, --timeout DURATION  Wait this long for approval, in whole seconds, 1s to 15m (default 120s)
  -p, --pub FILE          This Mac's pinned nod public key (default $XDG_CONFIG_HOME/nodgate/nod.pem)
  -n, --nonces DIR        Folder of used one-time values (default $XDG_STATE_HOME/nodgate/nonces)
  -x, --nod PATH          The nod binary (default nod on PATH)
  -v, --version           Print nodgate v0.1.0 and exit
  -h, -?, --help          Show this help and exit

  Keep -t below the agent harness's hook timeout, 600s by default in Claude Code and Codex:
  a hook that times out lets the tool run.

Exit
  0  Approved
  1  Denied: declined, timed out, or the approval failed a check
  2  Usage or setup error, such as a missing key; nod was not asked

Examples
  nodgate -a run-command -r owner/app -s session-7f3a -R "run the tests" -- "make test"
  nodgate -a release -r owner/app -s release -t 60s -- v1.2.0
```
