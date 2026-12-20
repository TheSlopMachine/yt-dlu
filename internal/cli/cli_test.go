package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TheSlopMachine/lifecycle/configuration"
	"github.com/TheSlopMachine/lifecycle/lifecycletest"
	"github.com/TheSlopMachine/lifecycle/text"
	ytdlu "github.com/TheSlopMachine/yt-dlu"
	"github.com/TheSlopMachine/yt-dlu/media"
)

func newTestProgram(factory ClientFactory, lookupEnv func(string) string) *Options {
	return &Options{
		Build: BuildInfo{
			Version: "1.2.3",
			Commit:  "abc1234",
			Time:    "2026-12-20T00:00:00Z",
		},
		ClientFactory: factory,
		LookupEnv:     lookupEnv,
	}
}

func TestCatalogAndProgramValidation(t *testing.T) {
	if err := text.Verify(catalog); err != nil {
		t.Fatalf("catalog verification failed: %v", err)
	}
	if err := configuration.ValidateMigrations(migrations); err != nil {
		t.Fatalf("migrations validation failed: %v", err)
	}
	program := NewProgram(*newTestProgram(nil, nil))
	if err := program.Validate(); err != nil {
		t.Fatalf("program validation failed: %v", err)
	}
}

func TestExitCodeMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, ExitSuccess},
		{"broken pipe io", io.ErrClosedPipe, ExitSuccess},
		{"broken pipe syscall", fmt.Errorf("write stdout: %w", syscall.EPIPE), ExitSuccess},
		{"invalid input", media.ErrInvalidInput, ExitUsage},
		{"unsupported", media.ErrUnsupported, ExitNotFound},
		{"not found", media.ErrNotFound, ExitNotFound},
		{"auth required", media.ErrAuthRequired, ExitAccessDenied},
		{"geo blocked", media.ErrGeoBlocked, ExitAccessDenied},
		{"drm protected", media.ErrDRMProtected, ExitAccessDenied},
		{"rate limited", media.ErrRateLimited, ExitNetwork},
		{"protocol", media.ErrProtocol, ExitNetwork},
		{"external tool", media.ErrExternalTool, ExitExternalTool},
		{"canceled", media.ErrCanceled, ExitCanceled},
		{"context canceled", context.Canceled, ExitCanceled},
		{"context deadline", context.DeadlineExceeded, ExitCanceled},
		{"conflict", media.ErrConflict, ExitConflict},
		{"exhausted", media.ErrExhausted, ExitGeneral},
		{"wrapped media error", media.Wrap(media.ErrRateLimited, "test", "https://example.com/?token=secret", "slow down", errors.New("429")), ExitNetwork},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := ExitCodeFor(testCase.err)
			if got != testCase.want {
				t.Fatalf("ExitCodeFor(%v) = %d, want %d", testCase.err, got, testCase.want)
			}
		})
	}
}

func TestMergeBatchExitCode(t *testing.T) {
	if got := MergeBatchExitCode(ExitSuccess, ExitNotFound); got != ExitNotFound {
		t.Fatalf("got %d, want %d", got, ExitNotFound)
	}
	if got := MergeBatchExitCode(ExitGeneral, ExitAccessDenied); got != ExitAccessDenied {
		t.Fatalf("got %d, want %d", got, ExitAccessDenied)
	}
	if got := MergeBatchExitCode(ExitAccessDenied, ExitCanceled); got != ExitCanceled {
		t.Fatalf("got %d, want %d", got, ExitCanceled)
	}
}

func TestVersionAndSitesCommands(t *testing.T) {
	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))

	versionResult := lifecycletest.Run(t, program, "version")
	if versionResult.Code != 0 {
		t.Fatalf("version exit=%d stderr=%s", versionResult.Code, versionResult.Errors)
	}
	if !strings.HasPrefix(versionResult.Output, "yt-dlu version 1.2.3\n") {
		t.Fatalf("unexpected version output: %q", versionResult.Output)
	}

	sitesResult := lifecycletest.Run(t, program, "sites", "--json")
	if sitesResult.Code != 0 {
		t.Fatalf("sites exit=%d stderr=%s", sitesResult.Code, sitesResult.Errors)
	}
	var sites []ytdlu.SiteInfo
	if err := json.Unmarshal([]byte(sitesResult.Output), &sites); err != nil {
		t.Fatalf("sites json invalid: %v\noutput=%s", err, sitesResult.Output)
	}
	if len(sites) == 0 {
		t.Fatal("expected at least one registered extractor")
	}
}

