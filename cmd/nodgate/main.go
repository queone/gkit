package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/queone/gkit/approval"
	"github.com/queone/gkit/help"
	"github.com/queone/gkit/internal/notice"
)

const (
	programName    = "nodgate"
	programVersion = "0.1.0"

	// Every outcome but approval exits 2, because a Claude Code hook blocks
	// the tool only on exit 2; any other non-zero exit lets the tool run.
	exitApproved    = 0
	exitNotApproved = 2

	defaultTimeout = 120 * time.Second
	maxTimeout     = 15 * time.Minute
)

func helpText() string {
	return help.Doc{
		Name:        programName,
		Version:     programVersion,
		Description: "Ask for the person's approval through nod and check it before a protected action",
		URL:         help.URL(programName),
		Sections: []help.Section{
			{Title: "Usage", Rows: []help.Row{{Form: programName + " [options] -a ACTION -r OWNER/NAME -s SCOPE -- TARGET", Meaning: "Ask nod to approve TARGET, then check the approval"}},
				Lines: []string{
					"TARGET is the exact command or entry to approve. nod shows it, with the reason, before Touch ID.",
					"nodgate checks the approval against this Mac's pinned nod public key, never one that nod reports.",
					"An approval proves that nod's signed app got Touch ID or the password for the request's headline,",
					"which nod builds from ACTION and the repo; it does not prove that the person read TARGET.",
					"nod writes the request details to standard error, which a hook may capture; the system prompt",
					"shows only the headline.",
				}},
			{Title: "Options", Rows: []help.Row{
				{Form: "-a, --action ACTION", Meaning: "run-command, release, read-secret, or write-secret (required)"},
				{Form: "-r, --repo OWNER/NAME", Meaning: "The repository the action is for (required)"},
				{Form: "-s, --scope SCOPE", Meaning: "A value the caller defines, such as a hook session id (required)"},
				{Form: "-R, --reason TEXT", Meaning: "The agent's stated reason, which nod labels as the agent's"},
				{Form: "-t, --timeout DURATION", Meaning: "Wait this long for approval, in whole seconds, 1s to 15m (default 120s)"},
				{Form: "-p, --pub FILE", Meaning: "This Mac's pinned nod public key (default $XDG_CONFIG_HOME/nodgate/nod.pem)"},
				{Form: "-n, --nonces DIR", Meaning: "Folder of used one-time values (default $XDG_STATE_HOME/nodgate/nonces)"},
				{Form: "-x, --nod PATH", Meaning: "The nod binary (default nod on PATH)"},
			},
				Lines: []string{
					"Keep -t below the agent harness's hook timeout, 600s by default in Claude Code and Codex:",
					"a hook that times out lets the tool run.",
				}},
			{Title: "Exit", Rows: []help.Row{
				{Form: "0", Meaning: "Approved"},
				{Form: "2", Meaning: "Not approved: denied, timed out, failed a check, or a usage or setup error"},
			},
				Lines: []string{
					"A Claude Code hook blocks the tool only on exit 2, so a hook can pass the exit status through.",
					"The message says which: \"nodgate: denied: ...\" for a denial; otherwise a usage or setup error.",
				}},
			{Title: "Examples", Rows: []help.Row{
				{Form: programName + ` -a run-command -r owner/app -s session-7f3a -R "run the tests" -- "make test"`, Meaning: ""},
				{Form: programName + " -a release -r owner/app -s release -t 60s -- v1.2.0", Meaning: ""},
			}},
		},
	}.String()
}

// options holds the parsed command line.
type options struct {
	action  approval.Action
	repo    string
	scope   string
	reason  string
	target  string
	timeout time.Duration
	pub     string
	nonces  string
	nod     string
}

// parseArgs parses the flags and the one TARGET. Options may come before or
// after TARGET; everything after -- is TARGET.
func parseArgs(args []string) (options, error) {
	o := options{timeout: defaultTimeout, nod: "nod"}
	var pos []string
	values := map[string]*string{
		"-r": &o.repo, "--repo": &o.repo, "-s": &o.scope, "--scope": &o.scope,
		"-R": &o.reason, "--reason": &o.reason, "-p": &o.pub, "--pub": &o.pub,
		"-n": &o.nonces, "--nonces": &o.nonces,
		"-x": &o.nod, "--nod": &o.nod,
	}
	var action, timeout string
	values["-a"], values["--action"] = &action, &action
	values["-t"], values["--timeout"] = &timeout, &timeout
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		dst, ok := values[a]
		if !ok {
			return o, fmt.Errorf("unknown option %s", a)
		}
		if i+1 >= len(args) || args[i+1] == "--" ||
			args[i+1] == "" && a != "-R" && a != "--reason" {
			return o, fmt.Errorf("%s needs a value", a)
		}
		i++
		*dst = args[i]
	}
	o.action = approval.Action(action)
	switch {
	case action == "":
		return o, errors.New("-a ACTION is required")
	case o.repo == "":
		return o, errors.New("-r OWNER/NAME is required")
	case o.scope == "":
		return o, errors.New("-s SCOPE is required")
	case len(pos) != 1:
		return o, fmt.Errorf("expected one TARGET after the options, got %d", len(pos))
	}
	o.target = pos[0]
	if timeout != "" {
		d, err := time.ParseDuration(timeout)
		if err != nil || d < time.Second || d > maxTimeout || d%time.Second != 0 {
			return o, fmt.Errorf("-t %s must be whole seconds from 1s to 15m, such as 90s", timeout)
		}
		o.timeout = d
	}
	return o, nil
}

