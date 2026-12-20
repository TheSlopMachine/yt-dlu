package cli

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheSlopMachine/lifecycle"
	"github.com/TheSlopMachine/lifecycle/directories"
	"github.com/TheSlopMachine/lifecycle/release"
	"github.com/TheSlopMachine/lifecycle/text"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

func (runtime *commandRuntime) newDoctorCommand() *cobra.Command {
	var checkNetwork bool
	var requireTools bool
	var jsonOutput bool

	command := &cobra.Command{
		Use:   "doctor",
		Short: text.T("ytdlu.doctor.short"),
		Args:  cobra.NoArgs,
		RunE: lifecycle.Action(func(ctx context.Context, current *lifecycle.Context, _ []string) error {
			checks, exitCode := runtime.runDoctor(ctx, current, checkNetwork, requireTools)
			if jsonOutput {
				if err := writeJSON(current.Output, checks); err != nil {
					return err
				}
			} else {
				writer := tabwriter.NewWriter(current.Output, 0, 2, 2, ' ', 0)
				for _, check := range checks {
					fmt.Fprintf(writer, "  %s\t%s\t%s\n", check.Status, check.Name, check.Detail)
					if check.Hint != "" && check.Status != "ok" {
						fmt.Fprintf(writer, "  \t\thint: %s\n", check.Hint)
					}
				}
				if err := writer.Flush(); err != nil {
					return err
				}
			}
			if exitCode != ExitSuccess {
				return silentExitError(exitCode)
			}
			return nil
		}),
	}
	command.Flags().BoolVar(&checkNetwork, "network", false, text.T("ytdlu.flag.network"))
	command.Flags().BoolVar(&requireTools, "require-tools", false, text.T("ytdlu.flag.require_tools"))
	command.Flags().BoolVar(&jsonOutput, "json", false, text.T("ytdlu.flag.json"))
	return command
}

