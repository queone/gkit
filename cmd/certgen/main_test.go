package main

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"strings"
	"testing"
)

// readPEM returns the DER bytes of the one PEM block in path.
func readPEM(t *testing.T, path, wantType string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(data)
	if b == nil || b.Type != wantType {
		t.Fatalf("%s: want one %s PEM block", path, wantType)
	}
	return b.Bytes
}

// runCertgen runs certgen in the current folder with stdin and returns the
// exit code, stdout, and stderr.
func runCertgen(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func emailOf(t *testing.T, csr *x509.CertificateRequest) string {
	t.Helper()
	for _, n := range csr.Subject.Names {
		if n.Type.Equal(oidEmailAddress) {
			s, ok := n.Value.(string)
			if !ok {
				t.Fatalf("email attribute value is %T", n.Value)
			}
			return s
		}
	}
	return ""
}

func TestParseArgsAcceptsOptionsInAnyOrder(t *testing.T) {
	t.Parallel()
	o, err := parseArgs([]string{"Jane Doe", "-y", "--email", "me@example.com", "-c"})
	if err != nil {
		t.Fatal(err)
	}
	if o != (options{name: "Jane Doe", email: "me@example.com", csr: true, yes: true}) {
		t.Fatalf("got %+v", o)
	}
}

func TestParseArgsRejectsBadCommandLines(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		nil,
		{"a", "b"},
		{" "},
		{"-e"},
		{"-e", "-c", "name"},
		{"--bogus", "name"},
		{"-c", "../escape"},
		{"sub/name"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%q) accepted a bad command line", args)
		}
	}
}

//gavel:serial changes the working folder
func TestDefaultModeWritesKeyCSRAndSelfSignedTLSCertificate(t *testing.T) {
	t.Chdir(t.TempDir())
	code, out, errOut := runCertgen(t, "", "-y", "www.example.com")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	info, err := os.Stat("www.example.com.key")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("key mode %v, want 0600", info.Mode().Perm())
	}
	key, err := x509.ParsePKCS1PrivateKey(readPEM(t, "www.example.com.key", "RSA PRIVATE KEY"))
	if err != nil {
		t.Fatal(err)
	}
	if key.N.BitLen() != 2048 {
		t.Fatalf("key has %d bits, want 2048", key.N.BitLen())
	}
	csr, err := x509.ParseCertificateRequest(readPEM(t, "www.example.com.csr", "CERTIFICATE REQUEST"))
	if err != nil {
		t.Fatal(err)
	}
	if len(csr.DNSNames) != 1 || csr.DNSNames[0] != "www.example.com" || csr.Subject.Organization[0] != "My Org" {
		t.Fatalf("CSR DNS %v, subject %v", csr.DNSNames, csr.Subject)
	}
	cert, err := x509.ParseCertificate(readPEM(t, "www.example.com.crt", "CERTIFICATE"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		t.Fatalf("certificate is not self-signed: %v", err)
	}
	if !cert.PublicKey.(*rsa.PublicKey).Equal(&key.PublicKey) {
		t.Fatal("certificate does not match the key")
	}
	if !strings.Contains(out, "www.example.com.crt") {
		t.Fatalf("output does not list the certificate:\n%s", out)
	}
}

