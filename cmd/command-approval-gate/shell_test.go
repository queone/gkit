package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// unreadNodes lists the parser's node types that command-approval-gate does not read: syntax
// of other shells, and BraceExp, which the parser makes only when asked. A
// command that holds one needs approval.
var unreadNodes = nameSet("TryClause RepeatClause FlagsArithm CallArithm TestDecl BraceExp")

func TestEveryParserNodeIsReadOrListed(t *testing.T) {
	t.Parallel()
	dir, err := exec.Command("go", "list", "-f", "{{.Dir}}", "mvdan.cc/sh/v3/syntax").Output()
	if err != nil {
		t.Fatalf("find the parser library: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(strings.TrimSpace(string(dir)), "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	// A node type has a Pos and an End method, each with no argument.
	methods := map[string]map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "Pos" && fn.Name.Name != "End" || len(fn.Type.Params.List) != 0 {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if id, ok := recv.(*ast.Ident); ok && id.IsExported() {
				if methods[id.Name] == nil {
					methods[id.Name] = map[string]bool{}
				}
				methods[id.Name][fn.Name.Name] = true
			}
		}
	}
	nodes := map[string]bool{}
	for name, has := range methods {
		if has["Pos"] && has["End"] {
			nodes[name] = true
			if readNodes[name] == unreadNodes[name] {
				t.Errorf("the parser has the node type %s; make command-approval-gate read it, or list it in unreadNodes", name)
			}
		}
	}
	if len(nodes) < 40 {
		t.Fatalf("found %d node types, want at least 40", len(nodes))
	}
	for _, list := range []map[string]bool{readNodes, unreadNodes} {
		for name := range list {
			if !nodes[name] {
				t.Errorf("the parser has no node type %s", name)
			}
		}
	}
}

func TestAnUnreadNodeNeedsApproval(t *testing.T) {
	t.Parallel()
	word := &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: "x"}}}
	stmt := &syntax.Stmt{Cmd: &syntax.CallExpr{Args: []*syntax.Word{word}}}
	block := &syntax.Block{Stmts: []*syntax.Stmt{stmt}}
	for _, n := range []syntax.Node{
		&syntax.TryClause{Try: block, Always: block}, &syntax.RepeatClause{Count: word}, &syntax.TestDecl{Description: word, Body: stmt},
		&syntax.Word{Parts: []syntax.WordPart{&syntax.BraceExp{Elems: []*syntax.Word{word}}}},
		&syntax.ArithmCmd{X: &syntax.FlagsArithm{Flags: &syntax.Lit{Value: "x"}, X: word}},
		&syntax.ArithmCmd{X: &syntax.CallArithm{Name: &syntax.Lit{Value: "x"}}},
	} {
		r := &reader{policy: &policy{seen: map[string]*script{}, runs: map[string]bool{}}}
		r.visit(n)
		if len(r.findings) != 1 || !strings.Contains(r.findings[0], "does not read this shell syntax") {
			t.Errorf("%T gives %q, want one finding", n, r.findings)
		}
	}
}
