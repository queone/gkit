package main

import (
	"path/filepath"
	"strings"
)

const defaultPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// lookup says how a shell finds the file that a name stands for.
type lookup int

const (
	asCommand lookup = iota // a bare name is on PATH
	asScript                // a bare name is in the folder, or on PATH
	asFile                  // a bare name is in the folder
)

// Prefer the actual file's reason when several scripts share a filename.
// The filename still protects a missing script or one in another checkout.
func (r *reader) protected(name string, how lookup) (*script, bool) {
	s, unsure := r.resolve(name, how)
	if s == nil {
		s = r.policy.named(name)
	}
	return s, s == nil && unsure
}

func (r *reader) resolve(name string, how lookup) (*script, bool) {
	if how == asFile || strings.Contains(name, "/") {
		return r.lookup(name)
	}
	if how == asScript {
		if s, unsure := r.lookup(name); s != nil || unsure {
			return s, unsure
		}
	}
	for _, dir := range r.path {
		if dir == "" {
			dir = "."
		}
		path := dir + "/" + name
		if s, unsure := r.lookup(path); s != nil || unsure {
			return s, unsure
		}
		if !filepath.IsAbs(path) {
			path = r.cwd + "/" + path
		}
		if r.policy.isProgram(path) {
			break
		}
	}
	return nil, false
}

// Keep .. intact so the filesystem resolves symbolic links before it.
func (r *reader) lookup(path string) (*script, bool) {
	if !filepath.IsAbs(path) {
		if r.cwd == "" {
			return nil, true
		}
		path = r.cwd + "/" + path
	}
	s, err := r.policy.reached(path)
	return s, err != nil
}
