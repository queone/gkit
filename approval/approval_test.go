package approval

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// vectorFile is nod's test-vector file.
type vectorFile struct {
	PublicKeyPEM string `json:"public_key_pem"`
	CheckTime    string `json:"check_time"`
	Cases        []struct {
		Name           string `json:"name"`
		Request        string `json:"request"`
		Signature      string `json:"signature"`
		ExpectedScope  string `json:"expected_scope"`
		ExpectedResult string `json:"expected_result"`
	} `json:"cases"`
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "request-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) != 6 {
		t.Fatalf("vector file has %d cases, want 6", len(v.Cases))
	}
	return v
}

var (
	issued = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	now    = issued.Add(5 * time.Minute)
)

// base is a valid request issued at issued and valid for 15 minutes.
func base() Request {
	return Request{
		Action:    RunCommand,
		ExpiresAt: "2026-12-02T10:15:00Z",
		Format:    Format,
		IssuedAt:  "2026-12-02T10:00:00Z",
		Nonce:     "AAECAwQFBgcICQoLDA0ODw",
		Reason:    "check the release",
		Repo:      "example/app",
		Scope:     "hook-session-7f3a",
		Target:    `echo "a<b>c" && cat 'x\y' > out.txt`,
	}
}

func expectOf(r Request) Expect {
	return Expect{Action: r.Action, Repo: r.Repo, Target: r.Target, Scope: r.Scope}
}

func testKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// sign signs raw as nod does: the message prefix, then the request bytes.
func sign(t *testing.T, k *ecdsa.PrivateKey, raw []byte) []byte {
	t.Helper()
	d := sha256.Sum256(append([]byte(messagePrefix), raw...))
	sig, err := ecdsa.SignASN1(rand.Reader, k, d[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func encode(t *testing.T, r Request) []byte {
	t.Helper()
	b, err := canonical(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The tests run Use at the fixed time now, unless setClock moves it.
func init() { clock = func() time.Time { return now } }

// setClock makes Use's last expiry check read at until the test ends.
func setClock(t *testing.T, at time.Time) {
	t.Cleanup(func() { clock = func() time.Time { return now } })
	clock = func() time.Time { return at }
}

func nonceFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestVectorsGiveTheirExpectedResults(t *testing.T) {
	t.Parallel()
	v := loadVectors(t)
	key, err := ParsePublicKey([]byte(v.PublicKeyPEM))
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339, v.CheckTime)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]error{
		"valid": nil, "expired": ErrExpired, "wrong-scope": ErrMismatch,
		"tampered": ErrBadSignature, "no-prefix": ErrBadSignature, "wrong-key": ErrBadSignature,
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			sig, err := base64.StdEncoding.DecodeString(c.Signature)
			if err != nil {
				t.Fatal(err)
			}
			var r Request
			if err := json.Unmarshal([]byte(c.Request), &r); err != nil {
				t.Fatal(err)
			}
			expect := Expect{Action: r.Action, Repo: r.Repo, Target: r.Target, Scope: c.ExpectedScope}
			_, err = Check(key, []byte(c.Request), sig, expect, at, NonceDir(t.TempDir()))
			wantErr, ok := want[c.Name]
			if !ok {
				t.Fatalf("unknown vector case %q", c.Name)
			}
			if wantErr == nil && err != nil || wantErr != nil && !errors.Is(err, wantErr) {
				t.Fatalf("%s (expected_result %s): got %v, want %v", c.Name, c.ExpectedResult, err, wantErr)
			}
		})
	}
}

func TestCanonicalFormIsRequired(t *testing.T) {
	t.Parallel()
	v := loadVectors(t)
	var valid string
	for _, c := range v.Cases {
		if c.Name == "valid" {
			valid = c.Request
		}
	}
	var r Request
	if err := json.Unmarshal([]byte(valid), &r); err != nil {
		t.Fatal(err)
	}
	if got := encode(t, r); string(got) != valid {
		t.Fatalf("re-encoded valid vector:\n got %s\nwant %s", got, valid)
	}
	if b, err := r.Bytes(); err != nil || string(b) != valid {
		t.Fatalf("Bytes: %s %v", b, err)
	}

	k := testKey(t)
	good := string(encode(t, base()))
	for name, raw := range map[string]string{
		"whitespace":        strings.Replace(good, `{"action"`, `{ "action"`, 1),
		"keys out of order": strings.Replace(strings.Replace(good, `"action":"run-command",`, ``, 1), `"target"`, `"action":"run-command","target"`, 1),
		"escaped <":         strings.Replace(good, `a<b`, `a\u003cb`, 1),
		"duplicate key":     strings.Replace(good, `"scope":`, `"scope":"other","scope":`, 1),
		"unknown key":       strings.Replace(good, `"scope":`, `"extra":"x","scope":`, 1),
		"missing key":       strings.Replace(good, `"reason":"check the release",`, ``, 1),
		"trailing newline":  good + "\n",
	} {
		if raw == good {
			t.Fatalf("%s: the variant did not change the bytes", name)
		}
		_, err := Check(&k.PublicKey, []byte(raw), sign(t, k, []byte(raw)), expectOf(base()), now, NonceDir(t.TempDir()))
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: got %v, want ErrInvalidRequest", name, err)
		}
	}
}

