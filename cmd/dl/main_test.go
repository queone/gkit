package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDenoHintShownOnlyWhenDenoMissing(t *testing.T) {
	t.Parallel()
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	found := func(string) (string, error) { return "/opt/homebrew/bin/deno", nil }

	hint := denoHint(missing)
	if !strings.Contains(hint, "brew install deno") {
		t.Errorf("missing-deno hint = %q, want it to name 'brew install deno'", hint)
	}
	if !strings.HasPrefix(hint, Yellow) || !strings.Contains(hint, Reset) {
		t.Errorf("missing-deno hint = %q, want yellow-wrapped", hint)
	}
	if hint := denoHint(found); hint != "" {
		t.Errorf("installed-deno hint = %q, want empty", hint)
	}
}

func mustParse(t *testing.T, args ...string) dlOptions {
	t.Helper()
	o, err := parseDownloadArgs(append(args, "out.mp4", "https://example.com/v"))
	if err != nil {
		t.Fatalf("parse %q: %v", args, err)
	}
	return o
}

// The default selector tries the 360p rung in landscape, then the same rung
// in portrait, then falls back to the smallest split or muxed format.
func TestDefaultDownloadCapsAt360pInEitherOrientation(t *testing.T) {
	t.Parallel()
	got := ytDlpArgs(mustParse(t))
	want := []string{
		"-f", "bv*[vcodec^=avc1][height<=360][width<=640]+ba[ext=m4a]/b[ext=mp4][height<=360][width<=640]/b[height<=360][width<=640]" +
			"/bv*[vcodec^=avc1][height<=640][width<=360]+ba[ext=m4a]/b[ext=mp4][height<=640][width<=360]/b[height<=640][width<=360]" +
			"/wv+wa/w",
		"-o", "out.mp4", "--recode-video", "mp4", "--color", "stderr:always", "https://example.com/v",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("default args = %q, want %q", got, want)
	}
}

func TestCookiesFlagPassesBrowserToYtDlp(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"-c", "--cookies"} {
		got := ytDlpArgs(mustParse(t, flag, "safari"))
		tail := []string{"--cookies-from-browser", "safari", "https://example.com/v"}
		if len(got) < len(tail) || !reflect.DeepEqual(got[len(got)-len(tail):], tail) {
			t.Errorf("%s safari args = %q, want them to end with %q", flag, got, tail)
		}
	}
	if got := ytDlpArgs(mustParse(t)); strings.Contains(strings.Join(got, " "), loginMarker) {
		t.Errorf("args without -c = %q, want no browser cookies", got)
	}
}

