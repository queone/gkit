package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

//gavel:serial replaces os.Args
func TestVersionAliases(t *testing.T) {
	const envName = "GKIT_DAYS_VERSION_FLAG"
	if flag := os.Getenv(envName); flag != "" {
		os.Args = []string{programName, flag}
		main()
		os.Exit(0)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	for _, flag := range []string{"-v", "--version"} {
		t.Run(flag, func(t *testing.T) {
			cmd := exec.Command(exe, "-test.run=^TestVersionAliases$")
			cmd.Env = append(os.Environ(), envName+"="+flag)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("run %s: %v", flag, err)
			}
			if got, want := stdout.String(), programName+" v"+programVersion+"\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			if got := stderr.String(); got != "" {
				t.Errorf("stderr = %q, want empty", got)
			}
		})
	}
}

// The help screen follows the shared standard: three header lines, then the
// sections the renderer accepts, with the standard rows left to the renderer.
func TestHelpDocFollowsTheStandard(t *testing.T) {
	t.Parallel()
	if err := helpDoc().Check(); err != nil {
		t.Fatal(err)
	}
}

// days DATE +N prints the date N days after DATE, and -N counts back.
//
//gavel:serial replaces os.Args
func TestDateWithOffsetPrintsDate(t *testing.T) {
	const envName = "GKIT_DAYS_DATE_OFFSET_ARGS"
	if args := os.Getenv(envName); args != "" {
		os.Args = append([]string{programName}, strings.Fields(args)...)
		main()
		os.Exit(0)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	cases := []struct{ args, want string }{
		{"2027-01-15 +90", "2027-04-15\n"},
		{"2027-01-15 90", "2027-04-15\n"},
		{"2027-04-15 -90", "2027-01-15\n"},
	}
	for _, c := range cases {
		t.Run(c.args, func(t *testing.T) {
			cmd := exec.Command(exe, "-test.run=^TestDateWithOffsetPrintsDate$")
			cmd.Env = append(os.Environ(), envName+"="+c.args)
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Run(); err != nil {
				t.Fatalf("run days %s: %v", c.args, err)
			}
			if got := stdout.String(); got != c.want {
				t.Errorf("stdout = %q, want %q", got, c.want)
			}
		})
	}
}