func TestConfigLifecycleAndSecretMasking(t *testing.T) {
	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))

	initResult := lifecycletest.Run(t, program, "config", "init")
	if initResult.Code != 0 {
		t.Fatalf("config init exit=%d stderr=%s", initResult.Code, initResult.Errors)
	}

	setResult := lifecycletest.Run(t, program, "config", "set", "YT_DLU_PROXY_URL", "socks5://user:hunter2@127.0.0.1:1080")
	if setResult.Code != 0 {
		t.Fatalf("config set exit=%d stderr=%s", setResult.Code, setResult.Errors)
	}

	listResult := lifecycletest.Run(t, program, "config", "list")
	if listResult.Code != 0 {
		t.Fatalf("config list exit=%d stderr=%s", listResult.Code, listResult.Errors)
	}
	if strings.Contains(listResult.Output, "hunter2") {
		t.Fatalf("config list leaked secret proxy password: %s", listResult.Output)
	}
	if !strings.Contains(listResult.Output, "YT_DLU_CONCURRENCY") {
		t.Fatalf("config list missing YT_DLU_CONCURRENCY: %s", listResult.Output)
	}
}

func TestDoctorJSON(t *testing.T) {
	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))

	result := lifecycletest.Run(t, program, "doctor", "--json")
	if result.Code != 0 {
		t.Fatalf("doctor exit=%d stderr=%s output=%s", result.Code, result.Errors, result.Output)
	}
	var checks []doctorCheck
	if err := json.Unmarshal([]byte(result.Output), &checks); err != nil {
		t.Fatalf("doctor json invalid: %v\noutput=%s", err, result.Output)
	}
	if len(checks) < 5 {
		t.Fatalf("expected at least 5 doctor checks, got %d", len(checks))
	}
}

func TestInfoFormatsStreamAndBareURL(t *testing.T) {
	payload := bytes.Repeat([]byte("media-bytes-0123"), 512)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/clip.mp4":
			writer.Header().Set("Content-Type", "video/mp4")
			writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = writer.Write(payload)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	clipURL := server.URL + "/clip.mp4"

	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))

	// info --json
	infoResult := lifecycletest.Run(t, program, "info", "--json", clipURL)
	if infoResult.Code != 0 {
		t.Fatalf("info --json exit=%d stderr=%s", infoResult.Code, infoResult.Errors)
	}
	if !strings.Contains(infoResult.Output, `"schema_version": 1`) {
		t.Fatalf("info --json missing schema_version: %s", infoResult.Output)
	}

	// info --jsonl from stdin
	jsonlResult := lifecycletest.RunWithInput(t, program, "# comment\n\n"+clipURL+"\n", "info", "--jsonl", "-")
	if jsonlResult.Code != 0 {
		t.Fatalf("info --jsonl exit=%d stderr=%s", jsonlResult.Code, jsonlResult.Errors)
	}
	lines := strings.Split(strings.TrimSpace(jsonlResult.Output), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 NDJSON line, got %d: %q", len(lines), jsonlResult.Output)
	}

	// formats
	formatsResult := lifecycletest.Run(t, program, "formats", clipURL)
	if formatsResult.Code != 0 {
		t.Fatalf("formats exit=%d stderr=%s", formatsResult.Code, formatsResult.Errors)
	}
	if !strings.Contains(formatsResult.Output, "CONTAINER") {
		t.Fatalf("formats missing table header: %s", formatsResult.Output)
	}

	// stream writes exact raw bytes to stdout
	var streamOut, streamErr bytes.Buffer
	code := program.Main([]string{"stream", clipURL}, strings.NewReader(""), &streamOut, &streamErr)
	if code != 0 {
		t.Fatalf("stream exit=%d stderr=%s", code, streamErr.String())
	}
	if !bytes.Equal(streamOut.Bytes(), payload) {
		t.Fatalf("stream bytes mismatch: got %d bytes, want %d bytes", streamOut.Len(), len(payload))
	}

	// get -o - matches stream behavior
	var pipeOut, pipeErr bytes.Buffer
	pipeCode := program.Main([]string{"get", "-o", "-", clipURL}, strings.NewReader(""), &pipeOut, &pipeErr)
	if pipeCode != 0 {
		t.Fatalf("get -o - exit=%d stderr=%s", pipeCode, pipeErr.String())
	}
	if !bytes.Equal(pipeOut.Bytes(), payload) {
		t.Fatalf("get -o - bytes mismatch: got %d bytes, want %d bytes", pipeOut.Len(), len(payload))
	}

	// bare URL routes to get and saves file
	outputDir := t.TempDir()
	var getOut, getErr bytes.Buffer
	getCode := program.Main([]string{clipURL, "--directory", outputDir, "--print-path"}, strings.NewReader(""), &getOut, &getErr)
	if getCode != 0 {
		t.Fatalf("bare URL get exit=%d stderr=%s", getCode, getErr.String())
	}
	savedPath := strings.TrimSpace(getOut.String())
	if savedPath == "" || filepath.Dir(savedPath) != outputDir {
		t.Fatalf("unexpected saved path %q (dir %q)", savedPath, outputDir)
	}
	savedBytes, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if !bytes.Equal(savedBytes, payload) {
		t.Fatalf("saved bytes mismatch: got %d, want %d", len(savedBytes), len(payload))
	}

	// unknown non-URL bare argument exits 2
	badResult := lifecycletest.Run(t, program, "not-a-url")
	if badResult.Code != ExitUsage {
		t.Fatalf("unknown bare arg exit=%d, want %d", badResult.Code, ExitUsage)
	}
}