func TestCookiesFileParsesHostBrowserLines(t *testing.T) {
	t.Parallel()
	in := "# sites that need a login\n\nreddit.com safari\n  .Example.ORG  firefox \n"
	got, err := parseCookieSites(strings.NewReader(in), "cookies")
	if err != nil {
		t.Fatal(err)
	}
	want := []cookieSite{{host: "reddit.com", browser: "safari"}, {host: "example.org", browser: "firefox"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parsed sites = %+v, want %+v", got, want)
	}
	for _, bad := range []string{"reddit.com", "reddit.com safari extra"} {
		_, err := parseCookieSites(strings.NewReader(bad+"\n"), "cookies")
		if err == nil || !strings.Contains(err.Error(), "cookies line 1") {
			t.Errorf("parse %q error = %v, want one naming cookies line 1", bad, err)
		}
	}
}

func TestSiteBrowserMatchesHostAndSubdomains(t *testing.T) {
	t.Parallel()
	sites := []cookieSite{{host: "reddit.com", browser: "safari"}, {host: "example.org", browser: "firefox"}}
	cases := map[string]string{
		"https://www.reddit.com/r/videos/comments/abc": "safari",
		"https://old.REDDIT.com/r/x":                   "safari",
		"reddit.com/r/x":                               "safari",
		"https://example.org/v":                        "firefox",
		"https://notreddit.com/r/x":                    "",
		"https://reddit.com.evil.net/x":                "",
		"https://youtube.com/watch?v=1":                "",
	}
	for rawURL, want := range cases {
		if got := siteBrowser(rawURL, sites); got != want {
			t.Errorf("siteBrowser(%q) = %q, want %q", rawURL, got, want)
		}
	}
	if got := siteBrowser("https://www.reddit.com/r/x", nil); got != "" {
		t.Errorf("siteBrowser with no sites = %q, want empty", got)
	}
}

//gavel:serial sets environment variables
func TestLoadCookieSitesReadsXDGFileOrNothing(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	sites, err := loadCookieSites()
	if err != nil || sites != nil {
		t.Errorf("missing file: sites = %v, err = %v, want nil, nil", sites, err)
	}
	path := filepath.Join(dir, "dl", "cookies")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("reddit.com safari\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sites, err = loadCookieSites()
	if err != nil {
		t.Fatal(err)
	}
	if got := siteBrowser("https://www.reddit.com/r/x", sites); got != "safari" {
		t.Errorf("browser from %s = %q, want safari", path, got)
	}
	if err := os.WriteFile(path, []byte("reddit.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCookieSites(); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("malformed file error = %v, want one naming %s", err, path)
	}
}

func TestOutputPathPlacesOnlyBareNamesInDownloadDir(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("/home", "u", "Downloads")
	cases := []struct{ name, dir, want string }{
		{"v", dir, filepath.Join(dir, "v")},
		{"v.mp4", dir, filepath.Join(dir, "v.mp4")},
		{"./v", dir, "./v"},
		{"sub/v", dir, "sub/v"},
		{"/tmp/v", dir, "/tmp/v"},
		{"v", "", "v"},
	}
	for _, c := range cases {
		if got := outputPath(c.name, c.dir); got != c.want {
			t.Errorf("outputPath(%q, %q) = %q, want %q", c.name, c.dir, got, c.want)
		}
	}
}

//gavel:serial sets environment variables
func TestDownloadDirPrefersXDGThenHomeDownloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DOWNLOAD_DIR", "")
	if got := downloadDir(); got != "" {
		t.Errorf("missing ~/Downloads = %q, want empty", got)
	}

	downloads := filepath.Join(home, "Downloads")
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := downloadDir(); got != downloads {
		t.Errorf("default = %q, want %q", got, downloads)
	}

	t.Setenv("XDG_DOWNLOAD_DIR", "relative/dir")
	if got := downloadDir(); got != downloads {
		t.Errorf("relative XDG_DOWNLOAD_DIR = %q, want fallback %q", got, downloads)
	}

	xdg := t.TempDir()
	t.Setenv("XDG_DOWNLOAD_DIR", xdg)
	if got := downloadDir(); got != xdg {
		t.Errorf("absolute XDG_DOWNLOAD_DIR = %q, want %q", got, xdg)
	}
}

func TestStderrWatcherFindsCookiesRequestSplitAcrossWrites(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	l := &stderrWatcher{w: &out}
	chunks := []string{
		"ERROR: [Reddit] 1x58kxn: Account authentication is required. Use --cookies-fr",
		"om-browser or --cookies for the authentication.\n",
	}
	for _, c := range chunks {
		if n, err := l.Write([]byte(c)); err != nil || n != len(c) {
			t.Fatalf("write %q = %d, %v", c, n, err)
		}
	}
	if !l.asked {
		t.Error("split marker not found")
	}
	if got, want := out.String(), strings.Join(chunks, ""); got != want {
		t.Errorf("passed through %q, want %q", got, want)
	}

	quiet := &stderrWatcher{w: &bytes.Buffer{}}
	quiet.Write([]byte("ERROR: Unsupported URL: https://example.com/v\n"))
	if quiet.asked {
		t.Error("unrelated error flagged as a login request")
	}
}

func TestLoginHintShownOnlyWhenLoginNeededWithoutCookies(t *testing.T) {
	t.Parallel()
	hint := loginHint(true, "")
	if !strings.Contains(hint, "-c BROWSER") {
		t.Errorf("login hint = %q, want it to name -c BROWSER", hint)
	}
	if !strings.HasPrefix(hint, Yellow) || !strings.Contains(hint, Reset) {
		t.Errorf("login hint = %q, want yellow-wrapped", hint)
	}
	if hint := loginHint(true, "safari"); hint != "" {
		t.Errorf("hint with -c safari = %q, want empty", hint)
	}
	if hint := loginHint(false, ""); hint != "" {
		t.Errorf("hint without a login request = %q, want empty", hint)
	}
}

func TestSafariHintShownOnlyWhenCookieFileBlocked(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root opens files regardless of permissions")
	}
	home := t.TempDir()
	if hint := safariHint("safari", home); hint != "" {
		t.Errorf("missing cookie file hint = %q, want empty so yt-dlp reports it", hint)
	}

	writeCookieFile := func(rel string, perm os.FileMode) string {
		t.Helper()
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, perm); err != nil {
			t.Fatal(err)
		}
		return path
	}
	container := writeCookieFile(safariCookieFiles[1], 0o000)
	for _, browser := range []string{"safari", "Safari"} {
		hint := safariHint(browser, home)
		if !strings.Contains(hint, "Full Disk Access") {
			t.Errorf("%s blocked hint = %q, want it to name Full Disk Access", browser, hint)
		}
		if !strings.HasPrefix(hint, Yellow) || !strings.Contains(hint, Reset) {
			t.Errorf("%s blocked hint = %q, want yellow-wrapped", browser, hint)
		}
	}
	if hint := safariHint("firefox", home); hint != "" {
		t.Errorf("firefox hint = %q, want empty", hint)
	}

	// yt-dlp reads the first cookie file it finds, so a readable one wins.
	legacy := writeCookieFile(safariCookieFiles[0], 0o600)
	if hint := safariHint("safari", home); hint != "" {
		t.Errorf("readable first cookie file hint = %q, want empty", hint)
	}
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(container, 0o600); err != nil {
		t.Fatal(err)
	}
	if hint := safariHint("safari", home); hint != "" {
		t.Errorf("readable cookie file hint = %q, want empty", hint)
	}
}