func TestEveryFieldRuleIsChecked(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	trailing := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	trailing = trailing[:len(trailing)-1] + "B" // the unused low bits are no longer zero
	cases := map[string]func(*Request){
		"unknown action":          func(r *Request) { r.Action = "delete" },
		"other format":            func(r *Request) { r.Format = "nod-request-v2" },
		"issued_at with offset":   func(r *Request) { r.IssuedAt = "2026-12-02T10:00:00+00:00" },
		"issued_at with fraction": func(r *Request) { r.IssuedAt = "2026-12-02T10:00:00.5Z" },
		"expires_at not a time":   func(r *Request) { r.ExpiresAt = "soon" },
		"expires_at at issued_at": func(r *Request) { r.ExpiresAt = r.IssuedAt },
		"lifetime 15m1s":          func(r *Request) { r.ExpiresAt = "2026-12-02T10:15:01Z" },
		"nonce of 15 bytes":       func(r *Request) { r.Nonce = base64.RawURLEncoding.EncodeToString(make([]byte, 15)) },
		"nonce of 65 bytes":       func(r *Request) { r.Nonce = base64.RawURLEncoding.EncodeToString(make([]byte, 65)) },
		"padded nonce":            func(r *Request) { r.Nonce = base64.URLEncoding.EncodeToString(make([]byte, 16)) },
		"nonce trailing bits":     func(r *Request) { r.Nonce = trailing },
		"nonce not base64url":     func(r *Request) { r.Nonce = strings.Repeat("+", 22) },
		"reason over 1024":        func(r *Request) { r.Reason = strings.Repeat("r", 1025) },
		"repo without owner":      func(r *Request) { r.Repo = "app" },
		"repo with two slashes":   func(r *Request) { r.Repo = "a/b/c" },
		"repo with a space":       func(r *Request) { r.Repo = "a b/c" },
		"empty scope":             func(r *Request) { r.Scope = "" },
		"empty target":            func(r *Request) { r.Target = "" },
		"target over 4096":        func(r *Request) { r.Target = strings.Repeat("t", 4097) },
		"control character":       func(r *Request) { r.Target = "a\x01b" },
		"DEL character":           func(r *Request) { r.Target = "a\x7fb" },
		"line separator":          func(r *Request) { r.Reason = "a\u2028b" },
		"paragraph separator":     func(r *Request) { r.Scope = "a\u2029b" },
	}
	for name, change := range cases {
		r := base()
		change(&r)
		raw := encode(t, r)
		if _, err := Check(&k.PublicKey, raw, sign(t, k, raw), expectOf(r), now, NonceDir(t.TempDir())); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: got %v, want ErrInvalidRequest", name, err)
		}
		if _, err := r.Bytes(); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: Bytes accepted it", name)
		}
	}
	{
		r := base()
		r.Reason = strings.Repeat("r", 1024)
		r.Target = strings.Repeat("t", 4096)
		r.Nonce = base64.RawURLEncoding.EncodeToString(make([]byte, 64))
		raw := encode(t, r)
		if _, err := Check(&k.PublicKey, raw, sign(t, k, raw), expectOf(r), now, NonceDir(t.TempDir())); err != nil {
			t.Errorf("values at their limits: %v", err)
		}
	}
}

