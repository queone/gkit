package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const policyVersion = 1

// policy is one repository's policy file. A policy that extends a base holds
// no scripts or environment of its own: it takes the base's, under its repo.
type policy struct {
	Version     int        `json:"version"`
	Repo        string     `json:"repo"`
	Extends     *string    `json:"extends"` // the base, from the policy file's folder
	Scripts     []script   `json:"scripts"`
	Environment []variable `json:"environment"`

	seen map[string]*script // protected script of each file already checked
	runs map[string]bool    // whether each of them is a program
}

// script is a protected script.
type script struct {
	Path     string     `json:"path"`      // from the policy file's folder
	Reason   string     `json:"reason"`    // shown when cmdgate blocks
	ReadOnly [][]string `json:"read_only"` // each form's words after the path

	file string      // absolute path
	info os.FileInfo // nil when the file does not exist
}

// variable is an environment variable, or every one with a prefix, that
// cancels a read-only form's pass unless it holds the allowed value.
type variable struct {
	Name   string  `json:"name"`
	Prefix string  `json:"prefix"`
	Allow  *string `json:"allow"`
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// loadPolicy reads and checks the policy file, and the base it extends. The
// JSON reader refuses a repeated field, an unknown one, and one whose letter
// case differs.
func loadPolicy(path string) (*policy, error) {
	p, err := readPolicy(path)
	if err != nil || p.Extends == nil {
		return p, err
	}
	fail := func(err error) (*policy, error) {
		return nil, fmt.Errorf("the policy %s extends %s: %w", path, *p.Extends, err)
	}
	// Resolve links before any .., in both paths, as the shell would open the
	// file, and so that the base's script paths start from its own folder.
	// Dir and Join would apply a .. before a link does.
	folder, _ := filepath.Split(path)
	file, err := filepath.EvalSymlinks(folder + *p.Extends)
	if err != nil {
		return fail(fmt.Errorf("read the base: %w", err))
	}
	base, err := readPolicy(file)
	if err != nil {
		return fail(err)
	}
	if base.Extends != nil {
		return fail(fmt.Errorf("the base %s extends another policy, and a base must not; fix the base", file))
	}
	p.Scripts, p.Environment = base.Scripts, base.Environment
	return p, nil
}

// readPolicy reads and checks one policy file, without its base.
func readPolicy(path string) (*policy, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the policy: %w", err)
	}
	fail := func(format string, a ...any) (*policy, error) {
		return nil, fmt.Errorf("the policy %s is not valid: %s; fix the file", path, fmt.Sprintf(format, a...))
	}
	// Read the version first, so a later version says so instead of failing
	// on a field that this one does not have. The raw values tell a field
	// given as null or empty from a missing one.
	var v struct {
		Version     *int           `json:"version"`
		Extends     jsontext.Value `json:"extends"`
		Scripts     jsontext.Value `json:"scripts"`
		Environment jsontext.Value `json:"environment"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return fail("%v", err)
	}
	if v.Version == nil || *v.Version != policyVersion {
		return fail("version must be %d", policyVersion)
	}
	p := &policy{seen: map[string]*script{}, runs: map[string]bool{}}
	if err := json.Unmarshal(b, p, json.RejectUnknownMembers(true)); err != nil {
		return fail("%v", err)
	}
	if !repoPattern.MatchString(p.Repo) {
		return fail("repo %q is not OWNER/NAME", p.Repo)
	}
	if v.Extends != nil {
		e := ""
		if p.Extends != nil {
			e = *p.Extends
		}
		if base := filepath.Base(e); filepath.IsAbs(e) || base == "." || base == ".." || strings.HasSuffix(e, "/") {
			return fail("extends %s must name a policy file by its path from this file's folder", v.Extends)
		}
		if v.Scripts != nil {
			return fail("it extends a base, so it takes scripts from the base and must not hold them")
		}
		if v.Environment != nil {
			return fail("it extends a base, so it takes environment from the base and must not hold it")
		}
		return p, nil
	}
	if len(p.Scripts) == 0 {
		return fail("scripts names no script")
	}
	folder, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("find the policy's folder: %w", err)
	}
	for i := range p.Scripts {
		s := &p.Scripts[i]
		if base := filepath.Base(s.Path); filepath.IsAbs(s.Path) || base == "." || base == ".." || strings.HasSuffix(s.Path, "/") {
			return fail("script path %q must name a file by its path from the policy file's folder", s.Path)
		}
		if strings.TrimSpace(s.Reason) == "" {
			return fail("script %s has no reason", s.Path)
		}
		s.file = filepath.Join(folder, s.Path)
		// Without the file, cmdgate still knows the script by its name.
		s.info, err = statFile(s.file)
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, fmt.Errorf("check the protected script: %w", err)
		}
	}
	for _, e := range p.Environment {
		if (e.Name == "") == (e.Prefix == "") {
			return fail("each environment entry needs a name or a prefix, and not both")
		}
	}
	return p, nil
}

// named returns the protected script whose file name is name's, in any letter
// case, since macOS ignores case.
func (p *policy) named(name string) *script {
	for i := range p.Scripts {
		if strings.EqualFold(filepath.Base(p.Scripts[i].Path), name[strings.LastIndexByte(name, '/')+1:]) {
			return &p.Scripts[i]
		}
	}
	return nil
}

// statFile is a variable so that a test can make a lookup fail.
var statFile = os.Stat

// unusable reports whether err means that the shell cannot run the file
// either. After any other error, a second try could find the file.
func unusable(err error) bool {
	return slices.ContainsFunc([]error{os.ErrNotExist, os.ErrPermission, syscall.ENOTDIR, syscall.ELOOP, syscall.ENAMETOOLONG, syscall.EINVAL},
		func(e error) bool { return errors.Is(err, e) })
}

// reached returns the protected script whose file is at path, directly or
// through a symbolic or hard link. It returns an error when cmdgate cannot
// tell which file that is.
func (p *policy) reached(path string) (*script, error) {
	if s, ok := p.seen[path]; ok {
		return s, nil
	}
	info, err := statFile(path)
	if err != nil {
		if !unusable(err) {
			return nil, err
		}
		p.seen[path] = nil
		return nil, nil
	}
	var found *script
	for i := range p.Scripts {
		if p.Scripts[i].info != nil && os.SameFile(info, p.Scripts[i].info) {
			found = &p.Scripts[i]
			break
		}
	}
	p.seen[path] = found
	p.runs[path] = info.Mode().IsRegular() && info.Mode().Perm()&0o111 == 0o111
	return found, nil
}

// isProgram reports whether a PATH search surely stops at path.
func (p *policy) isProgram(path string) bool {
	_, err := p.reached(path)
	return err == nil && p.runs[path]
}

// readOnly returns the script that path names, when args is one of its
// read-only forms. path must name the script's own place, not a link to it.
func (p *policy) readOnly(path string, args []string) *script {
	s, err := p.reached(path)
	if err != nil || s == nil || filepath.Base(path) != filepath.Base(s.file) ||
		!slices.ContainsFunc(s.ReadOnly, func(form []string) bool { return slices.Equal(form, args) }) {
		return nil
	}
	// Cut the name as written: Dir would apply a .. before a link does.
	folder, err := statFile(path[:strings.LastIndexByte(path, '/')+1])
	if err != nil {
		return nil
	}
	own, err := statFile(filepath.Dir(s.file))
	if err != nil || !os.SameFile(folder, own) {
		return nil
	}
	return s
}

// cancels returns the names in environ that cancel a read-only form's pass.
// An entry by name decides before one by prefix, and a longer prefix before
// a shorter one.
func (p *policy) cancels(environ []string) []string {
	var out []string
	for _, pair := range environ {
		name, value, _ := strings.Cut(pair, "=")
		var match *variable
		for i := range p.Environment {
			e := &p.Environment[i]
			if e.Name != "" && e.Name == name {
				match = e
				break
			}
			if e.Prefix != "" && strings.HasPrefix(name, e.Prefix) && (match == nil || len(e.Prefix) > len(match.Prefix)) {
				match = e
			}
		}
		if match != nil && (match.Allow == nil || *match.Allow != value) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