// Equal caps describe a square, so the swapped orientation adds nothing.
func TestSquareCapsEmitOneOrientation(t *testing.T) {
	t.Parallel()
	want := "bv*[vcodec^=avc1][height<=480][width<=480]+ba[ext=m4a]/b[ext=mp4][height<=480][width<=480]/b[height<=480][width<=480]/wv+wa/w"
	if got := buildFormat(mustParse(t, "-q", "480", "-w", "480")); got != want {
		t.Errorf("-q 480 -w 480 format = %q, want %q", got, want)
	}
}

func TestSingleDimensionDerivesOtherCapAt16x9(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		h, w int
	}{
		{[]string{"-q", "480"}, 480, 854},
		{[]string{"-q", "720"}, 720, 1280},
		{[]string{"-w", "640"}, 360, 640},
		{[]string{"--quality", "1080"}, 1080, 1920},
		{[]string{"-q", "360", "-w", "800"}, 360, 800},
	}
	for _, c := range cases {
		o := mustParse(t, c.args...)
		if o.height != c.h || o.width != c.w {
			t.Errorf("%q caps = %dx%d, want %dx%d", c.args, o.height, o.width, c.h, c.w)
		}
	}
}

func TestBestModeUncappedUnlessSized(t *testing.T) {
	t.Parallel()
	if got := buildFormat(mustParse(t, "-b")); got != formatBest {
		t.Errorf("-b format = %q, want %q", got, formatBest)
	}
	want := "bv*[ext=mp4][height<=480][width<=854]+ba[ext=m4a]/b[ext=mp4][height<=480][width<=854]/b[height<=480][width<=854]" +
		"/bv*[ext=mp4][height<=854][width<=480]+ba[ext=m4a]/b[ext=mp4][height<=854][width<=480]/b[height<=854][width<=480]" +
		"/wv+wa/w"
	if got := buildFormat(mustParse(t, "-b", "-q", "480")); got != want {
		t.Errorf("-b -q 480 format = %q, want %q", got, want)
	}
}

