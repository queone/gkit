package main

import (
	"slices"
	"strings"
)

// wrapper describes a program or shell word that runs the command in its own
// words. An option that no list holds needs approval, since command-approval-gate cannot tell
// which word comes after it.
type wrapper struct {
	flags      string   // short options with no value
	values     string   // short options with a value
	longFlags  []string // long options with no value, or one after =
	longValues []string // long options with a value
	number     bool     // nice accepts a numeric adjustment
}

var wrappers = map[string]wrapper{
	"timeout": {flags: "fpv", values: "ks",
		longFlags: []string{"foreground", "preserve-status", "verbose"}, longValues: []string{"signal", "kill-after"}},
	"nohup": {},
	"nice":  {values: "n", number: true, longValues: []string{"adjustment"}},
	"time": {flags: "ahlpqv", values: "fo",
		longFlags: []string{"append", "portability", "quiet", "verbose"}, longValues: []string{"format", "output"}},
	"env": {flags: "i0v", values: "uCP",
		longFlags: []string{"ignore-environment", "null", "debug"}, longValues: []string{"unset", "chdir"}},
	"command": {flags: "p"},
	"exec":    {flags: "cl", values: "a"},
}

var gnuNames = nameSet("timeout nohup nice env ln cp mv time")

// toolName returns the name that command-approval-gate knows a program by.
func toolName(name string) string {
	base := strings.ToLower(name[strings.LastIndexByte(name, '/')+1:])
	if strings.HasPrefix(base, "g") && gnuNames[base[1:]] {
		return base[1:]
	}
	return base
}

// simple checks every wrapper's own file before looking through it. Only
// one timeout may precede an otherwise exempt command.
func (r *reader) simple(words []arg, whole bool) {
	first := true
	for len(words) > 0 {
		if !words[0].read {
			r.find("the command's name is not plain text, so command-approval-gate cannot tell what runs: %s", shown(words))
			return
		}
		name := words[0].text
		if whole && r.readOnly(words) {
			return
		}
		if r.check(name, asCommand, "runs", words) {
			return
		}
		tool := toolName(name)
		bare := !strings.Contains(name, "/")
		if w, ok := wrappers[tool]; ok {
			whole = whole && first && tool == "timeout"
			first = false
			words = r.unwrap(w, tool, words)
			continue
		}
		args := words[1:]
		switch tool {
		case "bash", "sh":
			r.shell(tool, words)
		case "zsh", "dash", "ksh", "csh", "tcsh":
			r.otherShell(tool, words)
		case "ln", "cp", "mv":
			use := map[string]string{"ln": "links", "cp": "copies", "mv": "moves"}[tool]
			for _, a := range args {
				if a.read {
					r.check(a.text, asFile, use, words)
				}
			}
		case ".", "source":
			if bare {
				r.source(words)
			}
		case "eval":
			if bare {
				r.eval(words)
			}
		}
		return
	}
}

// source accepts -p PATH before the script. As with env, read the option
// without changing the hook's search path.
func (r *reader) source(words []arg) {
	args := words[1:]
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch {
		case a.text == "--":
			if len(args) > 0 {
				r.script(args[0], words)
			}
			return
		case a.text == "-p":
			if len(args) == 0 || !args[0].read {
				r.find("command-approval-gate cannot read the search path in %s", shown(words))
				return
			}
			args = args[1:]
		case strings.HasPrefix(a.text, "-p"):
			continue
		default:
			r.script(a, words)
			return
		}
	}
}

func (r *reader) script(a arg, words []arg) {
	if !a.read {
		r.find("command-approval-gate cannot read which file this command runs: %s", shown(words))
		return
	}
	r.check(a.text, asScript, "runs", words)
}

func (r *reader) check(name string, how lookup, use string, words []arg) bool {
	if name == "" {
		return false
	}
	s, unsure := r.protected(name, how)
	switch {
	case s != nil:
		r.find("%s\n  this command %s it: %s", s.Reason, use, shown(words))
	case unsure:
		r.find("command-approval-gate cannot tell which file `%s` is: %s", name, shown(words))
	default:
		return false
	}
	return true
}

