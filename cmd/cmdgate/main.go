package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/queone/gkit/approval"
	"github.com/queone/gkit/help"
	"github.com/queone/gkit/internal/approve"
	"github.com/queone/gkit/internal/notice"
)

const (
	programName    = "cmdgate"
	programVersion = "0.6.1"

	// Both agents block the command when a hook exits 2 or prints a deny
	// decision. cmdgate prints the decision, and keeps exit 2 for a call that
	// is wrong or an answer that it cannot write.
	exitDone  = 0
	exitBlock = 2

	defaultTime = 100 * time.Second
	minTime     = 3 * time.Second
	maxTime     = 10 * time.Minute
	// margin is the time that cmdgate keeps, after it stops nod, to answer.
	margin = time.Second

	maxInput       = 32 << 20 // most bytes of hook input
	maxDescription = 1024     // most bytes of a request's reason in nod's format
)

func helpText() string {
	return help.Doc{
		Name:        programName,
		Version:     programVersion,
		Description: "Hold an agent's protected commands until the person approves them with Touch ID",
		URL:         help.URL(programName),
		Sections: []help.Section{
			{Title: "Usage", Rows: []help.Row{
				{Form: programName + " -p POLICY [-t DURATION]", Meaning: "Judge the shell command in the hook input on standard input"},
				{Form: programName + " -p POLICY -n -- COMMAND", Meaning: "Print what it would do with COMMAND, and why"},
			},
				Lines: []string{
					"Claude Code and Codex run it as a PreToolUse hook before each shell command. When the command",
					"runs, links, copies, or moves a script that POLICY protects, or holds a part that the gate cannot",
					"read for sure, the gate asks the person for Touch ID, or the login password, through nod. With",
					"approval, and for every other command, it prints nothing, so the agent's own rules decide.",
					"Otherwise it blocks.",
				}},
			{Title: "Options", Rows: []help.Row{
				{Form: "-p, --policy FILE", Meaning: "The repository's policy file, in JSON (required)"},
				{Form: "-n, --dry-run", Meaning: "Judge the COMMAND after --, and never ask for approval"},
				{Form: "-t, --timeout DURATION", Meaning: "The whole time it may take, in whole seconds, 3s to 10m (default 100s)"},
			},
				Lines: []string{"Keep -t below the hook's own timeout: an agent can run the command when a hook times out."}},
			{Title: "Exit", Rows: []help.Row{
				{Form: "0", Meaning: "Answered: nothing on standard output, or the decision that blocks the command"},
				{Form: "2", Meaning: "Blocked: it was called wrongly or could not answer; with -n, it would block COMMAND"},
			}},
			{Title: "Examples", Rows: []help.Row{
				{Form: programName + " -p .agents/cmdgate.json"},
				{Form: programName + ` -p .agents/cmdgate.json -n -- "deploy/release.sh prod"`},
			}},
		},
	}.String()
}

type options struct {
	policy  string
	dryRun  bool
	command string
	timeout time.Duration
}

func parseArgs(args []string) (options, error) {
	o := options{timeout: defaultTime}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--":
			pos = append(pos, args[i+1:]...)
			i = len(args)
		case "-n", "--dry-run":
			o.dryRun = true
		case "-p", "--policy", "-t", "--timeout":
			if i+1 >= len(args) || args[i+1] == "" || args[i+1] == "--" {
				return o, fmt.Errorf("%s needs a value", a)
			}
			i++
			if a == "-p" || a == "--policy" {
				o.policy = args[i]
				continue
			}
			d, err := time.ParseDuration(args[i])
			if err != nil || d < minTime || d > maxTime || d%time.Second != 0 {
				return o, fmt.Errorf("-t %s must be whole seconds from 3s to 10m, such as 90s", args[i])
			}
			o.timeout = d
		default:
			return o, fmt.Errorf("unknown argument %s", a)
		}
	}
	switch {
	case o.policy == "":
		return o, errors.New("-p POLICY is required")
	case o.dryRun && len(pos) != 1:
		return o, fmt.Errorf("-n needs one COMMAND after --, in quotes, and got %d words", len(pos))
	case !o.dryRun && len(pos) != 0:
		return o, errors.New("a COMMAND needs -n; without -n, cmdgate reads the hook input on standard input")
	}
	if o.dryRun {
		o.command = pos[0]
	}
	return o, nil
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
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, in io.Reader, out, errs io.Writer) int {
	start := time.Now()
	o, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(errs, "%s: %v; run cmdgate -h for usage\n", programName, err)
		return exitBlock
	}
	if o.dryRun {
		return dryRun(o, out)
	}
	return hook(o, start, in, out, errs)
}