func TestParseDownloadArgsOrderingAndErrors(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"-q", "480", "-b"},
		{"-b", "-q", "480"},
		{"-w", "640", "-q", "360"},
	} {
		o := mustParse(t, args...)
		if o.filename != "out.mp4" || o.url != "https://example.com/v" {
			t.Errorf("%q positionals = %q %q", args, o.filename, o.url)
		}
	}
	trailing, err := parseDownloadArgs([]string{"out.mp4", "https://example.com/v", "-c", "safari"})
	if err != nil || trailing.filename != "out.mp4" || trailing.url != "https://example.com/v" || trailing.browser != "safari" {
		t.Errorf("trailing -c safari = %+v, %v", trailing, err)
	}
	between, err := parseDownloadArgs([]string{"out.mp4", "-q", "480", "https://example.com/v"})
	if err != nil || between.filename != "out.mp4" || between.url != "https://example.com/v" || between.height != 480 {
		t.Errorf("-q 480 between positionals = %+v, %v", between, err)
	}
	for _, args := range [][]string{
		{"-q", "out.mp4", "https://example.com/v"},
		{"-q", "0", "out.mp4", "https://example.com/v"},
		{"-q", "-5", "out.mp4", "https://example.com/v"},
		{"-w", "abc", "out.mp4", "https://example.com/v"},
		{"-q"},
		{"-x", "out.mp4", "https://example.com/v"},
		{"-c"},
		{"-c", "", "out.mp4", "https://example.com/v"},
		{"-c", "-q", "480", "out.mp4", "https://example.com/v"},
		{"out.mp4"},
		{"out.mp4", "https://example.com/v", "-c"},
		{"out.mp4", "https://example.com/v", "-q"},
		{"out.mp4", "https://example.com/v", "extra"},
	} {
		if _, err := parseDownloadArgs(args); err == nil {
			t.Errorf("parse %q: expected error, got none", args)
		}
	}
}

func TestFFmpegHighlighterColorsPostProcessingLines(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	h := &ffmpegHighlighter{w: &out}

	// Chunks split mid-line and mixing \r progress updates with \n lines.
	chunks := []string{
		"[download]  50.0% of 1GiB\r",
		"[download] 100% of 1GiB\n[Mer",
		"ger] Merging formats into \"v.mp4\"\n",
		"[VideoConvertor] Converting video from webm to mp4\n",
		"Deleting original file v.f401.mp4",
	}
	for _, c := range chunks {
		n, err := h.Write([]byte(c))
		if err != nil {
			t.Fatalf("write %q: %v", c, err)
		}
		if n != len(c) {
			t.Fatalf("write %q returned %d, want %d", c, n, len(c))
		}
	}
	if err := h.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	want := "[download]  50.0% of 1GiB\r" +
		"[download] 100% of 1GiB\n" +
		Yellow + "[Merger] (ffmpeg) Merging formats into \"v.mp4\"" + Reset + "\n" +
		Yellow + "[VideoConvertor] (ffmpeg) Converting video from webm to mp4" + Reset + "\n" +
		"Deleting original file v.f401.mp4"
	if got := out.String(); got != want {
		t.Errorf("highlighted output = %q, want %q", got, want)
	}
}