type brokenPipeWriter struct{}

func (brokenPipeWriter) Write(_ []byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func TestStreamBrokenPipeExitsZero(t *testing.T) {
	payload := bytes.Repeat([]byte("z"), 16<<10)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		_, _ = writer.Write(payload)
	}))
	defer server.Close()

	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))
	var errorOutput bytes.Buffer
	code := program.Main([]string{"stream", server.URL + "/clip.mp4"}, strings.NewReader(""), brokenPipeWriter{}, &errorOutput)
	if code != ExitSuccess {
		t.Fatalf("broken pipe exit=%d, want %d (stderr=%s)", code, ExitSuccess, errorOutput.String())
	}
	if errorOutput.Len() != 0 {
		t.Fatalf("expected silent stderr on broken pipe, got %q", errorOutput.String())
	}

	// Verify Stop permanently blocks trailing progress writes on TTY renderers.
	var progressOut bytes.Buffer
	renderer := newProgressRenderer(&progressOut, terminalStyle{isTTY: true, color: false, unicode: false}, false, false)
	renderer.Observe(media.Event{Kind: media.EventProgress, Progress: media.Progress{Percent: 25, BytesDownloaded: 100, BytesTotal: 400}})
	beforeStop := progressOut.Len()
	if beforeStop == 0 {
		t.Fatal("expected progress output before Stop")
	}
	renderer.Stop()
	renderer.Observe(media.Event{Kind: media.EventProgress, Progress: media.Progress{Percent: 100, BytesDownloaded: 400, BytesTotal: 400}})
	if progressOut.Len() != beforeStop {
		t.Fatalf("expected no trailing progress output after Stop, got %d extra bytes", progressOut.Len()-beforeStop)
	}
}

func TestIsBrokenPipeErrno109And232(t *testing.T) {
	if !IsBrokenPipeError(io.ErrClosedPipe) {
		t.Fatal("expected io.ErrClosedPipe to match")
	}
	if !IsBrokenPipeError(fmt.Errorf("wrapped: %w", syscall.EPIPE)) {
		t.Fatal("expected wrapped syscall.EPIPE to match")
	}
	if isPlatformBrokenPipeError(syscall.Errno(109)) {
		if !IsBrokenPipeError(fmt.Errorf("write stdout: %w", syscall.Errno(109))) {
			t.Fatal("expected wrapped ERROR_BROKEN_PIPE (109) to match")
		}
		if !IsBrokenPipeError(fmt.Errorf("write stdout: %w", syscall.Errno(232))) {
			t.Fatal("expected wrapped ERROR_NO_DATA (232) to match")
		}
	}
}

