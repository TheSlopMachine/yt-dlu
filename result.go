package ytdlu

import (
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// Result summarizes a completed Client.Download call.
type Result struct {
	Media        *media.Media
	Plan         media.StreamPlan
	PrimaryPath  string
	Artifacts    []string
	BytesWritten int64
	Resumed      bool
	Restarted    bool
	Skipped      bool
	Duration     time.Duration
}