func TestIssuedAtMayBeAtMostAMinuteAhead(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	for ahead, ok := range map[time.Duration]bool{60 * time.Second: true, 61 * time.Second: false} {
		r := base()
		r.IssuedAt = now.Add(ahead).Format(timeLayout)
		r.ExpiresAt = now.Add(10 * time.Minute).Format(timeLayout)
		raw := encode(t, r)
		_, err := Check(&k.PublicKey, raw, sign(t, k, raw), expectOf(r), now, NonceDir(t.TempDir()))
		if ok && err != nil || !ok && !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("issued_at %s ahead: got %v", ahead, err)
		}
	}
}

func TestEachExpectedFieldMustMatch(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	raw := encode(t, base())
	sig := sign(t, k, raw)
	for name, change := range map[string]func(*Expect){
		"action": func(e *Expect) { e.Action = Release },
		"repo":   func(e *Expect) { e.Repo = "example/other" },
		"target": func(e *Expect) { e.Target += " " },
		"scope":  func(e *Expect) { e.Scope = "hook-session-0000" },
	} {
		want := expectOf(base())
		change(&want)
		dir := t.TempDir()
		if _, err := Check(&k.PublicKey, raw, sig, want, now, NonceDir(dir)); !errors.Is(err, ErrMismatch) {
			t.Errorf("%s: got %v, want ErrMismatch", name, err)
		}
		if files := nonceFiles(t, dir); len(files) != 0 {
			t.Errorf("%s: a refused request used its nonce: %v", name, files)
		}
	}
}

func TestANonceWorksOnce(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	dir := filepath.Join(t.TempDir(), "nonces")
	raw := encode(t, base())
	sig := sign(t, k, raw)

	// Requests that fail an earlier step leave no record.
	if _, err := Check(&k.PublicKey, raw, sig, expectOf(base()), issued.Add(16*time.Minute), NonceDir(dir)); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := Check(&k.PublicKey, raw, sig[:len(sig)-1], expectOf(base()), now, NonceDir(dir)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("bad signature: %v", err)
	}
	if files := nonceFiles(t, dir); len(files) != 0 {
		t.Fatalf("refused requests used the nonce: %v", files)
	}

	got, err := Check(&k.PublicKey, raw, sig, expectOf(base()), now, NonceDir(dir))
	if err != nil || got != base() {
		t.Fatalf("first use: %+v %v", got, err)
	}
	if _, err := Check(&k.PublicKey, raw, sig, expectOf(base()), now, NonceDir(dir)); !errors.Is(err, ErrReplayed) {
		t.Fatalf("second use: got %v, want ErrReplayed", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("nonce folder: %v %v", info, err)
		}
		raw, _ := base64.RawURLEncoding.DecodeString(base().Nonce)
		info, err = os.Stat(filepath.Join(dir, hex.EncodeToString(raw)))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("nonce file: %v %v", info, err)
		}
	}
}

func TestNonceDirUseIsAtomic(t *testing.T) {
	t.Parallel()
	d := NonceDir(t.TempDir())
	nonce := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 16))
	var wg sync.WaitGroup
	results := make(chan error, 16)
	for range 16 {
		wg.Go(func() { results <- d.Use(nonce, now.Add(time.Minute), now) })
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrReplayed):
			t.Fatalf("Use: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d goroutines used one nonce, want 1", ok)
	}
}