func TestTerminalHelpersAndErrorFormatting(t *testing.T) {
	noColorEnv := func(key string) string {
		if key == "NO_COLOR" {
			return "1"
		}
		return ""
	}
	var buffer bytes.Buffer
	if style := detectTerminalStyle(&buffer, "auto", noColorEnv); style.color {
		t.Fatal("expected color disabled with NO_COLOR and non-TTY buffer")
	}
	if style := detectTerminalStyle(&buffer, "always", noColorEnv); !style.color {
		t.Fatal("expected color enabled with --color=always")
	}
	if got := formatBytesIEC(1536); got != "1.5 KiB" {
		t.Fatalf("formatBytesIEC(1536) = %q", got)
	}
	if got := formatDurationShort(65 * time.Second); got != "01:05" {
		t.Fatalf("formatDurationShort(65s) = %q", got)
	}
	if got := formatDurationShort(3665 * time.Second); got != "01:01:05" {
		t.Fatalf("formatDurationShort(3665s) = %q", got)
	}

	var textErr bytes.Buffer
	mediaErr := &media.Error{
		Kind:       media.ErrRateLimited,
		Extractor:  "youtube",
		HTTPStatus: 429,
		Message:    "Too many requests",
		Hint:       "Wait and retry",
	}
	writeStructuredError(&textErr, mediaErr, false)
	if !strings.Contains(textErr.String(), "HTTP 429") || !strings.Contains(textErr.String(), "Wait and retry") {
		t.Fatalf("unexpected formatted error: %q", textErr.String())
	}

	var jsonErr bytes.Buffer
	writeStructuredError(&jsonErr, mediaErr, true)
	if !strings.Contains(jsonErr.String(), `"exit_code":5`) {
		t.Fatalf("unexpected json error: %q", jsonErr.String())
	}
}

func TestArchiveSidecarAndContainerValidation(t *testing.T) {
	payload := bytes.Repeat([]byte("m2-bytes-"), 256)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/sample.mp4":
			writer.Header().Set("Content-Type", "video/mp4")
			writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = writer.Write(payload)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	clipURL := server.URL + "/sample.mp4"

	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))
	outputDir := t.TempDir()
	archivePath := filepath.Join(t.TempDir(), "archive.txt")

	// Invalid container fails closed with exit code 2.
	badContainer := lifecycletest.Run(t, program, "get", "--container", "avi", "--directory", outputDir, clipURL)
	if badContainer.Code != ExitUsage {
		t.Fatalf("invalid container exit=%d, want %d (stderr=%s)", badContainer.Code, ExitUsage, badContainer.Errors)
	}

	// Invalid subtitle format fails closed with exit code 2.
	badSub := lifecycletest.Run(t, program, "get", "--subtitles", "en", "--subtitle-format", "ass", "--directory", outputDir, clipURL)
	if badSub.Code != ExitUsage {
		t.Fatalf("invalid subtitle format exit=%d, want %d (stderr=%s)", badSub.Code, ExitUsage, badSub.Errors)
	}

	// First download records archive and writes metadata sidecar.
	firstResult := lifecycletest.Run(t, program, "get",
		"--directory", outputDir,
		"--archive", archivePath,
		"--write-info-json",
		"--container", "mkv",
		"--print-path",
		clipURL,
	)
	if firstResult.Code != 0 {
		t.Fatalf("first archived get exit=%d stderr=%s", firstResult.Code, firstResult.Errors)
	}
	archiveContent, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	if len(strings.TrimSpace(string(archiveContent))) == 0 {
		t.Fatal("expected archive file to contain recorded entry")
	}

	savedPath := strings.TrimSpace(firstResult.Output)
	infoSidecar := savedPath + ".info.json"
	if _, statErr := os.Stat(infoSidecar); statErr != nil {
		t.Fatalf("expected metadata sidecar %s to exist: %v", infoSidecar, statErr)
	}

	// Second download with the same archive skips cleanly without conflict.
	secondResult := lifecycletest.Run(t, program, "get",
		"--directory", outputDir,
		"--archive", archivePath,
		clipURL,
	)
	if secondResult.Code != 0 {
		t.Fatalf("second archived get exit=%d stderr=%s", secondResult.Code, secondResult.Errors)
	}
}