// unwrap skips only options whose size is known. Option values never change
// the starting folder or PATH that command-approval-gate uses.
func (r *reader) unwrap(w wrapper, tool string, words []arg) []arg {
	stop := func() []arg {
		r.find("command-approval-gate cannot read the options of this `%s`: %s", tool, shown(words))
		return nil
	}
	i := 1
	for i < len(words) {
		word := words[i]
		if !word.read {
			if tool == "env" && word.assignment {
				break
			}
			return stop()
		}
		v := word.text
		if v == "-" && tool == "env" {
			i++
			continue
		}
		if !strings.HasPrefix(v, "-") || v == "-" {
			break
		}
		i++
		if v == "--" {
			break
		}
		if tool == "command" && (v == "-v" || v == "-V") {
			return nil
		}
		if w.number && strings.Trim(v[1:], "-+0123456789") == "" {
			continue
		}
		take := false
		if long, found := strings.CutPrefix(v, "--"); found {
			name, _, attached := strings.Cut(long, "=")
			if slices.Contains(w.longFlags, name) {
				continue
			}
			if !slices.Contains(w.longValues, name) {
				return stop()
			}
			take = !attached
		} else {
			for j := 1; j < len(v); j++ {
				letter := v[j : j+1]
				if strings.Contains(w.flags, letter) {
					continue
				}
				if !strings.Contains(w.values, letter) {
					return stop()
				}
				take = j+1 == len(v)
				break
			}
		}
		if take {
			if i == len(words) || !words[i].read {
				return stop()
			}
			i++
		}
	}
	if tool == "env" {
		for i < len(words) && (words[i].assignment || words[i].read && strings.Contains(words[i].text, "=")) {
			i++
		}
	}
	if tool == "timeout" && i < len(words) {
		if !words[i].read {
			return stop()
		}
		i++
	}
	return words[i:]
}

// eval reads the command that eval's words make.
func (r *reader) eval(words []arg) {
	var parts []string
	for _, w := range words[1:] {
		if !w.read {
			r.find("command-approval-gate cannot read the words of this `eval`: %s", shown(words))
			return
		}
		parts = append(parts, w.text)
	}
	if len(parts) > 0 && parts[0] == "--" {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return
	}
	r.nested(strings.Join(parts, " "), "eval")
}

// Bash's own long options, which it also takes after one dash.
var (
	bashFlags  = nameSet("debug debugger dump-po-strings dump-strings help login noediting noprofile norc posix pretty-print restricted verbose version")
	bashValues = nameSet("init-file rcfile")
)

const bashLetters = "abcefhiklmnprstuvxBCDEHPToO"

// shell checks a bash or sh call: the command string after -c, or the script
// file. A shell that reads commands from its input runs neither.
func (r *reader) shell(tool string, words []arg) {
	unread := func() {
		r.find("command-approval-gate cannot read the words of this `%s`: %s", tool, shown(words))
	}
	isString := false
	i := 1
	for i < len(words) {
		v, ok := words[i].text, words[i].read
		if !ok {
			// After -c, the string itself is read below.
			if isString {
				break
			}
			unread()
			return
		}
		if v == "" || v[0] != '-' && v[0] != '+' {
			break
		}
		i++
		if v == "--" || v == "-" {
			break
		}
		name := strings.TrimLeft(v, "-")
		take := 0
		switch {
		case v[0] == '-' && bashFlags[name]:
		case v[0] == '-' && bashValues[name]:
			if i < len(words) {
				r.script(words[i], words)
			}
			take = 1
		case strings.HasPrefix(v, "--") || len(v) == 1 || strings.Trim(v[1:], bashLetters) != "":
			unread()
			return
		default:
			isString = isString || strings.Contains(v[1:], "c")
			take = strings.Count(v, "o") + strings.Count(v, "O")
		}
		for ; take > 0 && i < len(words); take-- {
			if !words[i].read {
				unread()
				return
			}
			i++
		}
	}
	if i >= len(words) {
		return
	}
	if !isString {
		r.script(words[i], words)
		return
	}
	if !words[i].read {
		r.find("command-approval-gate cannot read the command string of this `%s -c`: %s", tool, shown(words))
		return
	}
	r.nested(words[i].text, tool+" -c")
}

// otherShell checks a call of a shell whose syntax command-approval-gate does not read: only
// a script file with no option before it.
func (r *reader) otherShell(tool string, words []arg) {
	if len(words) == 1 {
		return
	}
	if v := words[1].text; !words[1].read || v != "" && (v[0] == '-' || v[0] == '+') {
		r.find("command-approval-gate does not read a `%s` call with options: %s", tool, shown(words))
		return
	}
	r.script(words[1], words)
}