//gavel:serial replaces package variable clock
func TestNonceDirRemovesExpiredRecords(t *testing.T) {
	d := NonceDir(t.TempDir())
	old := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16))
	live := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 16))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	setClock(t, now.Add(-time.Minute))
	must(d.Use(old, now.Add(-time.Second), now.Add(-time.Minute)))
	must(d.Use(live, now.Add(time.Minute), now.Add(-time.Minute)))
	setClock(t, now)
	other := filepath.Join(string(d), "notes.txt")
	must(os.WriteFile(other, []byte("2000-01-01T00:00:00Z\n"), 0o600))

	must(d.Use(base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{3}, 16)), now.Add(time.Minute), now))
	files := strings.Join(nonceFiles(t, string(d)), " ")
	if strings.Contains(files, strings.Repeat("01", 16)) {
		t.Errorf("expired record kept: %s", files)
	}
	if !strings.Contains(files, strings.Repeat("02", 16)) || !strings.Contains(files, "notes.txt") {
		t.Errorf("a live record or another file was removed: %s", files)
	}
}

//gavel:serial replaces package variable clock
func TestUseRefusesAnApprovalThatExpiresBeforeItsRecord(t *testing.T) {
	d := NonceDir(t.TempDir())
	nonce := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{4}, 16))
	// The caller checked expiry at now, then paused past the expiry, when
	// another process could have pruned an earlier record of this nonce.
	setClock(t, now.Add(2*time.Minute))
	if err := d.Use(nonce, now.Add(time.Minute), now); !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v, want ErrExpired", err)
	}
}

func TestNonceDirRefusesNoncesThatAreNotCanonical(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	d := NonceDir(filepath.Join(parent, "nonces"))
	for _, nonce := range []string{
		"../x",
		"../" + strings.Repeat("A", 22),
		base64.URLEncoding.EncodeToString(make([]byte, 16)),
		base64.RawURLEncoding.EncodeToString(make([]byte, 15)),
	} {
		if err := d.Use(nonce, now.Add(time.Minute), now); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("Use(%q): got %v, want ErrInvalidRequest", nonce, err)
		}
	}
	if files := nonceFiles(t, parent); len(files) != 0 {
		t.Fatalf("refused nonces created files: %v", files)
	}
}

func TestNonceDirRefusesAFolderOthersCanWrite(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix folder modes")
	}
	nonce := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 16))
	for mode, ok := range map[os.FileMode]bool{0o770: false, 0o702: false, 0o700: true} {
		dir := filepath.Join(t.TempDir(), "nonces")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		err := NonceDir(dir).Use(nonce, now.Add(time.Minute), now)
		switch {
		case ok && err != nil:
			t.Errorf("mode %04o: %v", mode, err)
		case !ok && (err == nil || !strings.Contains(err.Error(), "chmod 700 "+dir)):
			t.Errorf("mode %04o: got %v, want a refusal that says chmod 700", mode, err)
		case !ok && len(nonceFiles(t, dir)) != 0:
			t.Errorf("mode %04o: a refused folder got a record", mode)
		}
	}
}

func TestPrepareCreatesOrChecksTheFolder(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix folder modes")
	}
	fresh := filepath.Join(t.TempDir(), "a", "nonces")
	if err := NonceDir(fresh).Prepare(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(fresh); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("new folder: %v %v", info, err)
	}
	if err := NonceDir(fresh).Prepare(); err != nil {
		t.Fatalf("existing 0700 folder: %v", err)
	}
	for _, mode := range []os.FileMode{0o770, 0o702, 0o500} {
		dir := filepath.Join(t.TempDir(), "nonces")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if err := NonceDir(dir).Prepare(); err == nil || !strings.Contains(err.Error(), "chmod 700") {
			t.Errorf("mode %04o: got %v, want a chmod 700 refusal", mode, err)
		}
	}
}

func TestNewRequestLifetimeIsWholeSeconds(t *testing.T) {
	t.Parallel()
	for _, frac := range []time.Duration{100 * time.Millisecond, 900 * time.Millisecond} {
		at := issued.Add(frac)
		r, err := NewRequest(Release, "a/b", "t", "s", "", at, 1500*time.Millisecond)
		if err != nil {
			t.Fatalf("now at +%s: %v", frac, err)
		}
		if r.IssuedAt != "2026-12-02T10:00:00Z" || r.ExpiresAt != "2026-12-02T10:00:01Z" {
			t.Errorf("now at +%s: issued %s, expires %s", frac, r.IssuedAt, r.ExpiresAt)
		}
	}
	if _, err := NewRequest(Release, "a/b", "t", "s", "", issued, 999*time.Millisecond); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("999ms: got %v, want ErrInvalidRequest", err)
	}
}

