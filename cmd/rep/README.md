# rep

Control a collection of local Git repositories.

```text
rep 0.7.0
rep s, status [REPO ...]
rep p, pull [REPO ...]
rep c, clone NAME
rep c, clone OWNER REPO ...
rep c, clone OWNER/REPO
rep l, list
rep b, build [REPO ...]
```

`rep` discovers immediate, non-hidden subdirectories containing a `.git`
directory. Status, pull, and build operations process repositories in origin
order; a requested subset must name discovered repositories. Failed operations
continue through the remaining repositories and return a non-zero exit status.

`clone NAME` bulk-clones repositories when `NAME` matches the authenticated
GitHub user or an organization returned by `gh`. Otherwise it searches those
owners for one exact repository name. Use `OWNER REPO ...` or `OWNER/REPO` to
clone directly without the scope check. `list` prints repositories from the
authenticated user's and organizations' scopes without cloning. Its aligned
`REPO`, `DESCRIPTION`, `INFO`, and `UPDATED` columns show the short
`github.com/<owner>/<repo>` path, GitHub description, visibility and archive
state, and relative update age. When terminal color is enabled, `private` and
`archived` labels are yellow; `NO_COLOR` and non-terminal output remain plain.
Rows are ordered by repository path from A to Z, then from newest to oldest
update when repository paths match. Each owner query retrieves up to 1,000
repositories.

The former `git-cloneall`, `git-pullall`, `git-remotev`, and `git-statall`
commands are replaced by `rep clone`, `rep pull`, and `rep status`;
the latter two status-oriented commands are both covered by `rep status`.
Git is required for local operations;
GitHub CLI is required for scoped clone and list operations.

### Why
Runs routine Git and GitHub chores across many local repositories in one command, instead of visiting each one.

### Usage

```text
rep v0.7.0
Control a collection of local Git repositories
github.com/queone/gkit/tree/main/cmd/rep

Usage
  rep COMMAND [REPO ...]    Run COMMAND on every immediate Git repository here, or only on REPO
  rep clone NAME
  rep clone OWNER REPO ...
  rep clone OWNER/REPO

Commands
  s, status  Show repository status
  p, pull    Pull selected repositories
  c, clone   Clone a repository
  l, list    List repositories in scope
  b, build   Run ./build.sh in selected repositories
  version    Print rep v0.7.0
  help       Show this help

Options
  -v, --version   Print rep v0.7.0 and exit
  -h, -?, --help  Show this help and exit
```