//gavel:serial changes the working folder
func TestCSRModeWritesOnlyKeyAndCSRWithNameAndEmail(t *testing.T) {
	t.Chdir(t.TempDir())
	code, out, errOut := runCertgen(t, "", "-c", "-e", "me@example.com", "-y", "Jane Doe")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if _, err := os.Stat("Jane Doe.crt"); !os.IsNotExist(err) {
		t.Fatalf("CSR mode wrote a certificate: %v", err)
	}
	key, err := x509.ParsePKCS1PrivateKey(readPEM(t, "Jane Doe.key", "RSA PRIVATE KEY"))
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.ParseCertificateRequest(readPEM(t, "Jane Doe.csr", "CERTIFICATE REQUEST"))
	if err != nil {
		t.Fatal(err)
	}
	if err := csr.CheckSignature(); err != nil {
		t.Fatal(err)
	}
	if !csr.PublicKey.(*rsa.PublicKey).Equal(&key.PublicKey) {
		t.Fatal("CSR does not match the key")
	}
	if len(csr.DNSNames) != 0 {
		t.Fatalf("CSR has DNS names %v", csr.DNSNames)
	}
	s := csr.Subject
	if s.CommonName != "Jane Doe" || len(s.Organization)+len(s.OrganizationalUnit)+len(s.Country)+len(s.Province)+len(s.Locality) != 0 {
		t.Fatalf("CSR subject %v, want the common name and email only", s)
	}
	if got := emailOf(t, csr); got != "me@example.com" {
		t.Fatalf("CSR email %q", got)
	}
	if !strings.Contains(out, "Email:   me@example.com") {
		t.Fatalf("output does not show the email:\n%s", out)
	}
}

//gavel:serial changes the working folder
func TestExistingOutputFileStopsTheRunBeforeAnyWrite(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("site.csr", []byte("issued"), 0644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCertgen(t, "", "-y", "site")
	if code != 1 || !strings.Contains(errOut, "site.csr already exists") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat("site.key"); !os.IsNotExist(err) {
		t.Fatalf("refused run wrote a key: %v", err)
	}
	if data, _ := os.ReadFile("site.csr"); string(data) != "issued" {
		t.Fatalf("existing file changed to %q", data)
	}
}

//gavel:serial changes the working folder
func TestCSRModeIgnoresAnExistingCertificateFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("dev.crt", []byte("issued"), 0644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runCertgen(t, "", "-c", "-y", "dev"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if data, _ := os.ReadFile("dev.crt"); string(data) != "issued" {
		t.Fatalf("existing certificate changed to %q", data)
	}
}

//gavel:serial changes the working folder
func TestFailedWriteRemovesOnlyFilesThisRunCreated(t *testing.T) {
	t.Chdir(t.TempDir())
	// A certificate that appears after the existence check makes the last write fail.
	if err := os.WriteFile("late.crt", []byte("issued"), 0644); err != nil {
		t.Fatal(err)
	}
	o := options{name: "late"}
	err := generate(o, o.subject())
	if err == nil || !strings.Contains(err.Error(), "late.crt already exists") {
		t.Fatalf("generate error %v", err)
	}
	for _, f := range []string{"late.key", "late.csr"} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s left behind after a failed run: %v", f, err)
		}
	}
	if data, _ := os.ReadFile("late.crt"); string(data) != "issued" {
		t.Fatalf("existing certificate changed to %q", data)
	}
}