func TestNewRequestBuildsAValidRequest(t *testing.T) {
	t.Parallel()
	k := testKey(t)
	at := time.Date(2026, 12, 2, 5, 0, 0, 123456789, time.FixedZone("EST", -5*3600))
	r, err := NewRequest(Release, "queone/gkit", "./build.sh v1.0.0", "release-1", "", at, 10*time.Minute+500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if r.IssuedAt != "2026-12-02T10:00:00Z" || r.ExpiresAt != "2026-12-02T10:10:00Z" || r.Format != Format {
		t.Fatalf("times or format: %+v", r)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(r.Nonce); err != nil || len(raw) != 16 {
		t.Fatalf("nonce %q: %v", r.Nonce, err)
	}
	other, _ := NewRequest(Release, "queone/gkit", "./build.sh v1.0.0", "release-1", "", at, time.Minute)
	if other.Nonce == r.Nonce {
		t.Fatal("two requests got one nonce")
	}
	b, err := r.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Check(&k.PublicKey, b, sign(t, k, b), expectOf(r), at.Add(time.Minute), NonceDir(t.TempDir())); err != nil || got != r {
		t.Fatalf("Check: %+v %v", got, err)
	}

	for name, call := range map[string]func() error{
		"zero ttl":     func() error { _, err := NewRequest(Release, "a/b", "t", "s", "", at, 0); return err },
		"negative ttl": func() error { _, err := NewRequest(Release, "a/b", "t", "s", "", at, -time.Minute); return err },
		"ttl over 15m": func() error {
			_, err := NewRequest(Release, "a/b", "t", "s", "", at, 15*time.Minute+time.Second)
			return err
		},
		"unknown action": func() error { _, err := NewRequest("delete", "a/b", "t", "s", "", at, time.Minute); return err },
		"bad repo":       func() error { _, err := NewRequest(Release, "ab", "t", "s", "", at, time.Minute); return err },
		"empty scope":    func() error { _, err := NewRequest(Release, "a/b", "t", "", "", at, time.Minute); return err },
		"empty target":   func() error { _, err := NewRequest(Release, "a/b", "", "s", "", at, time.Minute); return err },
		"control char":   func() error { _, err := NewRequest(Release, "a/b", "t", "s", "a\nb", at, time.Minute); return err },
	} {
		if err := call(); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: got %v, want ErrInvalidRequest", name, err)
		}
	}
}

func TestParsePublicKeyAcceptsOnlyP256(t *testing.T) {
	t.Parallel()
	if _, err := ParsePublicKey([]byte(loadVectors(t).PublicKeyPEM)); err != nil {
		t.Fatalf("vector key: %v", err)
	}
	pemOf := func(pub any) []byte {
		der, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string][]byte{
		"no PEM block": []byte("not a key"),
		"RSA key":      pemOf(&rsaKey.PublicKey),
		"P-384 key":    pemOf(&p384.PublicKey),
	} {
		if _, err := ParsePublicKey(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The package doc warns that an approval proves only the headline.
func TestPackageDocCarriesTheTrustWarning(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "approval.go", nil, parser.PackageClauseOnly|parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if file.Doc == nil {
		t.Fatal("approval.go has no package doc comment")
	}
	doc := strings.Join(strings.Fields(file.Doc.Text()), " ")
	for _, sentence := range []string{
		"It does not prove that the person read the target: a caller can run nod approve itself, and the request fields then print to that caller's terminal.",
		"Treat an approval as proof of approval for the headline only.",
	} {
		if !strings.Contains(doc, sentence) {
			t.Errorf("package doc lacks the trust warning %q", sentence)
		}
	}
}
