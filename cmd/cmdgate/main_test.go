package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/queone/gkit/approval"
	"mvdan.cc/sh/v3/syntax"
)

// The test binary acts as a fake nod when it runs under the name nod, and as
// cmdgate when asGate is set.
const (
	asGate  = "GATE_TEST_GATE"
	nodMode = "GATE_TEST_NOD"  // sign, none, forge, sleep, or late
	nodHome = "GATE_TEST_HOME" // folder with signing.pem and the log
)

func TestMain(m *testing.M) {
	switch {
	case filepath.Base(os.Args[0]) == "nod":
		os.Exit(fakeNod(os.Args[1:]))
	case os.Getenv(asGate) != "":
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeNod(args []string) int {
	home := os.Getenv(nodHome)
	log, err := os.OpenFile(filepath.Join(home, "asked"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil || len(args) != 3 || args[0] != "approve" {
		return 3
	}
	fmt.Fprintln(log, os.Getpid())
	log.Close()
	body, err := os.ReadFile(args[1])
	if err != nil {
		return 3
	}
	os.WriteFile(filepath.Join(home, "request"), body, 0o600)
	mode := os.Getenv(nodMode)
	switch mode {
	case "none":
		return 1
	case "sleep":
		time.Sleep(time.Minute)
		return 0
	}
	b, err := os.ReadFile(filepath.Join(home, "signing.pem"))
	if err != nil {
		return 3
	}
	block, _ := pem.Decode(b)
	k, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return 3
	}
	if mode == "forge" {
		body = append(body, ' ')
	}
	// Sign after the prefix of the request's format, as nod does.
	var declared struct {
		Format string `json:"format"`
	}
	if json.Unmarshal(body, &declared) != nil {
		return 3
	}
	prefix := declared.Format + "\n"
	d := sha256.Sum256(append([]byte(prefix), body...))
	sig, err := ecdsa.SignASN1(rand.Reader, k, d[:])
	if err != nil || os.WriteFile(args[2], sig, 0o600) != nil {
		return 3
	}
	if mode == "late" { // the signature is there, and nod ends after the deadline
		time.Sleep(time.Minute)
	}
	return 0
}

// box is one test's repository, home folder, and fake nod.
type box struct {
	home, repo string
	script     string // the protected script's path from repo
	policy     string
	cwd        string // the hook's folder, when it is not repo
	vars       map[string]string
}

const releasePolicy = `{"version": 1, "repo": "owner/app",
 "scripts": [{"path": "deploy/release.sh", "reason": "deploy/release.sh changes the live site", "read_only": [["status"], ["backup", "check"]]}],
 "environment": [{"name": "APP_HOST"}, {"name": "APP_ENV", "allow": "test"},
   {"prefix": "CLOUD_CI_", "allow": "ci"}, {"prefix": "CLOUD_", "allow": "none"}, {"prefix": "CLOUD_DEV_", "allow": "dev"},
   {"name": "CLOUD_PROFILE", "allow": "app"}]}`

const publishPolicy = `{"version": 1, "repo": "owner/site",
 "scripts": [{"path": "lint.sh", "reason": "lint"}, {"path": "ops/www/publish", "reason": "ops/www/publish sends the site to every reader"}]}`

func newBox(t *testing.T, script, policy string) *box {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &box{home: filepath.Join(root, "home"), repo: filepath.Join(root, "repo"), script: script}
	b.policy = filepath.Join(b.repo, "cmdgate.json")
	name := filepath.Base(script)
	b.write(t, filepath.Join(b.repo, script), "#!/bin/sh\n")
	b.write(t, b.policy, policy)
	for _, f := range []string{"tool", "bin/plain", "sub/tool", "x/keep", "safe/linked"} {
		b.write(t, filepath.Join(b.repo, f), "#!/bin/sh\n")
	}
	full := filepath.Join(b.repo, script)
	for _, link := range []string{"soft", "bin/linked", "sub/deep/soft-only-there", "wrap/timeout", "wrap/env", "wrap/bash"} {
		b.mkdir(t, filepath.Dir(filepath.Join(b.repo, link)))
		if err := os.Symlink(full, filepath.Join(b.repo, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, link := range []string{"hard", "bin/hardlinked"} {
		if err := os.Link(full, filepath.Join(b.repo, link)); err != nil {
			t.Fatal(err)
		}
	}
	b.mkdir(t, b.home)
	if err := os.Symlink(filepath.Dir(full), filepath.Join(b.repo, "folder")); err != nil {
		t.Fatal(err)
	}
	b.mkdir(t, filepath.Join(b.home, "path"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(b.home, "path", "nod")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(full, filepath.Join(b.home, "from-home")); err != nil {
		t.Fatal(err)
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalECPrivateKey(k)
	pub, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	b.write(t, filepath.Join(b.home, "signing.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})))
	b.write(t, filepath.Join(b.home, "config/nod/nod.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})))
	b.vars = map[string]string{
		"PATH": filepath.Join(b.home, "path"), "HOME": b.home, "TMPDIR": filepath.Join(b.home, "tmp"),
		"XDG_CONFIG_HOME": filepath.Join(b.home, "config"), "XDG_STATE_HOME": filepath.Join(b.home, "state"),
		"CDPATH": "", nodHome: b.home, nodMode: "none", "NAME": name,
	}
	b.mkdir(t, b.vars["TMPDIR"])
	return b
}

func (b *box) mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func (b *box) write(t *testing.T, path, text string) {
	t.Helper()
	b.mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

// use sets the box's variables in this process.
func (b *box) use(t *testing.T) {
	t.Helper()
	for name, value := range b.vars {
		t.Setenv(name, value)
	}
}

func (b *box) hookInput(t *testing.T, command string) string {
	t.Helper()
	cwd := b.repo
	if b.cwd != "" {
		cwd = b.cwd
	}
	out, err := json.Marshal(map[string]any{
		"session_id": "s1", "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_input": map[string]any{"command": command, "description": "Try it"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// hook runs cmdgate in this process and returns its exit status and output.
func (b *box) hook(t *testing.T, command string) (int, string) {
	t.Helper()
	return b.raw(b.hookInput(t, command), "-p", b.policy)
}

func (b *box) raw(in string, args ...string) (int, string) {
	var out, errs bytes.Buffer
	code := run(args, strings.NewReader(in), &out, &errs)
	return code, out.String() + errs.String()
}

// asked returns the process ids of the fake nods since the last call.
func (b *box) asked(t *testing.T) []int {
	t.Helper()
	path := filepath.Join(b.home, "asked")
	text, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	var out []int
	for line := range strings.FieldsSeq(string(text)) {
		pid, err := strconv.Atoi(line)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, pid)
	}
	return out
}

// reason returns the message of a deny decision, or fails the test.
func reason(t *testing.T, code int, out string) string {
	t.Helper()
	var d struct {
		Output struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("exit %d, output %q is not a decision: %v", code, out, err)
	}
	if code != 0 || d.Output.Event != "PreToolUse" || d.Output.Decision != "deny" || !strings.HasPrefix(d.Output.Reason, "cmdgate: ") {
		t.Fatalf("exit %d, decision %+v, want a deny", code, d)
	}
	return d.Output.Reason
}

// check runs each command: one that must ask starts one fake nod, which
// declines, and any other prints nothing. S is the protected script's path, N
// its name, D its folder, and R the repository.
func (b *box) check(t *testing.T, asks bool, commands ...string) {
	t.Helper()
	fill := strings.NewReplacer("{S}", b.script, "{N}", filepath.Base(b.script), "{D}", filepath.Dir(b.script), "{R}", b.repo)
	for _, c := range commands {
		c = fill.Replace(c)
		code, out := b.hook(t, c)
		n := len(b.asked(t))
		if !asks {
			if code != 0 || out != "" || n != 0 {
				t.Errorf("%s\n  exit %d, output %q, asked %d times; want silence", c, code, out, n)
			}
			continue
		}
		if n != 1 {
			t.Errorf("%s\n  asked %d times, output %q; want one request", c, n, out)
			continue
		}
		reason(t, code, out)
	}
}

// protectedForms each run the protected script, or hold a part that could.
var protectedForms = []string{
	"{S}", "./{S} prod", "{R}/{S}", "/somewhere/else/{N}", "{N}", `"{S}" prod`, `'{S}'`, `{D}"/{N}"`, "{D}/\\{N}",
	"$HOME/x/{N}", "~/x/{N}",
	// Chains, pipes, and shell forms.
	"ls && {S}", "ls; {S}", "ls || {S}", "ls | {S}", "{S} | cat", "{S} &", "! {S}", "( {S} )", "{ {S}; }",
	"echo $({S})", "echo \"$({S})\"", "echo `{S}`", "cat <({S})", "X=$({S})", "export X=$({S})", "ls > $({S})",
	"[[ -n $({S}) ]]", "echo $(( $({S}) + 1 ))", "echo ${X:-$({S})}", "A=($({S}))",
	"echo ${X:$({S})}", "echo ${X/a/$({S})}", "echo ${A[$({S})]}",
	"if {S}; then ls; fi", "if ls; then {S}; fi", "if ls; then ls; else {S}; fi", "if ls; then ls; elif {S}; then ls; fi",
	"for i in 1; do {S}; done", "for i in $({S}); do ls; done", "for ((i=0;i<1;i++)); do {S}; done",
	"while {S}; do ls; done", "until ls; do {S}; done", "case x in x) {S};; esac", "case x in $({S})) ls;; esac",
	"f() { {S}; }", "f() { {S}; }; f", "time {S}", "coproc {S}", "select i in 1; do {S}; done",
	// Wrappers.
	"timeout 5 {S}", "timeout -s KILL -k 3 5 {S}", "timeout --signal=KILL 5 {S}", "timeout --kill-after 3 5 {S}", "gtimeout 5 {S}",
	"/usr/bin/timeout 5 {S}", "nohup {S}", "nice {S}", "nice -n 5 {S}", "nice -5 {S}", "command {S}", "command -p {S}",
	"exec {S}", "exec -a x {S}", "env {S}", "env -i A=1 {S}", "env -u X A=1 B=2 {S}", "env A=\"$X\" {S}", "env -- {S}",
	"/usr/bin/time -p {S}", "timeout 5 env A=1 nice {S}", "A=1 {S}",
	"/usr/bin/command {S}", "env /usr/bin/command -p {S}", "/bin/exec {S}",
	// Shells and command strings.
	"bash {S}", "sh ./{S}", "bash -x {S}", "bash -eo pipefail {S}", "bash --norc {S}", "zsh {S}", "dash {S}", "source {S}", ". {S}",
	"bash --rcfile {S} -ic true", "bash --init-file {S} -i", "bash -rcfile ./soft", "csh {S}", "tcsh {S}",
	"source -p {D} {N}", ". -p {D} {N}", "source -p{D} {N}", "source -p \"$path\" tool",
	"bash -c '{S}'", `sh -c "{S} prod"`, "bash -lc 'ls && {S}'", "bash -euxo pipefail -c '{S}'", "bash -c -- '{S}'", "eval {S}", "eval 'ls; {S}'",
	`bash -c "sh -c '{S}'"`, `bash -c "sh -c \"eval {S}\""`, "timeout 5 bash -c '{S}'",
	// Files that the next command could run.
	"ln {S} x/y", "ln -s {R}/{S} x/y", "cp {S} x/y", "cp -p {S} x/y", "mv {S} x/y", "cp x/keep {S}", "cp -t x {S}", "gcp {S} x/y",
	"cp soft x/y",
	// Parts that cmdgate cannot read.
	"$X", "$X prod", `"$X"`, "$(which ls)", "{D}/*", "dep*/run", "./{a,b}", "~other/x", "=x", "bash $X", "bash -c \"$X\"", "bash --what x",
	"eval \"$X\"", "zsh -c 'ls'", "timeout $X ls", "timeout --what 5 ls", "env -S 'ls -l'", "source $X", "source <(ls)",
	"bash -c 'bash -c \"bash -c \\\"bash -c ls\\\"\"'", "timeout -s \"$signal\" 5 ls", "env -C \"$dir\" ls", "bash -o \"$opt\" tool",
	"X=./tool; $X", "X=./tool; \"$X\" a", "$HOME/x/y", "$'\\x6c\\x73'", "`echo \\$X`",
	// A backslash inside backquotes can change a bare or double-quoted command name.
	"echo `t\\ool`", "echo `\"t\\ool\"`",
}

// harmlessForms are close to protectedForms, and run, link, copy, and move no
// protected script.
var harmlessForms = []string{
	"ls", "ls -l && git status", "cat {S}", "git add {S}", "chmod +x {S}", "echo {S}", "echo '{S} prod'", "rg -n release {S}", "{S}x", "x{N}",
	"echo $({D}/x)", "for i in {S}; do echo $i; done", "ls # {S}", "cat <<'E'\n{S}\n$({S})\nE", "./tool {S}", "test -x {S}", "[ -x {S} ]",
	"timeout 5 ls {S}", "env A=1 ls", "env A=\"$X\" ls", "command -v {S}", "xargs -n1 ls", "nohup ls", "time ls", "sudo -u root ls",
	"bash tool", "bash -n tool", "bash -c 'ls {S}'", "sh -c 'echo {S}'", "eval ls", "eval", "bash", "bash --version", "zsh tool", "source tool", ". ./tool",
	"source -p sub tool", ". -psub tool", "bash --rcfile tool -ic true", "csh tool", "tcsh tool", "/usr/bin/command ls",
	"xargs {S}", "sudo -u root {S}", "trap '{S}' EXIT", "alias x={S}", "cp $X x/y", "ln -s \"$X\" y", "xargs -I{} sh -c 'echo {}'", "trap - EXIT", "trap 'rm -rf \"$X\"' EXIT", "alias x=ls", "alias",
	"ln -s tool y", "cp tool x/y", "mv tool y", "cp tool \"$X\"", "cp -R x \"$X/y\"", "bash -c \"echo \\\"hi\\\"\"",
	"echo $X \"$X\" $(ls $X)", "f() { ls; }; f", "[[ a == b* ]]", "((x = 1))", "let x=1", "export A=$X",
	"", "# {S}", "X=1", "> x/log", "./tool *.go", "\\ls",
}

//gavel:serial sets environment variables
func TestProtectedCommandsAskAndOthersStaySilent(t *testing.T) {
	for _, c := range []struct{ script, policy string }{{"deploy/release.sh", releasePolicy}, {"ops/www/publish", publishPolicy}} {
		t.Run(filepath.Base(c.script), func(t *testing.T) {
			b := newBox(t, c.script, c.policy)
			b.use(t)
			b.check(t, true, protectedForms...)
			b.check(t, false, harmlessForms...)
		})
	}
	t.Run("line break", func(t *testing.T) {
		// A request holds one line, so cmdgate blocks these and asks nobody.
		b := newBox(t, "deploy/release.sh", releasePolicy)
		b.use(t)
		for _, c := range []string{"ls\ndeploy/release.sh prod", "cat <<E\n$(deploy/release.sh)\nE", "cat <<E | tee x/log\n`deploy/release.sh`\nE"} {
			code, out := b.hook(t, c)
			if n := len(b.asked(t)); n != 0 || !strings.Contains(reason(t, code, out), "line break") {
				t.Errorf("%q: asked %d times, output %q", c, n, out)
			}
		}
	})
	t.Run("other letter case", func(t *testing.T) {
		b := newBox(t, "deploy/release.sh", releasePolicy)
		b.use(t)
		b.check(t, true, "deploy/RELEASE.sh", "Release.SH", "BASH deploy/release.sh")
	})
}

//gavel:serial sets environment variables
func TestLinksUseTheHooksFolderAndPath(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	b.use(t)
	t.Setenv("PATH", b.vars["PATH"]+":"+b.repo+"/bin")
	for _, link := range []struct{ file, bin string }{{"soft", "linked"}, {"hard", "hardlinked"}, {"tool", "plain"}} {
		t.Run(link.file, func(t *testing.T) {
			protected := link.file != "tool"
			wrapper := filepath.Join(b.repo, link.file+"-wrapper", "timeout")
			b.mkdir(t, filepath.Dir(wrapper))
			if err := os.Link(filepath.Join(b.repo, link.file), wrapper); err != nil {
				t.Fatal(err)
			}
			fill := strings.NewReplacer("{L}", link.file, "{B}", link.bin)
			for _, c := range []string{
				"./{L}", "{R}/{L}", "sub/../{L}", "{B}", "bash {B}", "bash {L}", "bash ./{L}", "source {L}",
				"timeout 5 ./{L}", "{L}-wrapper/timeout 5 ls", "bash -c './{L}'", "eval ./{L}",
				"ln {L} y", "ln -s {L} y", "cp {L} y", "mv {L} y", "cp tool {L}", "env S=x cp {L} y",
				"cd sub && ./{L}", "env -C sub ./{L}", "PATH=/x; {B}", "env PATH=/x {B}", "cd / && {B}",
			} {
				b.check(t, protected, fill.Replace(c))
			}
		})
	}
	b.check(t, true, "wrap/timeout 5 ls", "wrap/env ls", "wrap/bash tool", "~/from-home",
		"cd \"$dir\"; ./{N}", "cd \"$dir\"; ./soft", "cd /; ./hard", "env -C sub {N}")
	b.check(t, false, "cd \"$dir\"; ./other", "cd sub/deep && ./soft-only-there", "cd sub && ../soft",
		"env -C sub ../hard", "PATH={R}/wrap; timeout 5 ls", "PATH=$X; ls", "D=sub; cd $D; ./tool",
		"cd sub; f() { ../soft; }; f", "trap './soft' EXIT", "alias x=./hard", "xargs ./soft")
	t.Run("relative PATH", func(t *testing.T) {
		t.Setenv("PATH", b.vars["PATH"]+":bin")
		b.check(t, true, "linked", "hardlinked", "cd /; linked")
		b.check(t, false, "plain")
	})
	t.Run("first program on PATH", func(t *testing.T) {
		t.Setenv("PATH", b.vars["PATH"]+":"+b.repo+"/safe:"+b.repo+"/bin")
		b.check(t, false, "linked", "linked prod > x/log", "timeout 5 linked", "ls; linked", "bash -c 'ls; linked'")
	})
	t.Run("no folder in the input", func(t *testing.T) {
		for _, c := range []string{"./tool", "deploy/release.sh status"} {
			code, out := b.raw(fmt.Sprintf(`{"session_id":"s1","tool_input":{"command":%q}}`, c), "-p", b.policy)
			if n := len(b.asked(t)); n != 1 {
				t.Fatalf("%s asked %d times: %d %q", c, n, code, out)
			}
		}
	})
}

//gavel:serial sets environment variables
func TestReasonFollowsTheMatchedFile(t *testing.T) {
	b := newBox(t, "deploy/release.sh", `{"version":1,"repo":"owner/app","scripts":[
		{"path":"deploy/release.sh","reason":"deploy site"},
		{"path":"ops/release.sh","reason":"deploy app"}]}`)
	b.write(t, filepath.Join(b.repo, "ops/release.sh"), "#!/bin/sh\n")
	b.use(t)
	t.Setenv("PATH", b.vars["PATH"]+":"+b.repo+"/ops")
	for _, c := range []string{"ops/release.sh prod", "release.sh", "bash ops/release.sh", "cp ops/release.sh out"} {
		code, out := b.hook(t, c)
		if why := reason(t, code, out); !strings.Contains(why, "deploy app") || strings.Contains(why, "deploy site") {
			t.Errorf("%s gave %q", c, why)
		}
	}
}

//gavel:serial sets environment variables
func TestNodsAnswerDecides(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	b.use(t)
	t.Setenv(nodMode, "sign")
	if code, out := b.hook(t, "deploy/release.sh prod"); code != 0 || out != "" || len(b.asked(t)) != 1 {
		t.Fatalf("approved: exit %d, output %q, want silence after one request", code, out)
	}
	for mode, want := range map[string]string{
		"none": "the person declined, or nod refused the request", "forge": "signature does not verify",
	} {
		t.Setenv(nodMode, mode)
		code, out := b.hook(t, "deploy/release.sh prod")
		if n := len(b.asked(t)); n != 1 {
			t.Errorf("%s: asked %d times", mode, n)
		}
		why := reason(t, code, out)
		for _, w := range []string{want, "deploy/release.sh changes the live site", "`deploy/release.sh prod`"} {
			if !strings.Contains(why, w) {
				t.Errorf("%s: reason %q lacks %q", mode, why, w)
			}
		}
	}
}

// An approval records its one-time value under nod/ in the XDG state folder,
// or under ~/.local/state/nod when XDG_STATE_HOME is empty, and reads its key
// from nod/ in the matching config folder.
//
//gavel:serial sets environment variables
func TestApprovalsRecordUnderNodFolders(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	b.use(t)
	t.Setenv(nodMode, "sign")
	records := func(dir string) int {
		entries, _ := os.ReadDir(dir)
		return len(entries)
	}
	xdg := filepath.Join(b.home, "state", "nod", "nonces")
	if code, out := b.hook(t, "deploy/release.sh prod"); code != 0 || out != "" || records(xdg) != 1 {
		t.Fatalf("with XDG set: exit %d, output %q, %d records in %s; want one", code, out, records(xdg), xdg)
	}
	key, err := os.ReadFile(filepath.Join(b.home, "config", "nod", "nod.pem"))
	if err != nil {
		t.Fatal(err)
	}
	b.write(t, filepath.Join(b.home, ".config", "nod", "nod.pem"), string(key))
	if err := os.Remove(filepath.Join(b.home, "config", "nod", "nod.pem")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	home := filepath.Join(b.home, ".local", "state", "nod", "nonces")
	if code, out := b.hook(t, "deploy/release.sh prod"); code != 0 || out != "" || records(home) != 1 || records(xdg) != 1 {
		t.Fatalf("with XDG empty: exit %d, output %q, %d records in %s and %d in %s; want one each", code, out, records(home), home, records(xdg), xdg)
	}
}

//gavel:serial sets environment variables
func TestTheRequestHoldsTheWholeCommand(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	b.use(t)
	t.Setenv(nodMode, "sign")
	ask := func(command, description string) (approval.Request, int, string, int) {
		t.Helper()
		in, err := json.Marshal(map[string]any{"session_id": "session-7", "cwd": b.repo,
			"tool_input": map[string]any{"command": command, "description": description}})
		if err != nil {
			t.Fatal(err)
		}
		code, out := b.raw(string(in), "-p", b.policy, "-t", "40s")
		var r approval.Request
		if body, err := os.ReadFile(filepath.Join(b.home, "request")); err == nil {
			if err := json.Unmarshal(body, &r); err != nil {
				t.Fatal(err)
			}
			os.Remove(filepath.Join(b.home, "request"))
		}
		return r, code, out, len(b.asked(t))
	}

	before := time.Now()
	r, code, out, n := ask("cd deploy && ./release.sh  prod", "Release\nthe app")
	after := time.Now()
	if code != 0 || out != "" || n != 1 {
		t.Fatalf("exit %d, output %q, asked %d times", code, out, n)
	}
	if r.Action != approval.RunCommand || r.Repo != "owner/app" || r.Scope != "session-7" || r.Target != "cd deploy && ./release.sh  prod" || r.Reason != "Release the app" {
		t.Fatalf("request %+v", r)
	}
	// The request is v2: cmdgate's finding on one line, apart from the agent's reason.
	const finding = "deploy/release.sh changes the live site; this command runs it: `./release.sh prod`"
	if r.Format != approval.FormatV2 || r.Finding == nil || *r.Finding != finding {
		got := "<nil>"
		if r.Finding != nil {
			got = *r.Finding
		}
		t.Fatalf("format %q, finding %q; want %q, %q", r.Format, got, approval.FormatV2, finding)
	}
	// The request ends with cmdgate's work, a margin before its deadline.
	expires, err := time.Parse(time.RFC3339, r.ExpiresAt)
	if err != nil || expires.Before(before.Add(40*time.Second-margin-time.Second)) || expires.After(after.Add(40*time.Second-margin)) {
		t.Fatalf("expires %s after %s, want about %s", r.ExpiresAt, before.UTC(), 40*time.Second-margin)
	}

	const limit = 4096
	longest := "deploy/release.sh " + strings.Repeat("x", limit-len("deploy/release.sh "))
	if r, code, out, n := ask(longest, strings.Repeat("a", maxDescription-1)+"\u00e9 and more"); code != 0 || out != "" || n != 1 ||
		r.Target != longest || r.Reason != strings.Repeat("a", maxDescription-1) {
		t.Fatalf("longest command: exit %d, output %q, asked %d times, reason of %d bytes", code, out, n, len(r.Reason))
	}
	if _, code, out, n := ask(longest+"x", ""); n != 0 || !strings.Contains(reason(t, code, out), "over 4096 bytes") {
		t.Fatalf("one byte over: exit %d, output %q, asked %d times", code, out, n)
	}
	// A long command that needs no approval has no limit.
	if _, code, out, n := ask("echo "+longest, ""); code != 0 || out != "" || n != 0 {
		t.Fatalf("long harmless command: exit %d, output %q, asked %d times", code, out, n)
	}
}

//gavel:serial sets environment variables
func TestReadOnlyFormsPass(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	b.use(t)
	forms := []string{"deploy/release.sh status", "./deploy/release.sh backup check", "{R}/deploy/release.sh status", "deploy/release.sh status >> x/log", "timeout 30 deploy/release.sh status",
		"gtimeout -k 5 30 deploy/release.sh status", "deploy/release.sh status > x/log", "deploy/release.sh status > x/log 2>&1", "folder/release.sh status",
		"'deploy/release.sh' \"status\""}
	b.check(t, false, forms...)
	b.check(t, true,
		"deploy/release.sh", "deploy/release.sh status now", "deploy/release.sh backup", "deploy/release.sh 'backup check'", "deploy/release.sh $X", "deploy/release.sh status $X",
		"A=1 deploy/release.sh status", "export A=1; deploy/release.sh status", "A=1; deploy/release.sh status", "env A=1 deploy/release.sh status", "env deploy/release.sh status",
		"cd /; deploy/release.sh status", "ls && deploy/release.sh status", "deploy/release.sh status | cat", "deploy/release.sh status && ls", "! deploy/release.sh status",
		"deploy/release.sh status &", "deploy/release.sh status {fd}> x/log", "deploy/release.sh status > $(deploy/release.sh prod)", "nice deploy/release.sh status",
		"timeout 5 nice deploy/release.sh status", "bash deploy/release.sh status", "bash -c 'deploy/release.sh status'", "(deploy/release.sh status)", "release.sh status",
		"timeout 5 timeout 10 deploy/release.sh status", "timeout 5 deploy/release.sh status > soft",
		"deploy/release.sh status > deploy/release.sh", "deploy/release.sh status >> soft", "deploy/release.sh status > hard",
		"deploy/release.sh status > \"$LOG\"", "> x/log deploy/release.sh status", "deploy/release.sh > x/log status",
		"deploy/release.sh status > ./other/RELEASE.SH", "deploy/release.sh status > $(echo x/log)",
		"deploy/release.sh status <<< x",
		"./soft status", "./hard status", "/other/checkout/deploy/release.sh status", "wrap/timeout 5 deploy/release.sh status", "$(deploy/release.sh status)")

	for _, c := range []struct {
		name, value string
		asks        bool
	}{
		{"APP_HOST", "", true}, {"APP_HOST", "x", true}, {"APP_ENV", "test", false}, {"APP_ENV", "live", true}, {"APP_ENVIRONMENT", "live", false},
		{"CLOUD_REGION", "none", false}, {"CLOUD_REGION", "east", true}, {"CLOUD_PROFILE", "app", false}, {"CLOUD_PROFILE", "none", true}, {"OTHER", "x", false},
		// The longer prefix wins on either side of CLOUD_ in the policy.
		{"CLOUD_CI_HOST", "ci", false}, {"CLOUD_CI_HOST", "none", true},
		{"CLOUD_DEV_HOST", "dev", false}, {"CLOUD_DEV_HOST", "none", true},
	} {
		t.Run(c.name+"="+c.value, func(t *testing.T) {
			t.Setenv(c.name, c.value)
			b.check(t, c.asks, forms[0])
			if c.asks {
				if _, out := b.hook(t, forms[0]); !strings.Contains(out, "The environment sets "+c.name) {
					t.Errorf("output %q does not name %s", out, c.name)
				}
				b.asked(t)
			}
		})
	}
}

//gavel:serial sets environment variables
func TestAPolicyGuardsItsBaseUnderItsOwnRepo(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	base := b.policy
	// The workspace reaches the base through a link in a folder of its own,
	// and the hook runs there, so neither can stand in for the base's folder.
	b.cwd = filepath.Join(filepath.Dir(b.repo), "workspace")
	b.mkdir(t, filepath.Join(b.cwd, ".claude"))
	if err := os.Symlink(base, filepath.Join(b.cwd, ".claude", "base.json")); err != nil {
		t.Fatal(err)
	}
	b.policy = filepath.Join(b.cwd, ".claude", "cmdgate.json")
	b.write(t, b.policy, `{"version": 1, "repo": "owner/workspace", "extends": "base.json"}`)
	b.use(t)

	b.check(t, false, "ls", "{R}/deploy/release.sh status", "{R}/deploy/release.sh backup check")
	b.check(t, true, "{R}/deploy/release.sh prod", "{R}/deploy/release.sh logs", "release.sh", "$X")
	body, err := os.ReadFile(filepath.Join(b.home, "request"))
	if err != nil {
		t.Fatal(err)
	}
	var r approval.Request
	if err := json.Unmarshal(body, &r); err != nil || r.Repo != "owner/workspace" {
		t.Fatalf("request %+v, error %v; want the repo owner/workspace", r, err)
	}
	t.Run("environment", func(t *testing.T) {
		t.Setenv("APP_HOST", "x")
		b.check(t, true, "{R}/deploy/release.sh status")
	})
	// A change to the base alone reaches the workspace at once.
	b.write(t, base, strings.Replace(releasePolicy, `["status"]`, `["status"], ["logs"]`, 1))
	b.check(t, false, "{R}/deploy/release.sh logs")

	// A .. after a linked folder leaves the folder the link reaches, as in
	// the shell. Read before the link, it would name the workspace's own
	// policy, which extends a base and so cannot be one.
	if err := os.Symlink(filepath.Join(b.repo, "deploy"), filepath.Join(b.cwd, ".claude", "deploy")); err != nil {
		t.Fatal(err)
	}
	b.write(t, b.policy, `{"version": 1, "repo": "owner/workspace", "extends": "deploy/../cmdgate.json"}`)
	b.check(t, false, "{R}/deploy/release.sh logs")
	b.check(t, true, "{R}/deploy/release.sh prod")
	// The same holds for the policy's own path: this one reaches the
	// repository's ws.json, whose base is the repository's cmdgate.json.
	b.write(t, filepath.Join(b.repo, "ws.json"), `{"version": 1, "repo": "owner/workspace", "extends": "cmdgate.json"}`)
	b.policy = filepath.Join(b.cwd, ".claude", "deploy") + "/../ws.json"
	b.check(t, false, "{R}/deploy/release.sh logs")
	b.check(t, true, "{R}/deploy/release.sh prod")
}

//gavel:serial sets environment variables
func TestEveryOtherFailureBlocksWithoutAsking(t *testing.T) {
	const command = "deploy/release.sh prod"
	with := func(old, new string) func(*testing.T, *box) {
		return func(t *testing.T, b *box) {
			text := strings.Replace(releasePolicy, old, new, 1)
			if text == releasePolicy {
				t.Fatalf("the policy holds no %q", old)
			}
			b.write(t, b.policy, text)
		}
	}
	input := func(in string) func(*testing.T, *box) {
		return func(t *testing.T, b *box) { b.vars["input"] = in }
	}
	// extends makes the policy extend base.json beside it, with the fields given.
	extends := func(fields, base string) func(*testing.T, *box) {
		return func(t *testing.T, b *box) {
			b.write(t, filepath.Join(b.repo, "base.json"), base)
			b.write(t, b.policy, `{"version": 1, "repo": "owner/workspace", `+fields+`}`)
		}
	}
	for _, c := range []struct {
		name   string
		change func(*testing.T, *box)
		want   string
		// harmless reports that cmdgate blocks a harmless command too.
		harmless bool
	}{
		{"input is not JSON", input("x"), "cannot read the hook input", false},
		{"input is empty", input(""), "cannot read the hook input", false},
		{"oversized input", input(strings.Repeat(" ", maxInput+1)), "hook input is over", false},
		{"input has no command", input(`{"session_id":"s1","tool_input":{}}`), "no tool_input.command", false},
		{"command is no text", input(`{"session_id":"s1","tool_input":{"command":["ls"]}}`), "cannot read the hook input", false},
		{"command does not parse", input(`{"session_id":"s1","tool_input":{"command":"ls ("}}`), "the parser rejects this command", false},
		{"nested parse error", input(`{"session_id":"s1","cwd":"/","tool_input":{"command":"bash -c 'if'"}}`), "parser rejects", false},
		{"no session", input(`{"cwd":"/","tool_input":{"command":"release.sh"}}`), "scope is empty", false},
		{"line break", input(`{"session_id":"s1","cwd":"/","tool_input":{"command":"ls\nrelease.sh"}}`), "line break", false},
		{"no policy", func(t *testing.T, b *box) { os.Remove(b.policy) }, "read the policy", true},
		{"policy is not JSON", func(t *testing.T, b *box) { b.write(t, b.policy, "version: 1") }, "is not valid", true},
		{"policy version 2", with(`"version": 1`, `"version": 2, "new": true`), "version must be 1", true},
		{"policy without a version", with(`"version": 1, `, ``), "version must be 1", true},
		{"policy repeats a field", with(`"repo"`, `"repo": "a/b", "repo"`), "duplicate", true},
		{"policy repeats a script's field", with(`"reason"`, `"reason": "x", "reason"`), "duplicate", true},
		{"policy field in another case", with(`"scripts"`, `"Scripts"`), "Scripts", true},
		{"policy field is unknown", with(`"read_only"`, `"readonly"`), "readonly", true},
		{"policy repeats a field in another case", with(`"repo"`, `"Repo": "a/b", "repo"`), "Repo", true},
		{"policy repo", with(`owner/app`, `app`), "OWNER/NAME", true},
		{"policy without scripts", func(t *testing.T, b *box) { b.write(t, b.policy, `{"version":1,"repo":"a/b"}`) }, "names no script", true},
		{"extends is absolute", extends(`"extends": "/base.json"`, releasePolicy), `cmdgate.json is not valid: extends "/base.json" must name a policy file`, true},
		{"extends is empty", extends(`"extends": ""`, releasePolicy), `cmdgate.json is not valid: extends "" must name a policy file`, true},
		{"extends is null", extends(`"extends": null`, releasePolicy), `cmdgate.json is not valid: extends null must name a policy file`, true},
		{"extends is a folder", extends(`"extends": "x/.."`, releasePolicy), `cmdgate.json is not valid: extends "x/.." must name a policy file`, true},
		{"base is missing", extends(`"extends": "none.json"`, releasePolicy), "cmdgate.json extends none.json: read the base: lstat {R}/none.json: no such file or directory", true},
		{"base repo", extends(`"extends": "base.json"`, strings.Replace(releasePolicy, "owner/app", "app", 1)), `cmdgate.json extends base.json: the policy ` + "{R}" + `/base.json is not valid: repo "app" is not OWNER/NAME`, true},
		{"base extends", extends(`"extends": "base.json"`, `{"version": 1, "repo": "a/b", "extends": "x.json"}`), "cmdgate.json extends base.json: the base {R}/base.json extends another policy", true},
		{"extends beside scripts", extends(`"extends": "base.json", "scripts": []`, releasePolicy), "cmdgate.json is not valid: it extends a base, so it takes scripts from the base and must not hold them", true},
		{"extends beside null scripts", extends(`"extends": "base.json", "scripts": null`, releasePolicy), "cmdgate.json is not valid: it extends a base, so it takes scripts from the base", true},
		{"extends beside environment", extends(`"extends": "base.json", "environment": []`, releasePolicy), "cmdgate.json is not valid: it extends a base, so it takes environment from the base and must not hold it", true},
		{"extends beside null environment", extends(`"extends": "base.json", "environment": null`, releasePolicy), "cmdgate.json is not valid: it extends a base, so it takes environment from the base", true},
		{"script path is absolute", with(`"deploy/release.sh"`, `"/deploy/release.sh"`), "must name a file", true},
		{"script path is empty", with(`"deploy/release.sh"`, `""`), "must name a file", true},
		{"script path is a folder", with(`"deploy/release.sh"`, `"deploy/.."`), "must name a file", true},
		{"script without a reason", with(`"deploy/release.sh changes the live site"`, `" "`), "no reason", true},
		{"variable by name and prefix", with(`"name": "APP_HOST"`, `"name": "APP_HOST", "prefix": "A"`), "a name or a prefix", true},
		{"no nod", func(t *testing.T, b *box) { os.Remove(filepath.Join(b.home, "path", "nod")) }, "find nod", false},
		{"no key", func(t *testing.T, b *box) { os.RemoveAll(filepath.Join(b.home, "config")) }, "nod public key", false},
		{"failure inside cmdgate", func(t *testing.T, b *box) {
			parse := parseShell
			parseShell = func(string) (*syntax.File, error) { panic("forced") }
			t.Cleanup(func() { parseShell = parse })
		}, "cmdgate failed, so it blocks the command: forced", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBox(t, "deploy/release.sh", releasePolicy)
			c.change(t, b)
			in, given := b.vars["input"]
			delete(b.vars, "input")
			b.use(t)
			if !given {
				in = b.hookInput(t, command)
			}
			code, out := b.raw(in, "-p", b.policy)
			if n := len(b.asked(t)); n != 0 {
				t.Errorf("asked %d times", n)
			}
			if why, want := reason(t, code, out), strings.ReplaceAll(c.want, "{R}", b.repo); !strings.Contains(why, want) {
				t.Errorf("reason %q lacks %q", why, want)
			}
			if given {
				return
			}
			code, out = b.hook(t, "ls")
			if blocked := out != ""; code != 0 || blocked != c.harmless {
				t.Errorf("harmless command: exit %d, output %q, want blocked=%v", code, out, c.harmless)
			}
		})
	}
	t.Run("missing script file", func(t *testing.T) {
		b := newBox(t, "deploy/release.sh", releasePolicy)
		os.Remove(filepath.Join(b.repo, "deploy/release.sh"))
		b.use(t)
		b.check(t, true, command)
		b.check(t, false, "ls")
	})
	t.Run("policy in a folder of its own", func(t *testing.T) {
		b := newBox(t, "deploy/release.sh", releasePolicy)
		b.policy = filepath.Join(b.repo, ".agents", "cmdgate.json")
		b.write(t, b.policy, strings.Replace(releasePolicy, `"deploy/release.sh"`, `"../deploy/release.sh"`, 1))
		b.use(t)
		b.check(t, true, command, "./soft")
		b.check(t, false, "ls", "deploy/release.sh status")
	})
	t.Run("file lookup fails", func(t *testing.T) {
		b := newBox(t, "deploy/release.sh", releasePolicy)
		b.use(t)
		stat := statFile
		t.Cleanup(func() { statFile = stat })
		statFile = func(path string) (os.FileInfo, error) {
			if strings.HasSuffix(path, "soft") {
				return nil, &os.PathError{Op: "stat", Path: path, Err: syscall.EIO}
			}
			return stat(path)
		}
		b.check(t, true, "./soft", "bash soft", "cp soft y")
		b.check(t, false, "./tool")
	})
	t.Run("wrong call", func(t *testing.T) {
		b := newBox(t, "deploy/release.sh", releasePolicy)
		b.use(t)
		for _, args := range [][]string{{}, {"-p"}, {"-p", ""}, {"-p", b.policy, "x"}, {"-p", b.policy, "--", "ls"}, {"-p", b.policy, "--what"},
			{"-p", b.policy, "-t", "2s"}, {"-p", b.policy, "-t", "11m"}, {"-p", b.policy, "-t", "3500ms"}, {"-p", b.policy, "-t", "x"},
			{"-p", b.policy, "-n"}, {"-p", b.policy, "-n", "--", "ls", "x"}, {"-n", "--", "ls"}} {
			if code, out := b.raw(b.hookInput(t, "ls"), args...); code != exitBlock || !strings.HasPrefix(out, "cmdgate: ") || !strings.HasSuffix(out, "run cmdgate -h for usage\n") {
				t.Errorf("%q: exit %d, output %q, want exit 2 and usage", args, code, out)
			}
		}
	})
	t.Run("output cannot be written", func(t *testing.T) {
		b := newBox(t, "deploy/release.sh", releasePolicy)
		b.use(t)
		var errs bytes.Buffer
		if code := run([]string{"-p", b.policy}, strings.NewReader(b.hookInput(t, command)), failWriter{}, &errs); code != exitBlock {
			t.Errorf("exit %d, want %d", code, exitBlock)
		}
	})
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// start runs cmdgate as its own process, so a test can stop it.
func (b *box) start(t *testing.T, mode string, in io.Reader, args ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b.vars[asGate], b.vars[nodMode] = "1", mode
	cmd := exec.Command(exe, append([]string{"-p", b.policy}, args...)...)
	for name, value := range b.vars {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout = in, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, &out
}

// gone fails the test unless each fake nod has ended.
func (b *box) gone(t *testing.T) {
	t.Helper()
	pids := b.asked(t)
	if len(pids) != 1 {
		t.Fatalf("asked %d times, want once", len(pids))
	}
	for end := time.Now().Add(2 * time.Second); syscall.Kill(pids[0], 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the fake nod %d still runs", pids[0])
		}
	}
}

func TestAnApprovalAtTheDeadlineIsLate(t *testing.T) {
	t.Parallel()
	end := time.Now()
	if err := onTime(nil, end.Add(-time.Nanosecond), end, time.Minute); err != nil {
		t.Errorf("an approval before the deadline gives %v", err)
	}
	for _, after := range []time.Duration{0, time.Nanosecond, time.Hour} {
		if err := onTime(nil, end.Add(after), end, time.Minute); err == nil || err.Error() != "no answer came within 1m0s" {
			t.Errorf("an approval %s after the deadline gives %v", after, err)
		}
	}
	if err := onTime(io.EOF, end.Add(time.Hour), end, time.Minute); err != io.EOF {
		t.Errorf("a late denial gives %v, want its own reason", err)
	}
}

func TestDeadlineAndStopSignalsEndNod(t *testing.T) {
	t.Parallel()
	const allowance = 2 * time.Second
	for _, mode := range []string{"sleep", "late", "input never ends"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			b := newBox(t, "deploy/release.sh", releasePolicy)
			var in io.Reader = strings.NewReader(b.hookInput(t, "deploy/release.sh prod"))
			if mode == "input never ends" {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer w.Close()
				defer r.Close()
				in = r
			}
			began := time.Now()
			cmd, out := b.start(t, mode, in, "-t", "3s")
			err := cmd.Wait()
			if took := time.Since(began); err != nil || took > 3*time.Second+allowance {
				t.Fatalf("cmdgate ended with %v after %s", err, took)
			}
			if why := reason(t, 0, out.String()); !strings.Contains(why, "within 3s") {
				t.Errorf("reason %q", why)
			}
			if mode != "input never ends" {
				b.gone(t)
			}
			if left, _ := os.ReadDir(b.vars["TMPDIR"]); len(left) != 0 {
				t.Errorf("files left: %v", left)
			}
		})
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			b := newBox(t, "deploy/release.sh", releasePolicy)
			cmd, out := b.start(t, "sleep", strings.NewReader(b.hookInput(t, "deploy/release.sh prod")), "-t", "60s")
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(b.home, "request")); err == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatal("cmdgate never asked")
				}
			}
			began := time.Now()
			cmd.Process.Signal(sig)
			cmd.Wait()
			if code := cmd.ProcessState.ExitCode(); code != exitBlock || time.Since(began) > allowance {
				t.Fatalf("exit %d after %s, output %q", code, time.Since(began), out)
			}
			b.gone(t)
			if left, err := os.ReadDir(b.vars["TMPDIR"]); err != nil || len(left) != 0 {
				t.Errorf("temporary files after signal: %v, %v", left, err)
			}
		})
	}
}

//gavel:serial sets environment variables
func TestDryRunExplainsAndNeverAsks(t *testing.T) {
	b := newBox(t, "deploy/release.sh", releasePolicy)
	b.use(t)
	t.Chdir(b.repo)
	for _, c := range []struct {
		command string
		code    int
		want    []string
	}{
		{"ls", exitDone, []string{"no approval needed: the agent's own rules decide"}},
		{"deploy/release.sh status", exitDone, []string{"no approval needed: this is a read-only form of deploy/release.sh"}},
		{"A=1 deploy/release.sh status; $X", exitDone, []string{"needs approval: ", "- deploy/release.sh changes the live site\n  this command runs it: `deploy/release.sh status`\n",
			"- the command's name is not plain text, so cmdgate cannot tell what runs: `$X`\n"}},
		{"$A a; $A b; $A c; $A d; $A e; $A f", exitDone, []string{"`$A d`\n", "`$A e`\n", "`$A f`\n"}},
		{"$A; $B", exitDone, []string{"cannot tell what runs: `$A`\n", "cannot tell what runs: `$B`\n"}},
		{"$(echo a;echo b)", exitDone, []string{"cannot tell what runs: `$(echo a; echo b)`\n"}},
		{"bash -c 'x=ls; $x'", exitDone, []string{"cannot tell what runs: `$x`\n"}},
		{"*.sh", exitDone, []string{"cannot tell what runs: `*.sh`\n"}},
		{"\"$X\nY\" a", exitBlock, []string{"cannot tell what runs: `\"$X Y\" a`\n"}},
		{strings.Repeat("$AAAAAAAA ", 10), exitDone, []string{"cannot tell what runs: `" + strings.Repeat("$AAAAAAAA ", 10)[:57] + "...`\n"}},
		{"deploy/release.sh\nls", exitBlock, []string{"blocked: ", "line break", "changes the live site"}},
		{"ls (", exitBlock, []string{"blocked: the parser rejects"}},
	} {
		code, out := b.raw("", "-p", "cmdgate.json", "-n", "--", c.command)
		for _, w := range c.want {
			if code != c.code || !strings.Contains(out, w) {
				t.Errorf("%s: exit %d, output %q, want exit %d and %q", c.command, code, out, c.code, w)
			}
		}
	}
	os.Remove(filepath.Join(b.home, "config/nod/nod.pem"))
	if code, out := b.raw("", "-p", "cmdgate.json", "-n", "--", "deploy/release.sh x"); code != exitBlock || !strings.Contains(out, "nod public key") {
		t.Errorf("no key: exit %d, output %q", code, out)
	}
	os.Remove(filepath.Join(b.repo, "deploy/release.sh"))
	if _, out := b.raw("", "-p", "cmdgate.json", "-n", "--", "ls"); !strings.HasPrefix(out, "note: the policy protects "+filepath.Join(b.repo, "deploy/release.sh")+", and no such file exists\n") {
		t.Errorf("missing script: output %q", out)
	}
	// A policy in another folder that extends this one names the missing
	// script by its full path from the base's folder.
	b.write(t, filepath.Join(b.home, "other/cmdgate.json"), `{"version": 1, "repo": "owner/other", "extends": "../../repo/cmdgate.json"}`)
	if _, out := b.raw("", "-p", filepath.Join(b.home, "other/cmdgate.json"), "-n", "--", "ls"); !strings.HasPrefix(out, "note: the policy protects "+filepath.Join(b.repo, "deploy/release.sh")+", and no such file exists\n") {
		t.Errorf("missing script in the base: output %q", out)
	}
	if n := len(b.asked(t)); n != 0 {
		t.Errorf("asked %d times", n)
	}
}

func TestOneLineNumbersTheFindingsAndKeepsTheNote(t *testing.T) {
	t.Parallel()
	r := &reader{
		findings: []string{"a.sh acts on the host\n  this command runs it: `a.sh go`", "cmdgate cannot read the search path in `x`"},
		canceled: []string{"AWS_PROFILE", "MUD_VM"},
		passed:   &script{},
	}
	const note = "The environment sets AWS_PROFILE, MUD_VM, so a read-only form needs approval too."
	want := "(1) a.sh acts on the host; this command runs it: `a.sh go` (2) cmdgate cannot read the search path in `x` " + note
	if got := r.oneLine(); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}

	// A long finding is cut, at a character's start, to the room the note leaves.
	r.findings = []string{strings.Repeat("\u00e9", 600)}
	room := maxDescription - len(note) - len(" ...")
	want = strings.Repeat("\u00e9", room/2) + "... " + note
	if got := r.oneLine(); got != want || len(got) > maxDescription || !utf8.ValidString(got) {
		t.Fatalf("long finding: got %d bytes %q\nwant %d bytes %q", len(got), got, len(want), want)
	}

	// A note that leaves exactly room for "... " keeps the note whole.
	fill := "The environment sets " + strings.Repeat("V", maxDescription-4-len("The environment sets , so a read-only form needs approval too.")) + ", so a read-only form needs approval too."
	r.canceled = []string{fill[len("The environment sets ") : len(fill)-len(", so a read-only form needs approval too.")]}
	if got := r.oneLine(); got != "... "+fill || len(got) != maxDescription {
		t.Fatalf("note at the limit: got %d bytes, want %q", len(got), "... "+fill[:20])
	}

	// A note that leaves no room is cut with the rest.
	r.canceled = []string{strings.Repeat("V", maxDescription)}
	want = strings.Repeat("\u00e9", 510) + "..."
	if got := r.oneLine(); got != want {
		t.Fatalf("long note: got %d bytes, ends %q; want %d bytes", len(got), got[max(0, len(got)-20):], len(want))
	}

	// One finding is not numbered, and no note follows without a canceled pass.
	one := &reader{findings: []string{"cmdgate cannot read the options of this `sh`: `sh -x`"}}
	if got := one.oneLine(); got != "cmdgate cannot read the options of this `sh`: `sh -x`" {
		t.Fatalf("one finding: %q", got)
	}
}
