package transport

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// BrowserStore describes a located local browser cookie database.
type BrowserStore struct {
	Browser   string
	Family    string // "chromium", "firefox", "safari"
	Profile   string
	Path      string
	Encrypted bool
}

// BrowserCookieSource reads domain-scoped cookies from a local browser profile.
// Default pure-Go builds do not bundle OS keyring decryption or SQLite drivers;
// callers may plug in an external or opt-in implementation.
type BrowserCookieSource interface {
	Name() string
	Load(ctx context.Context, browser, profile string, domains []string) ([]CookieEntry, error)
}

// SupportedBrowsers lists browser identifiers supported for path discovery.
func SupportedBrowsers() []string {
	return []string{
		"brave",
		"chrome",
		"chromium",
		"edge",
		"firefox",
		"opera",
		"safari",
		"vivaldi",
		"whale",
	}
}

// BrowserFamily classifies browser into "chromium", "firefox", or "safari".
func BrowserFamily(browser string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(browser)) {
	case "brave", "chrome", "chromium", "edge", "opera", "vivaldi", "whale":
		return "chromium", nil
	case "firefox":
		return "firefox", nil
	case "safari":
		return "safari", nil
	default:
		return "", media.New(media.ErrUnsupported, "transport", "", fmt.Sprintf("unsupported browser %q", browser))
	}
}