func TestProxyPoolFlagsAndValidation(t *testing.T) {
	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))

	poolDir := t.TempDir()
	emptyFile := filepath.Join(poolDir, "empty.txt")
	if err := os.WriteFile(emptyFile, []byte("# only comments\n\n"), 0o600); err != nil {
		t.Fatalf("write empty pool file: %v", err)
	}
	validFile := filepath.Join(poolDir, "proxies.txt")
	if err := os.WriteFile(validFile, []byte("# local test pool\nhttp://127.0.0.1:8080\nsocks5://127.0.0.1:1080\n"), 0o600); err != nil {
		t.Fatalf("write valid pool file: %v", err)
	}

	// Conflicting --proxy and --proxy-pool fails closed with exit code 2.
	conflictResult := lifecycletest.Run(t, program, "info",
		"--proxy", "http://127.0.0.1:8080",
		"--proxy-pool", validFile,
		"https://example.com/clip.mp4",
	)
	if conflictResult.Code != ExitUsage {
		t.Fatalf("proxy conflict exit=%d, want %d (stderr=%s)", conflictResult.Code, ExitUsage, conflictResult.Errors)
	}

	// Empty pool file fails closed with exit code 2.
	emptyResult := lifecycletest.Run(t, program, "info",
		"--proxy-pool", emptyFile,
		"https://example.com/clip.mp4",
	)
	if emptyResult.Code != ExitUsage {
		t.Fatalf("empty pool exit=%d, want %d (stderr=%s)", emptyResult.Code, ExitUsage, emptyResult.Errors)
	}

	// Missing pool file fails closed with exit code 2.
	missingResult := lifecycletest.Run(t, program, "info",
		"--proxy-pool", filepath.Join(poolDir, "missing.txt"),
		"https://example.com/clip.mp4",
	)
	if missingResult.Code != ExitUsage {
		t.Fatalf("missing pool exit=%d, want %d (stderr=%s)", missingResult.Code, ExitUsage, missingResult.Errors)
	}

	// Valid pool file parses comments/dedups and initializes adapter cleanly.
	entries, err := loadProxyPoolFile(validFile)
	if err != nil {
		t.Fatalf("loadProxyPoolFile failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 proxy entries, got %d: %v", len(entries), entries)
	}
	adapter, err := buildProxyPoolAdapter(validFile, 2*time.Minute)
	if err != nil {
		t.Fatalf("buildProxyPoolAdapter failed: %v", err)
	}
	if err := adapter.Close(); err != nil {
		t.Fatalf("adapter.Close failed: %v", err)
	}
}

func TestHeaderAndRateLimitParsing(t *testing.T) {
	headers, err := parseHeaders([]string{"Referer: https://example.com/", "X-Custom: abc:def"})
	if err != nil {
		t.Fatalf("parseHeaders valid failed: %v", err)
	}
	if len(headers) != 2 || headers[1].Name != "X-Custom" || headers[1].Value != "abc:def" {
		t.Fatalf("unexpected headers: %+v", headers)
	}
	for _, invalid := range []string{"missing-colon", ": empty-name", "Name: bad\r\nInject: 1"} {
		if _, parseErr := parseHeaders([]string{invalid}); parseErr == nil {
			t.Fatalf("expected error for invalid header %q", invalid)
		}
	}

	rateCases := []struct {
		raw  string
		want int64
	}{
		{"5M", 5 << 20},
		{"500K", 500 << 10},
		{"2MiB", 2 << 20},
		{"1024", 1024},
		{"1.5MB", 1_500_000},
	}
	for _, testCase := range rateCases {
		got, parseErr := parseRateLimit(testCase.raw)
		if parseErr != nil || got != testCase.want {
			t.Fatalf("parseRateLimit(%q) = (%d, %v), want (%d, nil)", testCase.raw, got, parseErr, testCase.want)
		}
	}
	for _, invalid := range []string{"0", "-5M", "abc", "M"} {
		if _, parseErr := parseRateLimit(invalid); parseErr == nil {
			t.Fatalf("expected error for invalid rate limit %q", invalid)
		}
	}
}