// xdgDir returns the XDG folder in env, or fallback under the home folder
// when env is unset, empty, or not absolute.
func xdgDir(env, fallback string) (string, error) {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder for %s: %w", env, err)
	}
	return filepath.Join(home, fallback), nil
}

// fillDefaults sets each path the command line left empty.
func (o *options) fillDefaults() error {
	for _, d := range []struct {
		dst           *string
		env, fallback string
		rel           string
	}{
		{&o.pub, "XDG_CONFIG_HOME", ".config", "nodgate/nod.pem"},
		{&o.nonces, "XDG_STATE_HOME", ".local/state", "nodgate/nonces"},
	} {
		if *d.dst != "" {
			continue
		}
		base, err := xdgDir(d.env, d.fallback)
		if err != nil {
			return err
		}
		*d.dst = filepath.Join(base, filepath.FromSlash(d.rel))
	}
	return nil
}

func main() {
	notice.Show()
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "-v", "--version":
			fmt.Printf("%s v%s\n", programName, programVersion)
			return
		case "-h", "-?", "--help":
			fmt.Print(helpText())
			return
		}
	}
	os.Exit(run(os.Args[1:], os.Stderr))
}

// run asks for and checks one approval and returns the exit code.
func run(args []string, stderr io.Writer) int {
	setup := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "%s: %s\n", programName, fmt.Sprintf(format, a...))
		return exitNotApproved
	}
	deny := func(why string) int {
		fmt.Fprintf(stderr, "%s: denied: %s\n", programName, why)
		return exitNotApproved
	}

	o, err := parseArgs(args)
	if err != nil {
		return setup("%v; run nodgate -h for usage", err)
	}
	req, err := approval.NewRequest(o.action, o.repo, o.target, o.scope, o.reason, time.Now(), o.timeout)
	if err != nil {
		return setup("%v; run nodgate -h for usage", err)
	}
	if err := o.fillDefaults(); err != nil {
		return setup("%v", err)
	}
	pemBytes, err := os.ReadFile(o.pub)
	if err != nil {
		return setup("read this Mac's nod public key: %v; save it there, such as with nod key create > %s", err, o.pub)
	}
	key, err := approval.ParsePublicKey(pemBytes)
	if err != nil {
		return setup("%s: %v", o.pub, err)
	}
	nodPath, err := exec.LookPath(o.nod)
	if err != nil {
		return setup("find nod: %v; install nod or pass its path with -x", err)
	}
	nonces := approval.NonceDir(o.nonces)
	if err := nonces.Prepare(); err != nil {
		return setup("%v", err)
	}

	expires, err := time.Parse(time.RFC3339, req.ExpiresAt)
	if err != nil {
		return setup("request expiry %q: %v", req.ExpiresAt, err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	defer cancel()
	sig, err := approval.Ask(ctx, nodPath, req)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return deny(fmt.Sprintf("no approval within %s", o.timeout))
	case errors.Is(err, approval.ErrNoSignature):
		return deny(fmt.Sprintf("%v; the person declined or nod refused the request", err))
	case err != nil:
		return setup("ask nod: %v", err)
	}

	body, err := req.Bytes()
	if err != nil {
		return setup("%v", err)
	}
	want := approval.Expect{Action: o.action, Repo: o.repo, Target: o.target, Scope: o.scope}
	if _, err := approval.Check(key, body, sig, want, time.Now(), nonces); err != nil {
		for _, refused := range []error{approval.ErrBadSignature, approval.ErrInvalidRequest, approval.ErrExpired, approval.ErrMismatch, approval.ErrReplayed} {
			if errors.Is(err, refused) {
				return deny(err.Error())
			}
		}
		return setup("check the approval: %v", err)
	}
	fmt.Fprintf(stderr, "%s: approved\n", programName)
	return exitApproved
}
