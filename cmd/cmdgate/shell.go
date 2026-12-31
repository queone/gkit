package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	maxDepth = 3  // deepest command string cmdgate reads
	maxShown = 60 // most characters of a command in a finding
)

// readNodes names each syntax node type that cmdgate reads. A command with any
// other type needs approval.
var readNodes = nameSet("File Comment Stmt Assign Redirect CallExpr Subshell Block IfClause WhileClause ForClause " +
	"WordIter CStyleLoop BinaryCmd FuncDecl Word Lit SglQuoted DblQuoted CmdSubst ParamExp ArithmExp ArithmCmd " +
	"BinaryArithm BinaryTest UnaryArithm UnaryTest ParenArithm ParenTest CaseClause CaseItem TestClause DeclClause " +
	"ArrayExpr ArrayElem ExtGlob ProcSubst TimeClause CoprocClause LetClause")

func nameSet(names string) map[string]bool {
	out := map[string]bool{}
	for n := range strings.FieldsSeq(names) {
		out[n] = true
	}
	return out
}

func nodeName(n syntax.Node) string { return reflect.TypeOf(n).Elem().Name() }

// reader checks each call against the hook's starting environment.
type reader struct {
	policy   *policy
	cwd      string
	path     []string
	home     string
	findings []string
	canceled []string
	passed   *script
	whole    *syntax.CallExpr // only this call can qualify for a read-only exemption

	depth      int
	label      string
	backquotes int
	err        error
}

func examine(p *policy, command, cwd string, environ []string) (*reader, error) {
	file, err := parseShell(command)
	if err != nil {
		return nil, fmt.Errorf("the parser rejects this command, so cmdgate cannot read it: %w", err)
	}
	r := &reader{policy: p, cwd: cwd}
	path := defaultPath
	for _, pair := range environ {
		switch name, value, _ := strings.Cut(pair, "="); name {
		case "PATH":
			path = value
		case "HOME":
			r.home = value
		}
	}
	r.path = strings.Split(path, ":")
	if len(file.Stmts) == 1 {
		r.whole = r.singleCall(file.Stmts[0])
	}
	if r.whole != nil {
		r.canceled = p.cancels(environ)
	}
	r.visit(file)
	return r, r.err
}

// singleCall excludes assignments, compound statements and redirects that
// might overwrite a protected file. Check each target before allowing a pass.
func (r *reader) singleCall(s *syntax.Stmt) *syntax.CallExpr {
	c, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(c.Args) == 0 || len(c.Assigns) != 0 || s.Negated || s.Background || s.Coprocess || s.Disown {
		return nil
	}
	for _, d := range s.Redirs {
		if d.Pos().Offset() < c.End().Offset() || d.N != nil && strings.HasPrefix(d.N.Value, "{") {
			return nil
		}
		switch d.Op {
		case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			return nil
		}
		target := r.arg(d.Word)
		if !target.read || target.text == "" {
			return nil
		}
		if script, unsure := r.protected(target.text, asFile); script != nil || unsure {
			return nil
		}
	}
	return c
}

// parseShell is a variable so that a test can force a failure inside cmdgate.
var parseShell = func(command string) (*syntax.File, error) {
	return syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
}

func (r *reader) find(format string, a ...any) {
	f := r.label + fmt.Sprintf(format, a...)
	if !slices.Contains(r.findings, f) {
		r.findings = append(r.findings, f)
	}
}

// visit walks the syntax tree once. Function bodies and loops need no replay
// because no statement changes how later names are resolved.
func (r *reader) visit(root syntax.Node) {
	syntax.Walk(root, func(n syntax.Node) bool {
		if n == nil || r.err != nil {
			return false
		}
		if !readNodes[nodeName(n)] {
			r.find("cmdgate does not read this shell syntax (%s)", nodeName(n))
			return false
		}
		switch n := n.(type) {
		case *syntax.CmdSubst:
			if n.Backquotes {
				r.backquotes++
				for _, s := range n.Stmts {
					r.visit(s)
				}
				r.backquotes--
				return false
			}
		case *syntax.CallExpr:
			if len(n.Args) != 0 {
				args := make([]arg, len(n.Args))
				for i, w := range n.Args {
					args[i] = r.arg(w)
				}
				r.simple(args, n == r.whole)
			}
		}
		return true
	})
}

func (r *reader) nested(command, label string) {
	if r.depth == maxDepth {
		r.find("`%s` nests command strings more than %d deep, and cmdgate reads no deeper", label, maxDepth)
		return
	}
	file, err := parseShell(command)
	if err != nil {
		r.err = fmt.Errorf("the parser rejects the command string of `%s`: %w", label, err)
		return
	}
	around, quotes := r.label, r.backquotes
	r.depth++
	r.label, r.backquotes = around+"inside `"+label+"`: ", 0
	r.visit(file)
	r.depth--
	r.label, r.backquotes = around, quotes
}

func (r *reader) readOnly(args []arg) bool {
	if r.cwd == "" || !strings.Contains(args[0].text, "/") {
		return false
	}
	var words []string
	for _, a := range args {
		if !a.read {
			return false
		}
		words = append(words, a.text)
	}
	path := words[0]
	if path[0] != '/' {
		path = r.cwd + "/" + path
	}
	r.passed = r.policy.readOnly(path, words[1:])
	return r.passed != nil && len(r.canceled) == 0
}

// shown returns a command's words for a finding on one line, each word that
// cmdgate cannot read as shell text, with every whitespace run made one space,
// even inside quotes. The whole excerpt is cut to maxShown characters.
func shown(args []arg) string {
	var out []string
	for _, a := range args {
		if !a.read {
			a.text = a.source
		}
		out = append(out, strings.Fields(a.text)...)
	}
	s := []rune(strings.Join(out, " "))
	if len(s) > maxShown {
		s = append(s[:maxShown-3], []rune("...")...)
	}
	return "`" + string(s) + "`"
}