//gavel:serial changes the working folder
func TestPromptWritesOnlyAfterYes(t *testing.T) {
	t.Chdir(t.TempDir())
	code, out, _ := runCertgen(t, "n\n", "-c", "nope")
	if code != 1 || !strings.Contains(out, "Aborted.") {
		t.Fatalf("exit %d, output %q", code, out)
	}
	if _, err := os.Stat("nope.key"); !os.IsNotExist(err) {
		t.Fatalf("declined run wrote a key: %v", err)
	}
	code, out, errOut := runCertgen(t, "y\n", "-c", "yes")
	if code != 0 || !strings.Contains(out, "Create a private key and a CSR for 'yes'? Y/N") {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat("yes.csr"); err != nil {
		t.Fatal(err)
	}
}

func TestHelpListsTheNewOptions(t *testing.T) {
	t.Parallel()
	h := helpText()
	for _, want := range []string{"[options] COMMON_NAME", "-c, --csr", "-e, --email EMAIL", "-y, --yes", "-s, --show CSR_FILE", "never replaces a file"} {
		if !strings.Contains(h, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}

//gavel:serial changes the working folder
func TestShowPrintsWhatTheCSRRequests(t *testing.T) {
	t.Chdir(t.TempDir())
	if code, _, errOut := runCertgen(t, "", "-c", "-y", "-e", "me@example.com", "Jane Doe"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	code, out, errOut := runCertgen(t, "", "--show", "Jane Doe.csr")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		"Subject:    CN=Jane Doe\n",
		"Email:      me@example.com\n",
		"DNS names:  none\n",
		"Key:        RSA 2048 bits\n",
		"Signature:  SHA256-RSA, verified\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

//gavel:serial changes the working folder
func TestShowListsTheTLSDNSName(t *testing.T) {
	t.Chdir(t.TempDir())
	if code, _, errOut := runCertgen(t, "", "-y", "www.example.com"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	_, out, _ := runCertgen(t, "", "-s", "www.example.com.csr")
	if !strings.Contains(out, "DNS names:  www.example.com\n") || !strings.Contains(out, "O=My Org") {
		t.Fatalf("output:\n%s", out)
	}
}

//gavel:serial changes the working folder
func TestShowFailsForATamperedOrWrongFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if code, _, errOut := runCertgen(t, "", "-y", "site"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	der := readPEM(t, "site.csr", "CERTIFICATE REQUEST")
	der[len(der)-1] ^= 0xff // corrupt the signature
	bad := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	if err := os.WriteFile("bad.csr", bad, 0644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runCertgen(t, "", "-s", "bad.csr"); code != 1 || !strings.Contains(out, "INVALID") {
		t.Fatalf("tampered CSR: exit %d, output %q", code, out)
	}
	if code, _, errOut := runCertgen(t, "", "-s", "site.crt"); code != 1 || !strings.Contains(errOut, "not a CSR") {
		t.Fatalf("certificate file: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := runCertgen(t, "", "-s", "missing.csr"); code != 1 || !strings.Contains(errOut, "read missing.csr") {
		t.Fatalf("missing file: exit %d, stderr %q", code, errOut)
	}
}

func TestShowTakesOnlyItsFile(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"-s"}, {"-s", "a.csr", "-y"}, {"-y", "-s", "a.csr"}, {"name", "--show", "a.csr"}} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%q) accepted -s with other arguments", args)
		}
	}
}

//gavel:serial changes the working folder
func TestCommonNameWithSlashWritesNothing(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("sub", 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	code, _, errOut := runCertgen(t, "", "-c", "-y", "../escape")
	if code != 1 || !strings.Contains(errOut, "contains /") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat("../escape.key"); !os.IsNotExist(err) {
		t.Fatalf("key written outside the current folder: %v", err)
	}
}

func TestFileNameProblemRefusesNamesTheSystemCannotStore(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 252)
	for _, c := range []struct {
		name, goos string
		refused    bool
	}{
		{"www.example.com", "darwin", false},
		{"*.example.com", "darwin", false}, // TLS wildcard names stay usable on macOS and Linux
		{"Jane Doe: Dev", "linux", false},
		{"..", "darwin", false}, // writes ...key in the current folder
		{long[:251], "darwin", false},
		{long, "darwin", true},
		{"../escape", "darwin", true},
		{"a\nb", "linux", true},
		{"tab\there", "darwin", true},
		{"a\x7fb", "darwin", true},
		{"*.example.com", "windows", true},
		{`..\escape`, "windows", true},
		{"c:name", "windows", true},
		{`a"b`, "windows", true},
		{"con", "windows", true},
		{"Com1.example", "windows", true},
		{"LPT9", "windows", true},
		{"console", "windows", false},
		{"COM10", "windows", false},
		{"Jane Doe", "windows", false},
	} {
		if got := fileNameProblem(c.name, c.goos) != ""; got != c.refused {
			t.Errorf("fileNameProblem(%q, %s) refused=%v, want %v", c.name, c.goos, got, c.refused)
		}
	}
}
