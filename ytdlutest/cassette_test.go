package ytdlutest_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/ytdlutest"
)

type stubRoundTripper struct {
	handler func(request *http.Request) (*http.Response, error)
}

func (stub stubRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return stub.handler(request)
}

func TestRecordRedactsAndReplays(t *testing.T) {
	cassettePath := filepath.Join(t.TempDir(), "sample.json")

	base := stubRoundTripper{
		handler: func(request *http.Request) (*http.Response, error) {
			if request.Header.Get("Authorization") != "Bearer top-secret" {
				t.Errorf("caller header was unexpectedly mutated: %q", request.Header.Get("Authorization"))
			}
			body := `{"ok":true}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"Set-Cookie":   []string{"session=supersecret"},
				},
				Body:          io.NopCloser(strings.NewReader(body)),
				ContentLength: int64(len(body)),
			}, nil
		},
	}

	recorder, err := ytdlutest.NewCassette(cassettePath, ytdlutest.Options{
		Mode: ytdlutest.ModeRecord,
		Base: base,
		Name: "redaction-test",
	})
	if err != nil {
		t.Fatalf("NewCassette(record) error: %v", err)
	}

	request, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1/video?id=123&token=secret-token&key=secret-key", nil)
	request.Header.Set("Authorization", "Bearer top-secret")
	request.Header.Set("Cookie", "sid=secret-cookie")
	request.Header.Set("Accept", "application/json")

	response, err := recorder.RoundTrip(request)
	if err != nil {
		t.Fatalf("record RoundTrip() error: %v", err)
	}
	bodyBytes, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(bodyBytes) != `{"ok":true}` {
		t.Fatalf("unexpected body = %q", string(bodyBytes))
	}
	if err := recorder.Save(); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	rawCassette, err := os.ReadFile(cassettePath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	for _, secret := range []string{"top-secret", "secret-cookie", "supersecret", "secret-token", "secret-key"} {
		if bytes.Contains(rawCassette, []byte(secret)) {
			t.Fatalf("cassette leaked secret %q:\n%s", secret, string(rawCassette))
		}
	}

	replayer, err := ytdlutest.NewCassette(cassettePath, ytdlutest.Options{
		Mode: ytdlutest.ModeReplay,
	})
	if err != nil {
		t.Fatalf("NewCassette(replay) error: %v", err)
	}

	replayRequest, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1/video?id=123&token=different-token&key=different-key", nil)
	replayResponse, err := replayer.RoundTrip(replayRequest)
	if err != nil {
		t.Fatalf("replay RoundTrip() error: %v", err)
	}
	replayBody, _ := io.ReadAll(replayResponse.Body)
	_ = replayResponse.Body.Close()
	if string(replayBody) != `{"ok":true}` {
		t.Fatalf("unexpected replay body = %q", string(replayBody))
	}
	replayer.AssertAllUsed(t)

	// Second request fails closed because the interaction was already consumed.
	if _, err := replayer.RoundTrip(replayRequest); !errors.Is(err, ytdlutest.ErrUnmatchedRequest) {
		t.Fatalf("expected ErrUnmatchedRequest, got %v", err)
	}
}

func TestBinaryBodyRoundTrip(t *testing.T) {
	cassettePath := filepath.Join(t.TempDir(), "binary.json")
	payload := []byte{0x00, 0xff, 0x10, 0x80, 0xfe}

	recorder, err := ytdlutest.NewCassette(cassettePath, ytdlutest.Options{
		Mode: ytdlutest.ModeRecord,
		Base: stubRoundTripper{handler: func(request *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
				Body:          io.NopCloser(bytes.NewReader(payload)),
				ContentLength: int64(len(payload)),
			}, nil
		}},
	})
	if err != nil {
		t.Fatalf("NewCassette(record) error: %v", err)
	}

	request, _ := http.NewRequest(http.MethodPost, "https://api.example.com/bin", bytes.NewReader([]byte("hello")))
	if _, err := recorder.RoundTrip(request); err != nil {
		t.Fatalf("RoundTrip() error: %v", err)
	}
	if err := recorder.Save(); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	replayer, err := ytdlutest.NewCassette(cassettePath, ytdlutest.Options{Mode: ytdlutest.ModeReplay})
	if err != nil {
		t.Fatalf("NewCassette(replay) error: %v", err)
	}

	// Mismatched POST body must fail closed.
	wrongRequest, _ := http.NewRequest(http.MethodPost, "https://api.example.com/bin", bytes.NewReader([]byte("wrong")))
	if _, err := replayer.RoundTrip(wrongRequest); !errors.Is(err, ytdlutest.ErrUnmatchedRequest) {
		t.Fatalf("expected ErrUnmatchedRequest for mismatched body, got %v", err)
	}

	goodRequest, _ := http.NewRequest(http.MethodPost, "https://api.example.com/bin", bytes.NewReader([]byte("hello")))
	response, err := replayer.RoundTrip(goodRequest)
	if err != nil {
		t.Fatalf("replay RoundTrip() error: %v", err)
	}
	got, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("binary payload mismatch: got %x, want %x", got, payload)
	}
}

func TestCorruptAndMissingCassetteFailClosed(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	if _, err := ytdlutest.NewCassette(missingPath, ytdlutest.Options{Mode: ytdlutest.ModeReplay}); !errors.Is(err, ytdlutest.ErrCorruptCassette) {
		t.Fatalf("expected ErrCorruptCassette for missing replay file, got %v", err)
	}

	badPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badPath, []byte(`{"schema_version":99,"interactions":[]}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	if _, err := ytdlutest.NewCassette(badPath, ytdlutest.Options{Mode: ytdlutest.ModeReplay}); !errors.Is(err, ytdlutest.ErrCorruptCassette) {
		t.Fatalf("expected ErrCorruptCassette for unsupported schema version, got %v", err)
	}
}
