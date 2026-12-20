// Package cli implements the yt-dlu command-line interface on top of lifecycle
// and cobra. No other package in yt-dlu imports cobra or lifecycle.
package cli

import (
	"context"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TheSlopMachine/lifecycle"
	"github.com/TheSlopMachine/lifecycle/process"
	ytdlu "github.com/TheSlopMachine/yt-dlu"
)

// BuildInfo carries the -ldflags build stamp passed from cmd/yt-dlu/main.go.
type BuildInfo struct {
	Version string
	Commit  string
	Time    string
}

// ClientFactory builds a *ytdlu.Client for command execution.
type ClientFactory func(options ...ytdlu.Option) (*ytdlu.Client, error)

// Options customizes Program construction without global mutable state.
type Options struct {
	Build         BuildInfo
	ClientFactory ClientFactory
	LookupEnv     func(string) string
}

// Run executes the yt-dlu CLI process and exits with its deterministic code.
func Run(build BuildInfo) {
	application := NewProgram(Options{Build: build})
	application.Execute()
}

// NewProgram wires the lifecycle command tree using separate handle calls
// (Configure, Update, Root, and Command each return their own handle type).
func NewProgram(options Options) *lifecycle.Program {
	if options.ClientFactory == nil {
		options.ClientFactory = ytdlu.New
	}
	if options.LookupEnv == nil {
		options.LookupEnv = os.Getenv
	}

	settings := NewSettings()
	runtime := &commandRuntime{
		settings:      settings,
		clientFactory: options.ClientFactory,
		lookupEnv:     options.LookupEnv,
	}

	application := lifecycle.New("yt-dlu").
		Build(lifecycle.Build{
			Version: options.Build.Version,
			Commit:  options.Build.Commit,
			Time:    options.Build.Time,
		}).
		Summary("ytdlu.summary").
		Text(catalog)

	application.Configure(settings.Schema).Migrations(migrations...)
	application.Update("TheSlopMachine/yt-dlu")

	application.Root(func(command *cobra.Command) {
		runtime.configureRoot(command)
	}).Preparation(lifecycle.PrepareFull)

	application.Command(func() *cobra.Command {
		return runtime.newGetCommand()
	}).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)

	application.Command(func() *cobra.Command {
		return runtime.newStreamCommand()
	}).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)

	application.Command(func() *cobra.Command {
		return runtime.newInfoCommand()
	}).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)

	application.Command(func() *cobra.Command {
		return runtime.newFormatsCommand()
	}).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareFull)

	application.Command(func() *cobra.Command {
		return runtime.newSitesCommand()
	}).Group(lifecycle.GroupRun).Preparation(lifecycle.PrepareInstallation)

	application.Command(func() *cobra.Command {
		return runtime.newDoctorCommand()
	}).Group(lifecycle.GroupMaintain).Preparation(lifecycle.PrepareLenient)

	return application
}

type commandRuntime struct {
	settings      *Settings
	clientFactory ClientFactory
	lookupEnv     func(string) string
}

// looksLikeURLOrStdin reports whether an argument should be routed to `get`.
func looksLikeURLOrStdin(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "-" {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func withShutdownSignal(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel, err := process.ShutdownContext(parent, "yt-dlu")
	if err != nil {
		return context.WithCancel(parent)
	}
	return ctx, cancel
}
