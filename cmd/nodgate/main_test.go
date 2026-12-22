package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/queone/gkit/approval"
)

// The test binary acts as a fake nod when fakeMode is set: it records its
// arguments and request in fakeLog, then behaves as the mode says.
const (
	fakeMode = "NODGATE_FAKE_NOD"
	fakeKey  = "NODGATE_FAKE_KEY"  // EC private key PEM file to sign with
	fakeLog  = "NODGATE_FAKE_LOG"  // folder for args and request
	fakeUsed = "NODGATE_FAKE_USED" // nonce folder the replay and lock modes change
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeMode); mode != "" {
		os.Exit(fakeNod(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeNod handles `approve REQUEST SIGNATURE` as the mode says: sign, none,
// other-target, sleep, folder, replay, or lock.
func fakeNod(mode string, args []string) int {
	if len(args) != 3 || args[0] != "approve" {
		return 3
	}
	log := os.Getenv(fakeLog)
	os.WriteFile(filepath.Join(log, "args"), []byte(strings.Join(args, "\n")), 0o600)
	body, err := os.ReadFile(args[1])
	if err != nil {
		return 3
	}
	os.WriteFile(filepath.Join(log, "request"), body, 0o600)
	switch mode {
	case "none":
		return 1
	case "sleep":
		time.Sleep(10 * time.Second)
		return 0
	case "other-target":
		body = bytes.Replace(body, []byte(`"target":"`), []byte(`"target":"rm -rf / ; `), 1)
	case "folder":
		if os.Mkdir(args[2], 0o700) != nil {
			return 3
		}
		return 0
	case "replay":
		var r approval.Request
		if json.Unmarshal(body, &r) != nil {
			return 3
		}
		expires, _ := time.Parse(time.RFC3339, r.ExpiresAt)
		if approval.NonceDir(os.Getenv(fakeUsed)).Use(r.Nonce, expires, time.Now()) != nil {
			return 3
		}
	case "lock":
		if os.Chmod(os.Getenv(fakeUsed), 0o500) != nil {
			return 3
		}
	}
	b, err := os.ReadFile(os.Getenv(fakeKey))
	if err != nil {
		return 3
	}
	block, _ := pem.Decode(b)
	k, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return 3
	}
	d := sha256.Sum256(append([]byte("nod-request-v1\n"), body...))
	sig, err := ecdsa.SignASN1(rand.Reader, k, d[:])
	if err != nil {
		return 3
	}
	if err := os.WriteFile(args[2], sig, 0o600); err != nil {
		return 3
	}
	return 0
}

// env is one test's files: a signing key, its pinned public key, a nonce
// folder, and the fake nod's log folder.
type env struct {
	dir, pub, nonces, log, nod string
}

// writeKey writes a new P-256 private key PEM to priv and its public PEM to pub.
func writeKey(t *testing.T, priv, pub string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalECPrivateKey(k)
	if err := os.WriteFile(priv, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if pub == "" {
		return
	}
	pubDER, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err := os.MkdirAll(filepath.Dir(pub), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newEnv(t *testing.T, mode string) env {
	t.Helper()
	dir := t.TempDir()
	e := env{dir: dir, pub: filepath.Join(dir, "nod.pem"), nonces: filepath.Join(dir, "nonces"), log: filepath.Join(dir, "log")}
	writeKey(t, filepath.Join(dir, "signing.pem"), e.pub)
	if err := os.Mkdir(e.log, 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e.nod = exe
	t.Setenv(fakeMode, mode)
	t.Setenv(fakeKey, filepath.Join(dir, "signing.pem"))
	t.Setenv(fakeLog, e.log)
	t.Setenv("TMPDIR", t.TempDir())
	return e
}

func (e env) args(extra ...string) []string {
	return append([]string{"-p", e.pub, "-n", e.nonces, "-x", e.nod}, extra...)
}

func (e env) nonceCount(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(e.nonces)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func (e env) ran() bool {
	_, err := os.Stat(filepath.Join(e.log, "args"))
	return err == nil
}

func runNodgate(args []string) (int, string) {
	var out bytes.Buffer
	code := run(args, &out)
	return code, out.String()
}

//gavel:serial sets environment variables
func TestApprovedRequestExitsZero(t *testing.T) {
	e := newEnv(t, "sign")
	code, out := runNodgate(e.args("-a", "run-command", "-r", "example/app", "-s", "s1", "-R", "why", "-t", "90s", "--", "make test"))
	if code != exitApproved || out != "nodgate: approved\n" {
		t.Fatalf("exit %d, output %q", code, out)
	}
	if n := e.nonceCount(t); n != 1 {
		t.Fatalf("%d nonce records, want 1", n)
	}

	args, err := os.ReadFile(filepath.Join(e.log, "args"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(args), "\n")
	if len(lines) != 3 || lines[0] != "approve" || filepath.Base(lines[1]) != "request.json" || filepath.Base(lines[2]) != "signature" {
		t.Fatalf("nod arguments %q", lines)
	}
	b, err := os.ReadFile(filepath.Join(e.log, "request"))
	if err != nil {
		t.Fatal(err)
	}
	var r approval.Request
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if r.Action != approval.RunCommand || r.Repo != "example/app" || r.Scope != "s1" || r.Reason != "why" || r.Target != "make test" {
		t.Fatalf("request %+v", r)
	}
	issued, _ := time.Parse(time.RFC3339, r.IssuedAt)
	expires, _ := time.Parse(time.RFC3339, r.ExpiresAt)
	if expires.Sub(issued) != 90*time.Second {
		t.Fatalf("lifetime %s, want 90s", expires.Sub(issued))
	}
}

//gavel:serial sets environment variables
func TestDenialsExitTwo(t *testing.T) {
	for _, c := range []struct{ name, mode, timeout, why string }{
		{"no signature", "none", "10s", "nod wrote no signature"},
		{"another key", "other-key", "10s", "signature does not verify"},
		{"another target", "other-target", "10s", "signature does not verify"},
		{"timeout", "sleep", "1s", "no approval within 1s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mode := c.mode
			if mode == "other-key" {
				mode = "sign"
			}
			e := newEnv(t, mode)
			if c.mode == "other-key" {
				writeKey(t, filepath.Join(e.dir, "signing.pem"), "")
			}
			start := time.Now()
			code, out := runNodgate(e.args("-a", "release", "-r", "example/app", "-s", "s1", "-t", c.timeout, "--", "v1.0.0"))
			if code != exitNotApproved || !strings.HasPrefix(out, "nodgate: denied: ") || !strings.Contains(out, c.why) {
				t.Fatalf("exit %d, output %q, want %q", code, out, c.why)
			}
			if !e.ran() {
				t.Fatal("nod was not asked")
			}
			if c.mode == "sleep" && time.Since(start) > 3*time.Second {
				t.Fatalf("timeout took %s", time.Since(start))
			}
			if n := e.nonceCount(t); n != 0 {
				t.Fatalf("a denial recorded %d nonces", n)
			}
		})
	}
}

//gavel:serial sets environment variables
func TestSetupErrorsExitTwoWithoutAskingNod(t *testing.T) {
	valid := []string{"-a", "run-command", "-r", "example/app", "-s", "s1", "--", "make test"}
	cases := map[string]func(e *env) []string{
		"missing -a":      func(e *env) []string { return e.args("-r", "a/b", "-s", "s", "--", "t") },
		"missing -r":      func(e *env) []string { return e.args("-a", "release", "-s", "s", "--", "t") },
		"missing -s":      func(e *env) []string { return e.args("-a", "release", "-r", "a/b", "--", "t") },
		"unknown flag":    func(e *env) []string { return e.args(append([]string{"--bogus", "x"}, valid...)...) },
		"unknown action":  func(e *env) []string { return e.args("-a", "delete", "-r", "a/b", "-s", "s", "--", "t") },
		"repo no slash":   func(e *env) []string { return e.args("-a", "release", "-r", "ab", "-s", "s", "--", "t") },
		"no target":       func(e *env) []string { return e.args("-a", "release", "-r", "a/b", "-s", "s") },
		"two targets":     func(e *env) []string { return e.args("-a", "release", "-r", "a/b", "-s", "s", "--", "t", "u") },
		"timeout 0s":      func(e *env) []string { return e.args(append([]string{"-t", "0s"}, valid...)...) },
		"timeout 1500ms":  func(e *env) []string { return e.args(append([]string{"-t", "1500ms"}, valid...)...) },
		"timeout 16m":     func(e *env) []string { return e.args(append([]string{"-t", "16m"}, valid...)...) },
		"no public key":   func(e *env) []string { os.Remove(e.pub); return e.args(valid...) },
		"-k flag":         func(e *env) []string { return e.args(append([]string{"-k", "nod.key"}, valid...)...) },
		"no nod":          func(e *env) []string { e.nod = filepath.Join(e.dir, "missing-nod"); return e.args(valid...) },
		"not a P-256 key": func(e *env) []string { os.WriteFile(e.pub, []byte("not a key"), 0o600); return e.args(valid...) },
		"-- as scope":     func(e *env) []string { return e.args("-a", "release", "-r", "a/b", "-s", "--", "v1.0.0") },
		"empty timeout":   func(e *env) []string { return e.args(append([]string{"-t", ""}, valid...)...) },
	}
	if runtime.GOOS != "windows" {
		cases["open nonce folder"] = func(e *env) []string {
			os.Mkdir(e.nonces, 0o700)
			os.Chmod(e.nonces, 0o770)
			return e.args(valid...)
		}
		cases["unwritable nonce folder"] = func(e *env) []string {
			os.Mkdir(e.nonces, 0o500)
			return e.args(valid...)
		}
		cases["nod cannot start"] = func(e *env) []string {
			e.nod = filepath.Join(e.dir, "broken-nod")
			os.WriteFile(e.nod, []byte("#!/no/such/interpreter\n"), 0o700)
			return e.args(valid...)
		}
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "sign")
			code, out := runNodgate(build(&e))
			if code != exitNotApproved || !strings.HasPrefix(out, "nodgate: ") || strings.Contains(out, "denied") {
				t.Fatalf("exit %d, output %q", code, out)
			}
			if e.ran() {
				t.Fatal("nod was asked")
			}
		})
	}
}

//gavel:serial sets environment variables
func TestEachOutcomeNamesItsCause(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cases use folder permission bits")
	}
	valid := []string{"-a", "run-command", "-r", "example/app", "-s", "s1", "-t", "10s", "--", "make test"}
	const usage = "; run nodgate -h for usage\n"
	for _, c := range []struct {
		name, mode string
		args       func(e *env) []string
		start, end string // {pub}, {nonces}, and {nod} stand for the test's paths
	}{
		{"approved", "sign", nil, "nodgate: approved", "\n"},
		{"declined", "none", nil, "nodgate: denied: nod wrote no signature", "; the person declined or nod refused the request\n"},
		{"bad signature", "other-target", nil, "nodgate: denied: approval signature does not verify", "\n"},
		{"replayed", "replay", nil, "nodgate: denied: approval request nonce was already used", "\n"},
		{"timeout", "sleep", func(e *env) []string {
			return e.args("-a", "release", "-r", "a/b", "-s", "s", "-t", "1s", "--", "t")
		}, "nodgate: denied: no approval within 1s", "\n"},
		{"signature is a folder", "folder", nil, "nodgate: ask nod: approval: signature ", " is not a regular file; nod writes a regular file\n"},
		{"nonce not recorded", "lock", nil, "nodgate: check the approval: approval: ", "\n"},
		{"usage", "sign", func(e *env) []string { return e.args("-a", "release") }, "nodgate: -r OWNER/NAME is required", usage},
		{"request field", "sign", func(e *env) []string {
			return e.args("-a", "release", "-r", "ab", "-s", "s", "--", "t")
		}, `nodgate: invalid approval request: repo "ab" is not OWNER/NAME`, usage},
		{"no public key", "sign", func(e *env) []string { os.Remove(e.pub); return e.args(valid...) },
			"nodgate: read this Mac's nod public key: open {pub}: ", "; save it there, such as with nod key create > {pub}\n"},
		{"bad public key", "sign", func(e *env) []string {
			os.WriteFile(e.pub, []byte("x"), 0o600)
			return e.args(valid...)
		}, "nodgate: {pub}: approval: no PEM PUBLIC KEY block", "\n"},
		{"no nod", "sign", func(e *env) []string { e.nod = filepath.Join(e.dir, "missing-nod"); return e.args(valid...) },
			"nodgate: find nod: ", "; install nod or pass its path with -x\n"},
		{"open nonce folder", "sign", func(e *env) []string {
			os.Mkdir(e.nonces, 0o700)
			os.Chmod(e.nonces, 0o770)
			return e.args(valid...)
		}, "nodgate: approval: ", "\n"},
		{"nod cannot start", "sign", func(e *env) []string {
			e.nod = filepath.Join(e.dir, "broken-nod")
			os.WriteFile(e.nod, []byte("#!/no/such/interpreter\n"), 0o700)
			return e.args(valid...)
		}, "nodgate: ask nod: approval: start nod {nod}: ", "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.mode)
			t.Setenv(fakeUsed, e.nonces)
			args := e.args(valid...)
			if c.args != nil {
				args = c.args(&e)
			}
			code, out := runNodgate(args)
			os.Chmod(e.nonces, 0o700)
			want := exitNotApproved
			if c.name == "approved" {
				want = exitApproved
			}
			paths := strings.NewReplacer("{pub}", e.pub, "{nonces}", e.nonces, "{nod}", e.nod)
			start, end := paths.Replace(c.start), paths.Replace(c.end)
			if code != want || !strings.HasPrefix(out, start) || !strings.HasSuffix(out, end) || strings.Count(out, "\n") != 1 {
				t.Fatalf("exit %d, output %q, want exit %d and %q ... %q", code, out, want, start, end)
			}
		})
	}
	t.Run("no home folder", func(t *testing.T) {
		e := newEnv(t, "sign")
		t.Setenv("HOME", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		code, out := runNodgate(append([]string{"-x", e.nod}, valid...))
		if code != exitNotApproved || !strings.HasPrefix(out, "nodgate: find the home folder for XDG_CONFIG_HOME: ") {
			t.Fatalf("exit %d, output %q", code, out)
		}
	})
}

//gavel:serial sets environment variables
func TestDefaultPathsFollowXDG(t *testing.T) {
	check := func(t *testing.T, e env, pub, nonces string) {
		t.Helper()
		writeKey(t, filepath.Join(e.dir, "signing.pem"), pub)
		code, out := runNodgate([]string{"-x", e.nod, "-a", "release", "-r", "a/b", "-s", "s", "--", "t"})
		if code != exitApproved {
			t.Fatalf("exit %d: %s", code, out)
		}
		if entries, err := os.ReadDir(nonces); err != nil || len(entries) != 1 {
			t.Fatalf("nonce folder %s: %v %v", nonces, entries, err)
		}
	}

	t.Run("XDG set", func(t *testing.T) {
		e := newEnv(t, "sign")
		cfg, state := filepath.Join(e.dir, "cfg"), filepath.Join(e.dir, "state")
		t.Setenv("XDG_CONFIG_HOME", cfg)
		t.Setenv("XDG_STATE_HOME", state)
		check(t, e, filepath.Join(cfg, "nodgate", "nod.pem"), filepath.Join(state, "nodgate", "nonces"))
	})
	t.Run("XDG unset", func(t *testing.T) {
		e := newEnv(t, "sign")
		home := filepath.Join(e.dir, "home")
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_STATE_HOME", "")
		check(t, e, filepath.Join(home, ".config", "nodgate", "nod.pem"), filepath.Join(home, ".local", "state", "nodgate", "nonces"))
	})
	t.Run("flags override", func(t *testing.T) {
		e := newEnv(t, "sign")
		t.Setenv("HOME", filepath.Join(e.dir, "unused-home"))
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_STATE_HOME", "")
		code, out := runNodgate(e.args("-a", "release", "-r", "a/b", "-s", "s", "--", "t"))
		if code != exitApproved || e.nonceCount(t) != 1 {
			t.Fatalf("exit %d: %s", code, out)
		}
		if _, err := os.Stat(filepath.Join(e.dir, "unused-home")); !os.IsNotExist(err) {
			t.Fatal("a default path was used despite the flags")
		}
	})
}

func TestHelpListsFlagsExitCodesAndWarnings(t *testing.T) {
	t.Parallel()
	h := helpText()
	for _, want := range []string{
		"-a, --action ACTION", "-r, --repo OWNER/NAME", "-s, --scope SCOPE", "-R, --reason TEXT",
		"-t, --timeout DURATION", "-p, --pub FILE", "-n, --nonces DIR", "-x, --nod PATH",
		"\nExit\n", "  0 ", "  2 ", "Not approved", "usage or setup error", "blocks the tool only on exit 2",
		"headline", "standard error", "hook timeout", "600s",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	if strings.Contains(h, "key file") || strings.Contains(h, "--key") {
		t.Error("help still names nod's key file")
	}
}
