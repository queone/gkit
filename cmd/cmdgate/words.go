package main

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type arg struct {
	text       string
	source     string // the word as shell text, set only when read is false
	read       bool
	assignment bool
}

// Decode literal words only. A parameter expansion stays unknown even when
// an earlier assignment has a literal value.
func (r *reader) arg(w *syntax.Word) arg {
	d := decoder{home: r.home, noEscape: r.backquotes > 0}
	for i, part := range w.Parts {
		if !d.part(part, i == 0, i == len(w.Parts)-1) {
			return arg{source: source(w), assignment: envAssignment(w)}
		}
	}
	value := d.out.String()
	if d.pattern && value != "[" && value != "[[" {
		return arg{text: value, source: source(w)}
	}
	return arg{text: value, read: true}
}

// source prints a word back as shell text, for a finding. Single-line mode
// joins the commands in a substitution with semicolons; shown folds any line
// break left inside quotes. The printer can fail only on a writer error or a
// node that is not a word, so it cannot fail here.
func source(w *syntax.Word) string {
	var b strings.Builder
	_ = syntax.NewPrinter(syntax.SingleLine(true)).Print(&b, w)
	return b.String()
}

// An env assignment with a quoted value stays one argument even if its
// value is unknown. Unquoted expansions could add another command word.
func envAssignment(w *syntax.Word) bool {
	first, ok := w.Parts[0].(*syntax.Lit)
	if !ok || strings.IndexByte(first.Value, '=') < 1 || strings.ContainsAny(first.Value, "*?[{") {
		return false
	}
	for _, p := range w.Parts[1:] {
		q, ok := p.(*syntax.DblQuoted)
		if !ok {
			return false
		}
		for _, part := range q.Parts {
			if param, ok := part.(*syntax.ParamExp); ok && (param.Param == nil || param.Param.Value == "@" || param.Index != nil || param.Exp != nil) {
				return false
			}
		}
	}
	return true
}

type decoder struct {
	home        string
	noEscape    bool
	out         strings.Builder
	pattern     bool
	brace, list bool
}

func (d *decoder) part(part syntax.WordPart, first, last bool) bool {
	switch p := part.(type) {
	case *syntax.Lit:
		return d.bare(p.Value, first, last)
	case *syntax.SglQuoted:
		if p.Dollar && strings.Contains(p.Value, `\`) {
			return false
		}
		d.out.WriteString(p.Value)
		return true
	case *syntax.DblQuoted:
		if p.Dollar {
			return false
		}
		for _, inner := range p.Parts {
			switch q := inner.(type) {
			case *syntax.Lit:
				if !d.quoted(q.Value) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	return false
}

// bare adds an unquoted literal.
func (d *decoder) bare(s string, first, last bool) bool {
	if d.noEscape && strings.Contains(s, `\`) {
		return false
	}
	start := first
	for i := 0; i < len(s); i++ {
		c := s[i]
		atStart := start
		start = false
		switch c {
		case '\\':
			i++
			if i == len(s) {
				return false
			}
			if s[i] != '\n' {
				d.out.WriteByte(s[i])
			}
			continue
		case '~':
			if !atStart {
				break
			}
			end := i+1 == len(s)
			if d.home == "" || end && !last || !end && s[i+1] != '/' {
				return false
			}
			d.out.WriteString(d.home)
			continue
		case '=':
			// zsh reads =name as the path of that command.
			d.pattern = d.pattern || atStart
		case '*', '?', '[':
			d.pattern = true
		case '{':
			d.brace = true
		case ',':
			d.list = d.list || d.brace
		case '.':
			d.list = d.list || d.brace && strings.HasPrefix(s[i:], "..")
		case '}':
			d.pattern = d.pattern || d.brace && d.list
		}
		d.out.WriteByte(c)
	}
	return true
}

// quoted adds a literal inside double quotes, where a backslash escapes only
// a few characters.
func (d *decoder) quoted(s string) bool {
	if d.noEscape && strings.Contains(s, `\`) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\\\"$`\n", s[i+1]) >= 0 {
			i++
			if s[i] == '\n' {
				continue
			}
		}
		d.out.WriteByte(s[i])
	}
	return true
}
