package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeNod writes a shell script that stands in for nod: it records its
// arguments and the request file in dir, then runs body, where $3 is the
// signature path.
func fakeNod(t *testing.T, dir, body string) string {
	t.Helper()
	script := "#!/bin/sh\n" +
		`printf '%s\n' "$@" > "` + dir + `/args"` + "\n" +
		`cp "$2" "` + dir + `/request"` + "\n" + body + "\n"
	path := filepath.Join(dir, "nod")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

//gavel:serial sets environment variables
func TestAsk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake nod is a shell script")
	}
	req, err := NewRequest(RunCommand, "example/app", "make test", "s1", "", time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := req.Bytes()

	cases := []struct {
		name     string
		script   string
		deadline time.Duration
		wantSig  string
		wantErr  error
	}{
		{"signature", `printf sig > "$3"`, 5 * time.Second, "sig", nil},
		{"signature with exit 1", `printf sig > "$3"; exit 1`, 5 * time.Second, "sig", nil},
		{"no signature", `exit 0`, 5 * time.Second, "", ErrNoSignature},
		{"declined", `exit 1`, 5 * time.Second, "", ErrNoSignature},
		{"sleeps past the deadline", `exec sleep 5`, 200 * time.Millisecond, "", context.DeadlineExceeded},
		{"child keeps running", `sleep 1 & exec sleep 5`, 200 * time.Millisecond, "", context.DeadlineExceeded},
		{"signature before the deadline, still running", `printf sig > "$3"; exec sleep 5`, 200 * time.Millisecond, "", context.DeadlineExceeded},
		{"signature after the deadline", `(sleep 0.4; printf sig > "$3") >/dev/null 2>&1 & exec sleep 5`, 200 * time.Millisecond, "", context.DeadlineExceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			dir := t.TempDir()
			nod := fakeNod(t, dir, c.script)
			ctx, cancel := context.WithTimeout(context.Background(), c.deadline)
			defer cancel()
			start := time.Now()
			sig, err := Ask(ctx, nod, req)
			elapsed := time.Since(start)

			if c.wantErr == nil && err != nil || c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("err %v, want %v", err, c.wantErr)
			}
			if string(sig) != c.wantSig {
				t.Fatalf("signature %q, want %q", sig, c.wantSig)
			}
			if c.wantErr == context.DeadlineExceeded && elapsed > c.deadline+time.Second {
				t.Fatalf("Ask took %s after a %s deadline", elapsed, c.deadline)
			}
			if c.name == "signature after the deadline" {
				time.Sleep(400 * time.Millisecond) // let the child try to write
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Fatalf("temporary files left: %v", left)
			}

			args, err := os.ReadFile(filepath.Join(dir, "args"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSuffix(string(args), "\n"), "\n")
			if len(lines) != 3 || lines[0] != "approve" ||
				filepath.Base(lines[1]) != "request.json" || filepath.Base(lines[2]) != "signature" {
				t.Fatalf("nod arguments %q", lines)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "request")); string(got) != string(body) {
				t.Fatalf("request file %q, want %q", got, body)
			}
		})
	}
}

func TestAskReportsANodThatCannotStart(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake nod is a shell script")
	}
	req, err := NewRequest(RunCommand, "example/app", "make test", "s1", "", time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	nod := filepath.Join(t.TempDir(), "nod")
	if err := os.WriteFile(nod, []byte("#!/no/such/interpreter\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sig, err := Ask(ctx, nod, req)
	if err == nil || errors.Is(err, ErrNoSignature) || sig != nil || !strings.Contains(err.Error(), "start nod") {
		t.Fatalf("got %q %v, want a start error that is not ErrNoSignature", sig, err)
	}
}

//gavel:serial sets environment variables
func TestAskRefusesASignatureThatIsNotASmallFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake nod is a shell script")
	}
	req, err := NewRequest(RunCommand, "example/app", "make test", "s1", "", time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"named pipe": `mkfifo "$3"`,
		"over 4 KiB": `head -c 5000 /dev/zero > "$3"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			nod := fakeNod(t, t.TempDir(), script)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			start := time.Now()
			sig, err := Ask(ctx, nod, req)
			if err == nil || errors.Is(err, ErrNoSignature) || sig != nil {
				t.Fatalf("got %q %v, want a refusal", sig, err)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatalf("Ask took %s", time.Since(start))
			}
		})
	}
}

func TestAskNeedsADeadline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	req, err := NewRequest(RunCommand, "example/app", "make test", "s1", "", time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	nod := filepath.Join(dir, "nod")
	if err := os.WriteFile(nod, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Ask(context.Background(), nod, req); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("got %v, want a deadline error", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("Ask ran nod without a deadline")
	}
}