func (runtime *commandRuntime) runDoctor(ctx context.Context, current *lifecycle.Context, checkNetwork, requireTools bool) ([]doctorCheck, int) {
	var checks []doctorCheck
	exitCode := ExitSuccess
	values := current.Values()

	// Binary and installation check.
	checks = append(checks, doctorCheck{
		Name:   "binary",
		Status: "ok",
		Detail: fmt.Sprintf("yt-dlu %s (%s)", current.Build.Version, string(current.Installation.Kind)),
	})

	// Configuration check.
	configPath := current.Configuration.Path
	if configPath == "" {
		configPath = "(default)"
	}
	configDetail := fmt.Sprintf("%s (version %d)", configPath, current.Configuration.Latest())
	configStatus := "ok"
	configHint := ""
	if !current.Configuration.Exists {
		configDetail = fmt.Sprintf("%s (not created; using defaults)", configPath)
		configHint = "Run `yt-dlu config init` to create a configuration file"
	} else if current.Configuration.Report.Changed() && !current.Configuration.Persisted {
		configStatus = "warn"
		configDetail = fmt.Sprintf("%s (version %d -> %d in memory)", configPath, current.Configuration.Report.From, current.Configuration.Report.To)
		configHint = "Run `yt-dlu config migrate` to persist migrations"
	}
	checks = append(checks, doctorCheck{
		Name:   "config",
		Status: configStatus,
		Detail: configDetail,
		Hint:   configHint,
	})

	// External media tools check.
	missingTool := false
	ffmpegCheck := probeExecutable("ffmpeg", runtime.settings.FFmpegPath.From(values), requireTools)
	if ffmpegCheck.Status == "fail" {
		missingTool = true
	}
	checks = append(checks, ffmpegCheck)

	ffprobeCheck := probeExecutable("ffprobe", runtime.settings.FFprobePath.From(values), requireTools)
	if ffprobeCheck.Status == "fail" {
		missingTool = true
	}
	checks = append(checks, ffprobeCheck)
	if missingTool {
		exitCode = MergeBatchExitCode(exitCode, ExitExternalTool)
	}

	// JavaScript runtime check.
	checks = append(checks, probeJSRuntime(runtime.settings.JSRuntime.From(values)))

	// Directories and free disk space check.
	layout := current.Layout()
	var dirProblems []string
	var probeSpacePath string
	for _, base := range []directories.Base{directories.Configuration, directories.Cache, directories.State} {
		dirPath, err := layout.Directory(base)
		if err != nil {
			dirProblems = append(dirProblems, fmt.Sprintf("%s: %v", base, err))
			continue
		}
		if base == directories.Cache {
			if configuredCache := runtime.settings.CacheDir.From(values); configuredCache != "" {
				dirPath = configuredCache
			}
		}
		if err := probeDirectoryWritable(dirPath); err != nil {
			dirProblems = append(dirProblems, fmt.Sprintf("%s: %v", dirPath, err))
			continue
		}
		if probeSpacePath == "" {
			probeSpacePath = nearestExistingDirectory(dirPath)
		}
	}
	if len(dirProblems) > 0 {
		checks = append(checks, doctorCheck{
			Name:   "directories",
			Status: "fail",
			Detail: strings.Join(dirProblems, "; "),
			Hint:   "Check filesystem permissions and XDG environment variables",
		})
		exitCode = MergeBatchExitCode(exitCode, ExitGeneral)
	} else {
		detail := "configuration, cache, state writable"
		status := "ok"
		hint := ""
		if probeSpacePath != "" {
			if freeBytes, diskErr := freeDiskBytes(probeSpacePath); diskErr == nil {
				detail = fmt.Sprintf("configuration, cache, state writable (%s free)", formatBytesIEC(int64(freeBytes)))
				if freeBytes < 1<<30 {
					status = "warn"
					hint = "Free disk space is below 1 GiB"
				}
			}
		}
		checks = append(checks, doctorCheck{
			Name:   "directories",
			Status: status,
			Detail: detail,
			Hint:   hint,
		})
	}

	// Download archive check.
	if archivePath := runtime.settings.ArchiveFile.From(values); archivePath != "" {
		if expanded, expandErr := directories.ExpandPath(archivePath); expandErr == nil {
			archivePath = expanded
		}
		checks = append(checks, probeArchivePath(archivePath))
	}

	// Proxy check (plus TCP handshake when --network is set).
	proxyValue := runtime.settings.ProxyURL.From(values)
	if proxyValue == "" {
		checks = append(checks, doctorCheck{
			Name:   "proxy",
			Status: "ok",
			Detail: "direct connection (YT_DLU_PROXY_URL unset)",
		})
	} else if parsed, err := url.Parse(proxyValue); err != nil || parsed.Scheme == "" || parsed.Host == "" {
		checks = append(checks, doctorCheck{
			Name:   "proxy",
			Status: "fail",
			Detail: "invalid YT_DLU_PROXY_URL",
			Hint:   "Use http://, https://, socks5://, or socks5h:// URL syntax",
		})
		exitCode = MergeBatchExitCode(exitCode, ExitGeneral)
	} else if checkNetwork {
		address := proxyDialAddress(parsed)
		connection, dialErr := net.DialTimeout("tcp", address, 5*time.Second)
		if dialErr != nil {
			checks = append(checks, doctorCheck{
				Name:   "proxy",
				Status: "warn",
				Detail: fmt.Sprintf("unreachable (%s://%s): %v", parsed.Scheme, parsed.Host, dialErr),
				Hint:   "Verify proxy host, port, and network connectivity",
			})
		} else {
			_ = connection.Close()
			checks = append(checks, doctorCheck{
				Name:   "proxy",
				Status: "ok",
				Detail: fmt.Sprintf("reachable (%s://%s)", parsed.Scheme, parsed.Host),
			})
		}
	} else {
		checks = append(checks, doctorCheck{
			Name:   "proxy",
			Status: "ok",
			Detail: fmt.Sprintf("configured (%s://%s)", parsed.Scheme, parsed.Host),
		})
	}

	// Optional outbound release check.
	if checkNetwork && !runtime.settings.NoUpdateCheck.From(values) {
		client := release.Client{
			Repository: "TheSlopMachine/yt-dlu",
			UserAgent:  "yt-dlu/" + current.Build.Version,
		}
		latest, err := client.Latest(ctx)
		if err != nil {
			checks = append(checks, doctorCheck{
				Name:   "update",
				Status: "warn",
				Detail: fmt.Sprintf("release check unavailable: %v", err),
				Hint:   "Verify network access or set YT_DLU_NO_UPDATE_CHECK=true",
			})
		} else {
			checks = append(checks, doctorCheck{
				Name:   "update",
				Status: "ok",
				Detail: fmt.Sprintf("latest release %s (current %s)", latest.Tag, current.Build.Version),
			})
		}
	}

	return checks, exitCode
}