func TestFFmpegHighlighterFlushOnEmptyBuffer(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	h := &ffmpegHighlighter{w: &out}
	if err := h.Flush(); err != nil {
		t.Fatalf("flush empty: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("flush empty wrote %q, want nothing", out.String())
	}
}

//gavel:serial replaces os.Args
func TestVersionAliases(t *testing.T) {
	const envName = "GKIT_DL_VERSION_FLAG"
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
			cmd.Env = append(os.Environ(), "PATH=", envName+"="+flag)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("run %s without yt-dlp on PATH: %v", flag, err)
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

// fakeYtDlp plays one scripted yt-dlp run per call and records each call's
// arguments. Each step writes its stderr chunks, then returns its error.
type fakeYtDlp struct {
	steps []fakeStep
	calls [][]string
}

type fakeStep struct {
	stderr []string
	err    error
}

func (f *fakeYtDlp) run(args []string, _, stderr io.Writer) error {
	f.calls = append(f.calls, append([]string(nil), args...))
	if len(f.calls) > len(f.steps) {
		return errors.New("unexpected extra yt-dlp run")
	}
	step := f.steps[len(f.calls)-1]
	for _, c := range step.stderr {
		stderr.Write([]byte(c))
	}
	return step.err
}

// fakeFetch returns link or err and counts its calls.
type fakeFetch struct {
	link  string
	err   error
	calls []string
}

func (f *fakeFetch) fetch(pageURL string) (string, error) {
	f.calls = append(f.calls, pageURL)
	return f.link, f.err
}

// earlyHintError is yt-dlp's colored error line for the muse.ai failure.
const earlyHintError = "\x1b[0;31mERROR:\x1b[0m [generic] 0kzqKjRwQd72: Unable to download webpage: HTTP Error 103: - (caused by <HTTPError 103: ->)\n"

// runDownload drives downloadVideo with the fakes and the extra dl options,
// saving into a temp folder, and returns what it wrote.
func runDownload(t *testing.T, run *fakeYtDlp, fetch *fakeFetch, opts ...string) (string, string, error) {
	t.Helper()
	o := mustParse(t, opts...)
	o.filename = filepath.Join(t.TempDir(), "clip")
	var stdout, stderr bytes.Buffer
	d := downloader{run: run.run, fetch: fetch.fetch, stdout: &stdout, stderr: &stderr}
	err := downloadVideo(o, d)
	return stdout.String(), stderr.String(), err
}

const retryNotice = "retrying with the page's video link"

func TestEarlyHintFailureRetriesOnceWithPageLink(t *testing.T) {
	t.Parallel()
	half := len(earlyHintError) / 2
	run := &fakeYtDlp{steps: []fakeStep{
		{stderr: []string{earlyHintError[:half], earlyHintError[half:]}, err: errors.New("exit status 1")},
		{},
	}}
	fetch := &fakeFetch{link: "https://cdn.example/v.mp4"}
	stdout, _, err := runDownload(t, run, fetch, "-c", "firefox")
	if err != nil {
		t.Fatalf("downloadVideo = %v, want nil after a successful retry", err)
	}
	if n := strings.Count(stdout, retryNotice); n != 1 {
		t.Errorf("retry notices = %d, want 1 in %q", n, stdout)
	}
	if want := []string{"https://example.com/v"}; !reflect.DeepEqual(fetch.calls, want) {
		t.Errorf("fetches = %q, want %q", fetch.calls, want)
	}
	if len(run.calls) != 2 {
		t.Fatalf("yt-dlp runs = %d, want 2", len(run.calls))
	}
	first, second := run.calls[0], run.calls[1]
	if i := slices.Index(first, "--cookies-from-browser"); i < 0 || i+1 >= len(first) || first[i+1] != "firefox" {
		t.Errorf("first args = %q, want --cookies-from-browser then firefox", first)
	}
	want := append(append([]string(nil), first[:len(first)-1]...), "https://cdn.example/v.mp4")
	if !reflect.DeepEqual(second, want) {
		t.Errorf("retry args = %q, want %q", second, want)
	}
}

func TestNoFetchWithoutFailedEarlyHintError(t *testing.T) {
	t.Parallel()
	exit := errors.New("exit status 1")
	cases := map[string]fakeStep{
		"success after marker":       {stderr: []string{earlyHintError}},
		"output error after success": {stderr: []string{earlyHintError}, err: outputError{errors.New("broken pipe")}},
		"other HTTP error":           {stderr: []string{"ERROR: [generic] x: Unable to download webpage: HTTP Error 403: Forbidden\n"}, err: exit},
		"103 only in warning":        {stderr: []string{"WARNING: [generic] x: Unable to download webpage: HTTP Error 103: -\n", "ERROR: Unsupported URL\n"}, err: exit},
	}
	for name, step := range cases {
		run := &fakeYtDlp{steps: []fakeStep{step}}
		fetch := &fakeFetch{link: "https://cdn.example/v.mp4"}
		_, _, err := runDownload(t, run, fetch)
		if len(fetch.calls) != 0 || len(run.calls) != 1 {
			t.Errorf("%s: fetches = %d, runs = %d, want 0 and 1", name, len(fetch.calls), len(run.calls))
		}
		if (step.err == nil) != (err == nil) {
			t.Errorf("%s: downloadVideo = %v, want error only when yt-dlp failed", name, err)
		}
	}
}

// failWriter fails every write.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestRunProgramSeparatesOutputErrorsFromExitErrors(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	err := runProgram("sh", []string{"-c", "echo hi"}, failWriter{}, io.Discard)
	if !errors.As(err, new(outputError)) || err.Error() != "broken pipe" {
		t.Errorf("successful exit with a failed writer = %v, want an outputError with the writer's message", err)
	}
	err = runProgram("sh", []string{"-c", "exit 3"}, io.Discard, io.Discard)
	if err == nil || errors.As(err, new(outputError)) {
		t.Errorf("exit 3 = %v, want an exit error", err)
	}
}

func TestEarlyHintRetryEndsWithLastFailure(t *testing.T) {
	t.Parallel()
	errFirst, errFetch, errRetry := errors.New("first"), errors.New("fetch"), errors.New("retry")

	run := &fakeYtDlp{steps: []fakeStep{{stderr: []string{earlyHintError}, err: errFirst}}}
	_, stderr, err := runDownload(t, run, &fakeFetch{err: errFetch})
	if !errors.Is(err, errFirst) || errors.Is(err, errFetch) || len(run.calls) != 1 {
		t.Errorf("failed fetch: err = %v, runs = %d, want the first run's error and 1 run", err, len(run.calls))
	}
	if !strings.Contains(stderr, "fetch") {
		t.Errorf("failed fetch: stderr = %q, want the fetch reason", stderr)
	}

	login := "ERROR: [x] y: Account authentication is required. Use --cookies-from-browser or --cookies\n"
	run = &fakeYtDlp{steps: []fakeStep{
		{stderr: []string{earlyHintError}, err: errFirst},
		{stderr: []string{earlyHintError, login}, err: errRetry},
	}}
	fetch := &fakeFetch{link: "https://cdn.example/v.mp4"}
	_, stderr, err = runDownload(t, run, fetch)
	if !errors.Is(err, errRetry) || len(run.calls) != 2 || len(fetch.calls) != 1 {
		t.Errorf("failed retry: err = %v, runs = %d, fetches = %d, want the retry's error, 2 runs, 1 fetch",
			err, len(run.calls), len(fetch.calls))
	}
	if !strings.Contains(stderr, "-c BROWSER") {
		t.Errorf("failed retry: stderr = %q, want the retry's login hint", stderr)
	}
}

func TestStderrWatcherReadsMarkersOnLongLines(t *testing.T) {
	t.Parallel()
	pad := strings.Repeat("x", 100<<10)
	line := "\x1b[0;31mERROR:\x1b[0m " + pad + earlyHintMarker + ": -\n"
	w := &stderrWatcher{w: io.Discard}
	cut := len(line) - 20
	w.Write([]byte(line[:cut]))
	w.Write([]byte(line[cut:]))
	if !w.earlyHint {
		t.Error("long ERROR line with a split 103 marker not flagged")
	}

	w = &stderrWatcher{w: io.Discard}
	w.Write([]byte("ERROR: Use " + loginMarker + " " + pad))
	w.Write([]byte(pad))
	w.Flush()
	if !w.asked {
		t.Error("login marker early on a long unfinished line not flagged")
	}
	if w.earlyHint {
		t.Error("line without the 103 marker flagged")
	}
}

// metaPage returns a page head holding the given meta tags.
func metaPage(tags ...string) string {
	return "<!DOCTYPE html><html><head>" + strings.Join(tags, "") + "</head><body>hi</body></html>"
}

func testClient() *http.Client { return &http.Client{Timeout: 2 * time.Second} }

func TestPageClientTimesOutAfter30s(t *testing.T) {
	t.Parallel()
	if got := newPageClient().Timeout; got != 30*time.Second {
		t.Errorf("page client timeout = %v, want 30s", got)
	}
}

func TestPageVideoLinkSkipsEarlyHintsAndPrefersSecureLink(t *testing.T) {
	t.Parallel()
	record := func(r *http.Request) {
		if c := r.Header.Values("Cookie"); len(c) != 0 {
			t.Errorf("%s: Cookie headers = %q, want none", r.URL.Path, c)
		}
	}
	page := metaPage(
		`<meta property="og:video" content="https://cdn.example/plain.mp4">`,
		`<meta content="https://cdn.example/secure.mp4?a=1&amp;b=2" property="og:video:secure_url">`,
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/share", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		http.Redirect(w, r, "/page", http.StatusFound)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Header().Add("Link", "</font.woff2>; rel=preload")
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, page)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	link, err := liveDownloader().fetch(srv.URL + "/share")
	if err != nil || link != "https://cdn.example/secure.mp4?a=1&b=2" {
		t.Errorf("link = %q, %v, want the unescaped secure link", link, err)
	}
}

// serve answers every request with body and status.
func serve(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPageVideoLinkFallsBackAndDefaultsToHTTPS(t *testing.T) {
	t.Parallel()
	for _, secure := range []string{"/relative.mp4", "https://:443/video.mp4"} {
		srv := serve(t, http.StatusOK, metaPage(
			`<meta property="og:video:secure_url" content="`+secure+`">`,
			`<meta property="og:video" content="https://cdn.example/plain.mp4">`,
		))
		if link, err := pageVideoLink(testClient(), srv.URL); err != nil || link != "https://cdn.example/plain.mp4" {
			t.Errorf("secure %q: link = %q, %v, want the og:video fallback", secure, link, err)
		}
	}

	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, metaPage(`<meta property="og:video" content="https://cdn.example/tls.mp4">`))
	}))
	defer tls.Close()
	bare := strings.TrimPrefix(tls.URL, "https://")
	for _, u := range []string{bare, bare + "/watch?next=https://cdn.test", "//" + bare} {
		if link, err := pageVideoLink(tls.Client(), u); err != nil || link != "https://cdn.example/tls.mp4" {
			t.Errorf("scheme-less %q: link = %q, %v, want it fetched over https", u, link, err)
		}
	}
}