// hook answers one hook call within o.timeout of start. A second goroutine
// does the work, so input that never ends or a stalled folder cannot hold the
// answer back.
func hook(o options, start time.Time, in io.Reader, out, errs io.Writer) int {
	end := start.Add(o.timeout - margin)
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(stop)

	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("cmdgate failed, so it blocks the command: %v", p)
			}
		}()
		done <- judge(ctx, o, end, in)
	}()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		// The work stops nod now. Its own message says more, so prefer it.
		err = settle(done)
	case <-stop:
		// The agent stopped the hook. Stop nod first, so that no stale
		// request stays on screen.
		cancel()
		settle(done)
		return exitBlock
	}
	if err = onTime(err, time.Now(), end, o.timeout); err == nil {
		return exitDone
	}
	if err := writeDeny(out, err.Error()); err != nil {
		fmt.Fprintf(errs, "%s: write the decision: %v\n", programName, err)
		return exitBlock
	}
	return exitDone
}

// onTime returns err, or an error in place of an approval that comes at end or
// later. It reads the clock, since the deadline's timer can fire late.
func onTime(err error, now, end time.Time, timeout time.Duration) error {
	if err == nil && !now.Before(end) {
		return fmt.Errorf("no answer came within %s", timeout)
	}
	return err
}

// settle gives the working goroutine a moment to stop nod and remove its
// files after the context ends, and returns its answer when one comes.
func settle(done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-time.After(margin / 2):
		return nil
	}
}

// writeDeny prints the decision that blocks the command, in the form that
// both agents read.
func writeDeny(out io.Writer, why string) error {
	type decision struct {
		Event    string `json:"hookEventName"`
		Decision string `json:"permissionDecision"`
		Reason   string `json:"permissionDecisionReason"`
	}
	b, err := json.Marshal(struct {
		Output decision `json:"hookSpecificOutput"`
	}{decision{"PreToolUse", "deny", programName + ": " + strings.ToValidUTF8(why, "?")}})
	if err != nil {
		return err
	}
	_, err = out.Write(append(b, '\n'))
	return err
}

// input is the part of the hook's JSON that cmdgate uses.
type input struct {
	Session string `json:"session_id"`
	Folder  string `json:"cwd"`
	Tool    struct {
		Command     *string `json:"command"`
		Description any     `json:"description"`
	} `json:"tool_input"`
}

func readInput(in io.Reader) (input, error) {
	var i input
	b, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil {
		return i, fmt.Errorf("cmdgate cannot read the hook input: %w", err)
	}
	if len(b) > maxInput {
		return i, fmt.Errorf("the hook input is over %d bytes", maxInput)
	}
	if err := json.Unmarshal(b, &i); err != nil {
		return i, fmt.Errorf("cmdgate cannot read the hook input: %w", err)
	}
	if i.Tool.Command == nil {
		return i, errors.New("the hook input has no tool_input.command; run cmdgate only for the shell tool")
	}
	return i, nil
}

// judge returns nil when the agent may go on, and otherwise why the command
// is blocked.
func judge(ctx context.Context, o options, end time.Time, in io.Reader) error {
	i, err := readInput(in)
	if err != nil {
		return err
	}
	p, err := loadPolicy(o.policy)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(i.Folder) {
		i.Folder = ""
	}
	r, err := examine(p, *i.Tool.Command, i.Folder, os.Environ())
	if err != nil {
		return err
	}
	if len(r.findings) == 0 {
		return nil
	}
	findings := r.explain()
	req, err := request(p, *i.Tool.Command, i.Session, i.Tool.Description, r.oneLine(), end)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, findings)
	}
	approver, err := open()
	if err != nil {
		return fmt.Errorf("this command needs approval, but cmdgate cannot ask for it: %w\n%s", err, findings)
	}
	err = approver.Ask(ctx, req)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("no approval came within %s\n%s", o.timeout, findings)
	case errors.Is(err, approval.ErrNoSignature):
		return fmt.Errorf("the person declined, or nod refused the request (%w)\n%s", err, findings)
	}
	return fmt.Errorf("the command is not approved: %w\n%s", err, findings)
}

// open finds nod, the pinned key, and the record of used requests in their
// default folders under nod/.
func open() (*approve.Approver, error) {
	a, err := approve.Open(approve.Paths{})
	if _, missing := errors.AsType[*approve.NotFoundError](err); missing {
		return nil, fmt.Errorf("%w; install nod and put it on PATH", err)
	}
	return a, err
}