func TestItemSelectionAndCollectionFiltering(t *testing.T) {
	selection, err := parseItemSelection("1-2,4,6-")
	if err != nil {
		t.Fatalf("parseItemSelection failed: %v", err)
	}
	items := []*media.Media{
		{ID: "1"}, {ID: "2"}, {ID: "3"}, {ID: "4"}, {ID: "5"}, {ID: "6"}, {ID: "7"},
	}
	filtered := selectCollectionItems(items, selection, 0, false)
	var ids []string
	for _, item := range filtered {
		ids = append(ids, item.ID)
	}
	if strings.Join(ids, ",") != "1,2,4,6,7" {
		t.Fatalf("filtered ids = %v, want 1,2,4,6,7", ids)
	}

	limited := selectCollectionItems(items, itemSelection{}, 2, true)
	if len(limited) != 2 || limited[0].ID != "7" || limited[1].ID != "6" {
		t.Fatalf("reverse+limit got %+v, want [7 6]", limited)
	}

	for _, invalid := range []string{"0", "5-2", "abc", ","} {
		if _, parseErr := parseItemSelection(invalid); parseErr == nil {
			t.Fatalf("expected error for invalid --items %q", invalid)
		}
	}
}

func TestAudioFormatFlagsDoctorAndLanguage(t *testing.T) {
	lifecycletest.NewSandbox(t, "yt-dlu")
	program := NewProgram(*newTestProgram(nil, nil))

	// Invalid audio format fails closed with exit code 2.
	badAudio := lifecycletest.Run(t, program, "get", "--audio-format", "avi", "https://example.com/clip.mp4")
	if badAudio.Code != ExitUsage {
		t.Fatalf("invalid audio-format exit=%d, want %d (stderr=%s)", badAudio.Code, ExitUsage, badAudio.Errors)
	}

	// Conflicting --yes-playlist and --no-playlist fails closed with exit code 2.
	badPlaylist := lifecycletest.Run(t, program, "info", "--yes-playlist", "--no-playlist", "https://example.com/clip.mp4")
	if badPlaylist.Code != ExitUsage {
		t.Fatalf("playlist conflict exit=%d, want %d (stderr=%s)", badPlaylist.Code, ExitUsage, badPlaylist.Errors)
	}

	// Negative --retries fails closed with exit code 2.
	badRetries := lifecycletest.Run(t, program, "info", "--retries", "-2", "https://example.com/clip.mp4")
	if badRetries.Code != ExitUsage {
		t.Fatalf("negative retries exit=%d, want %d (stderr=%s)", badRetries.Code, ExitUsage, badRetries.Errors)
	}

	// Doctor checks archive file and disk space when archive is configured.
	archivePath := filepath.Join(t.TempDir(), "archive.txt")
	if err := os.WriteFile(archivePath, []byte("generic abc 2026-12-20T00:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	t.Setenv("YT_DLU_ARCHIVE_FILE", archivePath)
	t.Setenv("YT_DLU_LANGUAGE", "ru")

	doctorResult := lifecycletest.Run(t, program, "doctor", "--json")
	if doctorResult.Code != 0 {
		t.Fatalf("doctor exit=%d stderr=%s", doctorResult.Code, doctorResult.Errors)
	}
	var checks []doctorCheck
	if err := json.Unmarshal([]byte(doctorResult.Output), &checks); err != nil {
		t.Fatalf("doctor json invalid: %v", err)
	}
	foundArchive := false
	foundFree := false
	for _, check := range checks {
		if check.Name == "archive" && check.Status == "ok" {
			foundArchive = true
		}
		if check.Name == "directories" && strings.Contains(check.Detail, "free") {
			foundFree = true
		}
	}
	if !foundArchive {
		t.Fatalf("expected ok archive check in doctor output: %+v", checks)
	}
	if !foundFree {
		t.Fatalf("expected free disk space detail in directories check: %+v", checks)
	}

	// Configured Language key applies cleanly during buildClient.
	infoResult := lifecycletest.Run(t, program, "info", "--extract-audio", "--metadata", "--chapters", "https://example.com/not-supported")
	if infoResult.Code == ExitUsage {
		t.Fatalf("expected valid flags to parse past usage validation, got exit=%d stderr=%s", infoResult.Code, infoResult.Errors)
	}
	if text.Current() != text.Russian {
		t.Fatalf("expected language override to switch text.Current() to ru, got %s", text.Current())
	}
}
