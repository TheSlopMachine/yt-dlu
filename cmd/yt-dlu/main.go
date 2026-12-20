// Command yt-dlu is the streaming-first media downloader CLI.
package main

import "github.com/TheSlopMachine/yt-dlu/internal/cli"

var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildTime = "unknown"
)

func main() {
	cli.Run(cli.BuildInfo{
		Version: Version,
		Commit:  GitCommit,
		Time:    BuildTime,
	})
}