func TestPageVideoLinkSizeLimit(t *testing.T) {
	t.Parallel()
	head := metaPage(`<meta property="og:video" content="https://cdn.example/v.mp4">`)
	const fiveMiB = 5 << 20
	for _, size := range []int{fiveMiB, fiveMiB + 1} {
		body := head + strings.Repeat(" ", size-len(head))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush() // chunked: no Content-Length
			io.WriteString(w, body)
		}))
		link, err := pageVideoLink(testClient(), srv.URL)
		srv.Close()
		if fits := size <= fiveMiB; fits != (err == nil) || fits != (link != "") {
			t.Errorf("size %d: link = %q, err = %v, want a link only when it fits", size, link, err)
		}
	}
}

func TestPageVideoLinkFailures(t *testing.T) {
	t.Parallel()
	cases := map[string]*httptest.Server{
		"no tag":        serve(t, http.StatusOK, metaPage(`<meta property="og:title" content="x">`)),
		"non-http link": serve(t, http.StatusOK, metaPage(`<meta property="og:video" content="ftp://cdn.example/v.mp4">`)),
		"not found":     serve(t, http.StatusNotFound, metaPage(`<meta property="og:video" content="https://cdn.example/v.mp4">`)),
	}
	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><head><meta property="og:video" content="https://cdn.example/v.mp4">`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(stall.Close)
	cases["stalled body"] = stall
	for name, srv := range cases {
		client := testClient()
		if name == "stalled body" {
			client = &http.Client{Timeout: 200 * time.Millisecond}
		}
		link, err := pageVideoLink(client, srv.URL)
		if err == nil || link != "" {
			t.Errorf("%s: link = %q, err = %v, want an error and no link", name, link, err)
		}
		var ne net.Error
		if timedOut := errors.As(err, &ne) && ne.Timeout(); timedOut != (name == "stalled body") {
			t.Errorf("%s: err = %v, timeout = %v, want a timeout only for the stalled body", name, err, timedOut)
		}
	}
}