func probeExecutable(name, configuredPath string, required bool) doctorCheck {
	target := name
	if configuredPath != "" {
		target = configuredPath
	}
	found, err := exec.LookPath(target)
	if err != nil {
		status := "warn"
		if required {
			status = "fail"
		}
		return doctorCheck{
			Name:   name,
			Status: status,
			Detail: "not found",
			Hint:   fmt.Sprintf("Install %s or set YT_DLU_%s_PATH", name, strings.ToUpper(name)),
		}
	}
	return doctorCheck{
		Name:   name,
		Status: "ok",
		Detail: found,
	}
}

func probeJSRuntime(preference string) doctorCheck {
	candidates := []string{"deno", "node", "quickjs", "bun"}
	if preference == "none" {
		return doctorCheck{
			Name:   "js runtime",
			Status: "ok",
			Detail: "disabled (YT_DLU_JS_RUNTIME=none)",
		}
	}
	if preference != "" && preference != "auto" && preference != "embedded" {
		candidates = []string{preference}
	}
	for _, candidate := range candidates {
		if found, err := exec.LookPath(candidate); err == nil {
			return doctorCheck{
				Name:   "js runtime",
				Status: "ok",
				Detail: fmt.Sprintf("%s (%s)", candidate, found),
			}
		}
	}
	return doctorCheck{
		Name:   "js runtime",
		Status: "warn",
		Detail: "none found (deno, node, quickjs, bun)",
		Hint:   "Install deno or node for sites that require JavaScript challenges",
	}
}

func nearestExistingDirectory(path string) string {
	candidate := filepath.Clean(path)
	for {
		info, err := os.Stat(candidate)
		if err == nil && info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return ""
		}
		candidate = parent
	}
}

func probeDirectoryWritable(dirPath string) error {
	if info, err := os.Stat(dirPath); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("not a directory")
		}
		return probeWriteTempFile(dirPath)
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := nearestExistingDirectory(dirPath)
	if parent == "" {
		return fmt.Errorf("no writable parent directory found")
	}
	return probeWriteTempFile(parent)
}

func probeWriteTempFile(dirPath string) error {
	file, err := os.CreateTemp(dirPath, ".yt-dlu-doctor-*")
	if err != nil {
		return fmt.Errorf("not writable: %w", err)
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	return nil
}

func probeArchivePath(archivePath string) doctorCheck {
	info, err := os.Stat(archivePath)
	if err != nil {
		if os.IsNotExist(err) {
			if dirErr := probeDirectoryWritable(filepath.Dir(archivePath)); dirErr != nil {
				return doctorCheck{
					Name:   "archive",
					Status: "warn",
					Detail: fmt.Sprintf("%s (parent not writable: %v)", archivePath, dirErr),
					Hint:   "Choose a writable path for YT_DLU_ARCHIVE_FILE",
				}
			}
			return doctorCheck{
				Name:   "archive",
				Status: "ok",
				Detail: fmt.Sprintf("%s (will be created on first download)", archivePath),
			}
		}
		return doctorCheck{
			Name:   "archive",
			Status: "warn",
			Detail: fmt.Sprintf("%s (%v)", archivePath, err),
		}
	}
	if info.IsDir() {
		return doctorCheck{
			Name:   "archive",
			Status: "fail",
			Detail: fmt.Sprintf("%s is a directory", archivePath),
			Hint:   "Set YT_DLU_ARCHIVE_FILE to a file path",
		}
	}
	file, openErr := os.OpenFile(archivePath, os.O_RDWR, 0)
	if openErr != nil {
		return doctorCheck{
			Name:   "archive",
			Status: "warn",
			Detail: fmt.Sprintf("%s (not writable: %v)", archivePath, openErr),
			Hint:   "Check permissions on the archive file",
		}
	}
	_ = file.Close()
	return doctorCheck{
		Name:   "archive",
		Status: "ok",
		Detail: fmt.Sprintf("%s (%s)", archivePath, formatBytesIEC(info.Size())),
	}
}

func proxyDialAddress(parsed *url.URL) string {
	if parsed.Port() != "" {
		return parsed.Host
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return net.JoinHostPort(parsed.Hostname(), "443")
	case "socks5", "socks5h":
		return net.JoinHostPort(parsed.Hostname(), "1080")
	default:
		return net.JoinHostPort(parsed.Hostname(), "80")
	}
}