// LocateBrowserCookieStore returns candidate OS paths for the requested browser cookie database.
// It performs read-only stat checks and never modifies or locks running browsers.
func LocateBrowserCookieStore(browser, profile string) (BrowserStore, error) {
	normalized := strings.ToLower(strings.TrimSpace(browser))
	family, err := BrowserFamily(normalized)
	if err != nil {
		return BrowserStore{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return BrowserStore{}, media.Wrap(media.ErrAuthRequired, "transport", "", "failed locating user home directory", err)
	}

	candidates := browserCookieCandidates(runtime.GOOS, home, normalized, profile)
	for _, candidate := range candidates {
		info, statErr := os.Stat(candidate)
		if statErr == nil && !info.IsDir() {
			return BrowserStore{
				Browser:   normalized,
				Family:    family,
				Profile:   profile,
				Path:      candidate,
				Encrypted: family == "chromium",
			}, nil
		}
	}

	failure := media.New(media.ErrAuthRequired, "transport", "", fmt.Sprintf("no cookie database found for browser %q", normalized))
	failure.Hint = "Specify an explicit profile path or export a Netscape cookies.txt file."
	return BrowserStore{}, failure
}

// CopyStoreReadOnly copies a cookie database (plus -wal and -shm sidecars when present)
// into a private temporary directory so running browsers are never modified or locked.
// Callers must invoke cleanup when finished reading.
func CopyStoreReadOnly(store BrowserStore) (copiedPath string, cleanup func(), err error) {
	if store.Path == "" {
		return "", nil, media.New(media.ErrInvalidInput, "transport", "", "browser cookie store path is empty")
	}
	tempDir, err := os.MkdirTemp("", "yt-dlu-cookies-*")
	if err != nil {
		return "", nil, media.Wrap(media.ErrAuthRequired, "transport", "", "failed creating private temporary directory for cookie copy", err)
	}
	_ = os.Chmod(tempDir, 0o700)
	cleanup = func() {
		_ = os.RemoveAll(tempDir)
	}

	baseName := filepath.Base(store.Path)
	copiedPath = filepath.Join(tempDir, baseName)
	if err := copySingleFile(store.Path, copiedPath); err != nil {
		cleanup()
		failure := media.Wrap(media.ErrAuthRequired, "transport", "", "failed copying browser cookie database read-only", err)
		failure.Hint = "Close the browser or export a Netscape cookies.txt file."
		return "", nil, failure
	}

	for _, suffix := range []string{"-wal", "-shm"} {
		sidecar := store.Path + suffix
		if info, statErr := os.Stat(sidecar); statErr == nil && !info.IsDir() {
			_ = copySingleFile(sidecar, copiedPath+suffix)
		}
	}
	return copiedPath, cleanup, nil
}

// UnavailableBrowserCookieError returns a fail-closed error when pure-Go builds
// lack SQLite/OS keyring decryption for direct browser cookie extraction.
func UnavailableBrowserCookieError(store BrowserStore) error {
	message := fmt.Sprintf("direct %s cookie extraction is not bundled in the pure-Go build", store.Browser)
	if store.Encrypted {
		message = fmt.Sprintf("%s cookie database is encrypted and direct keyring decryption is not bundled", store.Browser)
	}
	failure := media.New(media.ErrAuthRequired, "transport", "", message)
	failure.Hint = "Export cookies to a Netscape cookies.txt file and pass it via --cookies."
	return failure
}

func copySingleFile(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func browserCookieCandidates(goos, home, browser, profile string) []string {
	profileName := profile
	if profileName == "" {
		profileName = "Default"
	}

	switch goos {
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		switch browser {
		case "chrome":
			return []string{
				filepath.Join(localAppData, "Google", "Chrome", "User Data", profileName, "Network", "Cookies"),
				filepath.Join(localAppData, "Google", "Chrome", "User Data", profileName, "Cookies"),
			}
		case "edge":
			return []string{
				filepath.Join(localAppData, "Microsoft", "Edge", "User Data", profileName, "Network", "Cookies"),
				filepath.Join(localAppData, "Microsoft", "Edge", "User Data", profileName, "Cookies"),
			}
		case "brave":
			return []string{
				filepath.Join(localAppData, "BraveSoftware", "Brave-Browser", "User Data", profileName, "Network", "Cookies"),
			}
		case "chromium":
			return []string{
				filepath.Join(localAppData, "Chromium", "User Data", profileName, "Network", "Cookies"),
			}
		case "vivaldi":
			return []string{
				filepath.Join(localAppData, "Vivaldi", "User Data", profileName, "Network", "Cookies"),
			}
		case "opera":
			return []string{
				filepath.Join(appData, "Opera Software", "Opera Stable", "Network", "Cookies"),
				filepath.Join(appData, "Opera Software", "Opera Stable", "Cookies"),
			}
		case "whale":
			return []string{
				filepath.Join(localAppData, "Naver", "Naver Whale", "User Data", profileName, "Network", "Cookies"),
			}
		case "firefox":
			return firefoxCandidates(filepath.Join(appData, "Mozilla", "Firefox", "Profiles"), profile)
		default:
			return nil
		}
	case "darwin":
		support := filepath.Join(home, "Library", "Application Support")
		switch browser {
		case "chrome":
			return []string{filepath.Join(support, "Google", "Chrome", profileName, "Cookies")}
		case "edge":
			return []string{filepath.Join(support, "Microsoft Edge", profileName, "Cookies")}
		case "brave":
			return []string{filepath.Join(support, "BraveSoftware", "Brave-Browser", profileName, "Cookies")}
		case "chromium":
			return []string{filepath.Join(support, "Chromium", profileName, "Cookies")}
		case "vivaldi":
			return []string{filepath.Join(support, "Vivaldi", profileName, "Cookies")}
		case "opera":
			return []string{filepath.Join(support, "com.operasoftware.Opera", "Cookies")}
		case "whale":
			return []string{filepath.Join(support, "Naver", "Whale", profileName, "Cookies")}
		case "safari":
			return []string{
				filepath.Join(home, "Library", "Containers", "com.apple.Safari", "Data", "Library", "Cookies", "Cookies.binarycookies"),
				filepath.Join(home, "Library", "Cookies", "Cookies.binarycookies"),
			}
		case "firefox":
			return firefoxCandidates(filepath.Join(support, "Firefox", "Profiles"), profile)
		default:
			return nil
		}
	default:
		configDir := os.Getenv("XDG_CONFIG_HOME")
		if configDir == "" {
			configDir = filepath.Join(home, ".config")
		}
		switch browser {
		case "chrome":
			return []string{filepath.Join(configDir, "google-chrome", profileName, "Cookies")}
		case "chromium":
			return []string{filepath.Join(configDir, "chromium", profileName, "Cookies")}
		case "brave":
			return []string{filepath.Join(configDir, "BraveSoftware", "Brave-Browser", profileName, "Cookies")}
		case "edge":
			return []string{filepath.Join(configDir, "microsoft-edge", profileName, "Cookies")}
		case "vivaldi":
			return []string{filepath.Join(configDir, "vivaldi", profileName, "Cookies")}
		case "opera":
			return []string{filepath.Join(configDir, "opera", "Cookies")}
		case "whale":
			return []string{filepath.Join(configDir, "naver-whale", profileName, "Cookies")}
		case "firefox":
			return firefoxCandidates(filepath.Join(home, ".mozilla", "firefox"), profile)
		default:
			return nil
		}
	}
}

func firefoxCandidates(profilesDir, profile string) []string {
	if profile != "" {
		return []string{filepath.Join(profilesDir, profile, "cookies.sqlite")}
	}
	entries, err := os.ReadDir(profilesDir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		if entry.IsDir() {
			paths = append(paths, filepath.Join(profilesDir, entry.Name(), "cookies.sqlite"))
		}
	}
	return paths
}
