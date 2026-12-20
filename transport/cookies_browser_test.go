package transport

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestBrowserFamilyAndCandidates(test *testing.T) {
	if family, err := BrowserFamily("brave"); err != nil || family != "chromium" {
		test.Fatalf("expected chromium for brave, got %q err=%v", family, err)
	}
	if family, err := BrowserFamily("Firefox"); err != nil || family != "firefox" {
		test.Fatalf("expected firefox, got %q err=%v", family, err)
	}
	if family, err := BrowserFamily("safari"); err != nil || family != "safari" {
		test.Fatalf("expected safari, got %q err=%v", family, err)
	}
	if _, err := BrowserFamily("netscape"); !errors.Is(err, media.ErrUnsupported) {
		test.Fatalf("expected ErrUnsupported for unknown browser, got %v", err)
	}

	windowsChrome := browserCookieCandidates("windows", `C:\Users\alice`, "chrome", "Profile 1")
	if len(windowsChrome) == 0 || !strings.Contains(windowsChrome[0], "Profile 1") {
		test.Fatalf("unexpected Windows Chrome candidates: %v", windowsChrome)
	}
	linuxChrome := browserCookieCandidates("linux", "/home/alice", "chrome", "Default")
	if len(linuxChrome) == 0 || !strings.Contains(linuxChrome[0], "google-chrome") {
		test.Fatalf("unexpected Linux Chrome candidates: %v", linuxChrome)
	}
	macSafari := browserCookieCandidates("darwin", "/Users/alice", "safari", "")
	if len(macSafari) == 0 || !strings.Contains(macSafari[0], "Cookies.binarycookies") {
		test.Fatalf("unexpected macOS Safari candidates: %v", macSafari)
	}
}

func TestCopyStoreReadOnlyWithSidecarsAndUnavailableError(test *testing.T) {
	sourceDir := test.TempDir()
	dbPath := filepath.Join(sourceDir, "Cookies")
	if err := os.WriteFile(dbPath, []byte("sqlite-db"), 0o600); err != nil {
		test.Fatalf("write db failed: %v", err)
	}
	if err := os.WriteFile(dbPath+"-wal", []byte("wal-data"), 0o600); err != nil {
		test.Fatalf("write wal failed: %v", err)
	}

	store := BrowserStore{Browser: "chrome", Family: "chromium", Path: dbPath, Encrypted: true}
	copiedPath, cleanup, err := CopyStoreReadOnly(store)
	if err != nil {
		test.Fatalf("CopyStoreReadOnly failed: %v", err)
	}
	copiedDB, err := os.ReadFile(copiedPath)
	if err != nil || string(copiedDB) != "sqlite-db" {
		test.Fatalf("copied DB mismatch: %q err=%v", string(copiedDB), err)
	}
	copiedWAL, err := os.ReadFile(copiedPath + "-wal")
	if err != nil || string(copiedWAL) != "wal-data" {
		test.Fatalf("copied WAL mismatch: %q err=%v", string(copiedWAL), err)
	}
	cleanup()
	if _, err := os.Stat(copiedPath); !os.IsNotExist(err) {
		test.Fatalf("cleanup must remove temporary cookie copy")
	}

	unavailable := UnavailableBrowserCookieError(store)
	if !errors.Is(unavailable, media.ErrAuthRequired) {
		test.Fatalf("expected ErrAuthRequired for unavailable decryption, got %v", unavailable)
	}
	var mediaError *media.Error
	if !errors.As(unavailable, &mediaError) || !strings.Contains(mediaError.Hint, "cookies.txt") {
		test.Fatalf("expected actionable cookies.txt hint, got %+v", mediaError)
	}
}
