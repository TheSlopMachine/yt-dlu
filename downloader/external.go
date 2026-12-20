package downloader

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// ExternalDownloader delegates streaming protocols without a native Go reader
// (such as RTMP/RTMPS/RTMPE) to an external binary like ffmpeg using strict argument slices.
type ExternalDownloader struct {
	executable     string
	protocols      []media.Protocol
	buildArguments func(format media.Format) []string
}

// NewExternalFFmpegDownloader creates an external downloader delegating RTMP/RTMPS/RTMPE to ffmpeg.
func NewExternalFFmpegDownloader(ffmpegPath string) *ExternalDownloader {
	executable := ffmpegPath
	if executable == "" {
		executable = "ffmpeg"
	}
	return &ExternalDownloader{
		executable: executable,
		protocols: []media.Protocol{
			media.ProtocolRTMP,
			media.ProtocolRTMPS,
			media.ProtocolRTMPE,
		},
		buildArguments: func(format media.Format) []string {
			return []string{
				"-hide_banner",
				"-loglevel", "error",
				"-nostdin",
				"-i", format.URL,
				"-c", "copy",
				"-f", "mpegts",
				"pipe:1",
			}
		},
	}
}

// Name returns the downloader identifier.
func (downloader *ExternalDownloader) Name() string { return "external:" + downloader.executable }

// Protocols returns the delegated canonical protocols.
func (downloader *ExternalDownloader) Protocols() []media.Protocol {
	return append([]media.Protocol(nil), downloader.protocols...)
}

// Capabilities declares external tool requirement and pipe streaming support.
func (downloader *ExternalDownloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:      true,
		NeedsExternalTool: true,
		SupportsLive:      true,
	}
}

// Open launches the external executable and streams stdout via StreamReader.
func (downloader *ExternalDownloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if request.Format.DRMProtected {
		return nil, media.New(media.ErrDRMProtected, downloader.Name(), request.Format.URL, "format is DRM-protected and cannot be downloaded")
	}
	if request.Format.URL == "" {
		return nil, media.New(media.ErrInvalidInput, downloader.Name(), "", "stream URL is empty")
	}
	if err := downloader.validateScheme(request.Format.URL); err != nil {
		return nil, err
	}
	binaryPath, err := exec.LookPath(downloader.executable)
	if err != nil {
		failure := media.Wrap(media.ErrExternalTool, downloader.Name(), request.Format.URL, "required external downloader binary not found: "+downloader.executable, err)
		failure.Hint = "Install ffmpeg or configure its path, then verify with 'yt-dlu doctor'."
		return nil, failure
	}

	arguments := downloader.buildArguments(request.Format)
	cmdCtx, cancel := context.WithCancel(ctx)
	command := exec.CommandContext(cmdCtx, binaryPath, arguments...)
	configureExternalProcessGroup(command)
	var stderr bytes.Buffer
	command.Stderr = &limitedWriter{buffer: &stderr, limit: 16 << 10}

	stdout, err := command.StdoutPipe()
	if err != nil {
		cancel()
		return nil, media.Wrap(media.ErrExternalTool, downloader.Name(), request.Format.URL, "failed opening stdout pipe", err)
	}
	if err := command.Start(); err != nil {
		cancel()
		return nil, media.Wrap(media.ErrExternalTool, downloader.Name(), request.Format.URL, "failed starting external downloader", err)
	}

	return &externalStreamReader{
		stdout:    stdout,
		command:   command,
		cancel:    cancel,
		stderr:    &stderr,
		request:   request.normalized(),
		startedAt: time.Now(),
		metadata: StreamMetadata{
			Protocol:   media.NormalizeProtocol(string(request.Format.Protocol)),
			Container:  media.ContainerMPEGTS,
			TotalBytes: -1,
			IsLive:     true,
		},
	}, nil
}

type externalStreamReader struct {
	stdout     io.ReadCloser
	command    *exec.Cmd
	cancel     context.CancelFunc
	stderr     *bytes.Buffer
	request    Request
	metadata   StreamMetadata
	startedAt  time.Time
	downloaded atomic.Int64
	closeOnce  sync.Once
	waitErr    error
}

func (reader *externalStreamReader) Metadata() StreamMetadata { return reader.metadata }
func (reader *externalStreamReader) CanSeek() bool            { return false }

func (reader *externalStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "external", reader.request.Format.URL, "external stream does not support seeking")
}

func (reader *externalStreamReader) Progress() media.Progress {
	return buildProgress(reader.downloaded.Load(), -1, time.Since(reader.startedAt).Seconds(), 1)
}

func (reader *externalStreamReader) Read(target []byte) (int, error) {
	count, err := reader.stdout.Read(target)
	if count > 0 {
		reader.downloaded.Add(int64(count))
		reader.request.emit(media.EventProgress, "", reader.Progress(), nil)
	}
	if errors.Is(err, io.EOF) {
		if waitErr := reader.wait(); waitErr != nil {
			return count, waitErr
		}
	}
	return count, err
}

func (reader *externalStreamReader) wait() error {
	reader.closeOnce.Do(func() {
		_ = reader.stdout.Close()
		err := reader.command.Wait()
		reader.cancel()
		if err != nil {
			tail := strings.TrimSpace(reader.stderr.String())
			message := "external downloader exited with error"
			if tail != "" {
				message += ": " + tail
			}
			reader.waitErr = media.Wrap(media.ErrExternalTool, "external", reader.request.Format.URL, message, err)
		}
	})
	return reader.waitErr
}

func (reader *externalStreamReader) Close() error {
	reader.cancel()
	return reader.wait()
}

type limitedWriter struct {
	buffer *bytes.Buffer
	limit  int
}

func (writer *limitedWriter) Write(input []byte) (int, error) {
	remaining := writer.limit - writer.buffer.Len()
	if remaining <= 0 {
		return len(input), nil
	}
	if len(input) > remaining {
		_, _ = writer.buffer.Write(input[:remaining])
		return len(input), nil
	}
	return writer.buffer.Write(input)
}

func (downloader *ExternalDownloader) validateScheme(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" {
		return media.New(media.ErrInvalidInput, downloader.Name(), rawURL, "invalid external stream URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	for _, allowed := range downloader.protocols {
		if scheme == string(allowed) {
			return nil
		}
	}
	return media.New(media.ErrInvalidInput, downloader.Name(), rawURL, "URL scheme is not allowed for external downloader: "+scheme)
}