// request builds the v2 approval request for the whole command, with the
// agent's description as its reason and cmdgate's finding. It expires at end,
// or up to a second before it, since the format holds whole seconds.
func request(p *policy, command, session string, description any, finding string, end time.Time) (approval.Request, error) {
	const cannot = "this command needs approval, but cmdgate cannot ask for it: "
	if strings.ContainsFunc(command, unprintable) {
		return approval.Request{}, errors.New(cannot +
			"the command holds a line break or another control character; run the protected part as a command on one line")
	}
	now := time.Now()
	ttl := end.Sub(now.Truncate(time.Second))
	if ttl < time.Second {
		return approval.Request{}, errors.New(cannot + "no time is left")
	}
	reason, _ := description.(string)
	req, err := approval.NewRequestV2(approval.RunCommand, p.Repo, command, session, cleanReason(reason), finding, now, ttl)
	if err != nil {
		return req, fmt.Errorf(cannot+"%w", err)
	}
	return req, nil
}

// unprintable matches the characters that nod's request format refuses.
func unprintable(c rune) bool { return unicode.Is(unicode.Cc, c) || c == '\u2028' || c == '\u2029' }

// cleanReason makes the agent's description fit a request: one line of valid
// text, cut to the format's limit.
func cleanReason(s string) string {
	return cut(cleanText(s), maxDescription)
}

// cleanText makes s one line of valid text.
func cleanText(s string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unprintable(c) {
			return ' '
		}
		return c
	}, strings.ToValidUTF8(s, "?")))
}

// cut returns s cut to at most n bytes, at a character's start.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// oneLine returns the findings and the environment note as one line for the
// request's finding: a finding's own line break becomes "; ", several are
// numbered, and the note follows. Over the format's limit, the findings are
// cut to fit and end with "...", and the note stays whole; when the note
// leaves no room, the whole line is cut and ends with "...".
func (r *reader) oneLine() string {
	var parts []string
	for i, f := range r.findings {
		f = strings.ReplaceAll(f, "\n  ", "; ")
		if len(r.findings) > 1 {
			f = fmt.Sprintf("(%d) %s", i+1, f)
		}
		parts = append(parts, f)
	}
	text, note := cleanText(strings.Join(parts, " ")), cleanText(r.note())
	join := func(a, b string) string {
		if a == "" || b == "" {
			return a + b
		}
		return a + " " + b
	}
	const more = "..."
	if whole := join(text, note); len(whole) <= maxDescription {
		return whole
	}
	if room := maxDescription - len(note) - 1 - len(more); note != "" && room >= 0 {
		return join(cut(text, room)+more, note)
	}
	return cut(join(text, note), maxDescription-len(more)) + more
}

// note returns the sentence on the variables that cancel a read-only form's
// pass, or "" when none does.
func (r *reader) note() string {
	if r.passed == nil || len(r.canceled) == 0 {
		return ""
	}
	return fmt.Sprintf("The environment sets %s, so a read-only form needs approval too.", strings.Join(r.canceled, ", "))
}

// explain returns the findings, one to a line, and the variables that matter.
func (r *reader) explain() string {
	var lines []string
	for _, f := range r.findings {
		lines = append(lines, "- "+f)
	}

	if note := r.note(); note != "" {
		lines = append(lines, note)
	}
	return strings.Join(lines, "\n")
}

// dryRun prints what the hook would do with o.command from the current
// folder. It never asks for approval.
func dryRun(o options, out io.Writer) (code int) {
	block := func(why any) int {
		fmt.Fprintf(out, "blocked: %v\n", why)
		return exitBlock
	}
	defer func() {
		if p := recover(); p != nil {
			code = block(fmt.Sprintf("cmdgate failed: %v", p))
		}
	}()
	p, err := loadPolicy(o.policy)
	if err != nil {
		return block(err)
	}
	for _, s := range p.Scripts {
		if s.info == nil {
			fmt.Fprintf(out, "note: the policy protects %s, and no such file exists\n", s.Path)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return block(err)
	}
	r, err := examine(p, o.command, cwd, os.Environ())
	switch {
	case err != nil:
		return block(err)
	case r.passed != nil && len(r.findings) == 0:
		fmt.Fprintf(out, "no approval needed: this is a read-only form of %s\n", r.passed.Path)
		return exitDone
	case len(r.findings) == 0:
		fmt.Fprintln(out, "no approval needed: the agent's own rules decide")
		return exitDone
	}
	_, err = request(p, o.command, "dry-run", nil, r.oneLine(), time.Now().Add(o.timeout-margin))
	if err == nil {
		_, err = open()
	}
	if err != nil {
		return block(fmt.Sprintf("%v\n%s", err, r.explain()))
	}
	fmt.Fprintf(out, "needs approval: cmdgate would ask the person through nod\n%s\n", r.explain())
	return exitDone
}
