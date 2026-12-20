// Package ffmpeg provides a safe, shell-free adapter around external ffmpeg and ffprobe binaries.
package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/pipeline"
	"github.com/TheSlopMachine/yt-dlu/template"
)

const stderrRingBytes = 16 << 10 // 16 KiB bounded tail buffer

// Options configures external ffmpeg/ffprobe paths.
type Options struct {
	FFmpegPath  string
	FFprobePath string
}

// Adapter wraps ffmpeg and ffprobe with strict argument slices and process-group cleanup.
type Adapter struct {
	ffmpegPath  string
	ffprobePath string
}

// New creates an Adapter resolving configured paths or falling back to PATH.
func New(options Options) *Adapter {
	return &Adapter{
		ffmpegPath:  options.FFmpegPath,
		ffprobePath: options.FFprobePath,
	}
}

// ResolveFFmpeg returns the path to ffmpeg or a typed ErrExternalTool error.
func (adapter *Adapter) ResolveFFmpeg() (string, error) {
	if adapter.ffmpegPath != "" {
		return adapter.ffmpegPath, nil
	}
	found, err := exec.LookPath("ffmpeg")
	if err != nil {
		failure := media.Wrap(media.ErrExternalTool, "ffmpeg", "", "ffmpeg binary not found in PATH", err)
		failure.Hint = "Install ffmpeg or configure its path, then verify with 'yt-dlu doctor'."
		return "", failure
	}
	return found, nil
}

// ResolveFFprobe returns the path to ffprobe or a typed ErrExternalTool error.
func (adapter *Adapter) ResolveFFprobe() (string, error) {
	if adapter.ffprobePath != "" {
		return adapter.ffprobePath, nil
	}
	found, err := exec.LookPath("ffprobe")
	if err != nil {
		failure := media.Wrap(media.ErrExternalTool, "ffprobe", "", "ffprobe binary not found in PATH", err)
		failure.Hint = "Install ffprobe (usually bundled with ffmpeg) and verify with 'yt-dlu doctor'."
		return "", failure
	}
	return found, nil
}

// Available reports whether ffmpeg can be located.
func (adapter *Adapter) Available() bool {
	_, err := adapter.ResolveFFmpeg()
	return err == nil
}

// PipeMuxFlags returns ffmpeg output format flags for a streamable pipe container.
// Standard non-fragmented MP4 fails fast because its moov atom requires seeking.
func PipeMuxFlags(container media.Container) ([]string, error) {
	switch strings.ToLower(string(container)) {
	case "", "mkv", "matroska":
		return []string{"-f", "matroska"}, nil
	case "mpegts", "ts":
		return []string{"-f", "mpegts"}, nil
	case "fmp4":
		return []string{"-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof"}, nil
	case "webm":
		return []string{"-f", "webm"}, nil
	case "mp4":
		failure := media.New(media.ErrInvalidInput, "ffmpeg", "", "standard mp4 cannot be muxed to an unseekable pipe")
		failure.Hint = "Use container mkv, fmp4, mpegts, or webm for streaming, or write to a file."
		return nil, failure
	default:
		failure := media.New(media.ErrInvalidInput, "ffmpeg", "", fmt.Sprintf("container %q is not supported for pipe muxing", container))
		failure.Hint = "Choose mkv, fmp4, mpegts, or webm."
		return nil, failure
	}
}

// BuildPipeMuxArguments constructs the strict argument slice for pipe muxing.
// Never interpolates values into a shell command string.
func BuildPipeMuxArguments(videoInput, audioInput string, container media.Container) ([]string, error) {
	flags, err := PipeMuxFlags(container)
	if err != nil {
		return nil, err
	}
	arguments := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-i", videoInput,
	}
	if audioInput != "" {
		arguments = append(arguments, "-i", audioInput)
		arguments = append(arguments, "-map", "0:v:0", "-map", "1:a:0")
	}
	arguments = append(arguments, "-c", "copy")
	arguments = append(arguments, flags...)
	arguments = append(arguments, "pipe:1")
	return arguments, nil
}

// BuildFileMuxArguments constructs the strict argument slice for finalized file muxing.
func BuildFileMuxArguments(videoPath, audioPath, outputPath string, container media.Container, faststart bool) ([]string, error) {
	if videoPath == "" || outputPath == "" {
		return nil, media.New(media.ErrInvalidInput, "ffmpeg", "", "file mux requires non-empty video and output paths")
	}
	safeInput := func(path string) string {
		if strings.HasPrefix(path, "-") {
			return "file:" + path
		}
		return path
	}
	arguments := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-y",
		"-i", safeInput(videoPath),
	}
	if audioPath != "" {
		arguments = append(arguments, "-i", safeInput(audioPath))
		arguments = append(arguments, "-map", "0:v:0", "-map", "1:a:0")
	}
	arguments = append(arguments, "-c", "copy")
	if faststart && (container == media.ContainerMP4 || container == media.ContainerM4A) {
		arguments = append(arguments, "-movflags", "+faststart")
	}
	arguments = append(arguments, safeInput(outputPath))
	return arguments, nil
}

// MuxStreams muxes one or two input streams inline through ffmpeg without temp files.
func (adapter *Adapter) MuxStreams(ctx context.Context, video io.ReadCloser, audio io.ReadCloser, container media.Container) (io.ReadCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if video == nil {
		return nil, media.New(media.ErrInvalidInput, "ffmpeg", "", "video stream is nil")
	}
	binaryPath, err := adapter.ResolveFFmpeg()
	if err != nil {
		return nil, err
	}

	cmdCtx, cancel := context.WithCancel(ctx)
	var stopped atomic.Bool

	videoFeed := &cancelableReader{ctx: cmdCtx, stopped: &stopped, reader: video}
	var audioFeed io.ReadCloser
	if audio != nil {
		audioFeed = &cancelableReader{ctx: cmdCtx, stopped: &stopped, reader: audio}
	}

	audioSpec := ""
	var cleanupSecond func()
	var secondWait chan error
	var extraFiles []*os.File

	if audioFeed != nil {
		var setupErr error
		audioSpec, extraFiles, cleanupSecond, secondWait, setupErr = prepareSecondStream(cmdCtx, audioFeed)
		if setupErr != nil {
			cancel()
			_ = video.Close()
			_ = audio.Close()
			return nil, setupErr
		}
	}

	arguments, err := BuildPipeMuxArguments("pipe:0", audioSpec, container)
	if err != nil {
		stopped.Store(true)
		cancel()
		if cleanupSecond != nil {
			cleanupSecond()
		}
		_ = video.Close()
		if audio != nil {
			_ = audio.Close()
		}
		if secondWait != nil {
			<-secondWait
		}
		return nil, err
	}

	command := exec.CommandContext(cmdCtx, binaryPath, arguments...)
	configureProcessGroup(command)
	command.Stdin = videoFeed
	if len(extraFiles) > 0 {
		command.ExtraFiles = extraFiles
	}

	stderrRing := newRingBuffer(stderrRingBytes)
	command.Stderr = stderrRing

	stdoutPipe, err := command.StdoutPipe()
	if err != nil {
		stopped.Store(true)
		cancel()
		if cleanupSecond != nil {
			cleanupSecond()
		}
		_ = video.Close()
		if audio != nil {
			_ = audio.Close()
		}
		if secondWait != nil {
			<-secondWait
		}
		return nil, media.Wrap(media.ErrExternalTool, "ffmpeg", "", "failed creating ffmpeg stdout pipe", err)
	}

	if err := command.Start(); err != nil {
		stopped.Store(true)
		cancel()
		if cleanupSecond != nil {
			cleanupSecond()
		}
		_ = video.Close()
		if audio != nil {
			_ = audio.Close()
		}
		if secondWait != nil {
			<-secondWait
		}
		return nil, media.Wrap(media.ErrExternalTool, "ffmpeg", "", "failed starting ffmpeg", err)
	}
	// Close parent copies of ExtraFiles after Start so ffmpeg gets EOF properly.
	for _, extraFile := range extraFiles {
		_ = extraFile.Close()
	}

	return &processStreamReader{
		stdout:     stdoutPipe,
		command:    command,
		cancel:     cancel,
		stopped:    &stopped,
		stderrRing: stderrRing,
		video:      video,
		audio:      audio,
		cleanup:    cleanupSecond,
		secondWait: secondWait,
	}, nil
}

type processStreamReader struct {
	stdout     io.ReadCloser
	command    *exec.Cmd
	cancel     context.CancelFunc
	stopped    *atomic.Bool
	stderrRing *ringBuffer
	video      io.ReadCloser
	audio      io.ReadCloser
	cleanup    func()
	secondWait chan error

	closeOnce sync.Once
	waitErr   error
}

func (reader *processStreamReader) Read(target []byte) (int, error) {
	if reader.stopped.Load() {
		return 0, io.EOF
	}
	count, err := reader.stdout.Read(target)
	if err != nil {
		if errors.Is(err, io.EOF) {
			if waitErr := reader.shutdown(false); waitErr != nil {
				return count, waitErr
			}
		} else {
			_ = reader.shutdown(true)
		}
	}
	return count, err
}

func (reader *processStreamReader) shutdown(forceCancel bool) error {
	reader.closeOnce.Do(func() {
		reader.stopped.Store(true)
		if forceCancel {
			reader.cancel()
		}
		// Always close upstream feeds and secondary bridge before Wait so
		// os/exec's stdin copy goroutine can never deadlock awaiting upstream EOF.
		if reader.cleanup != nil {
			reader.cleanup()
		}
		_ = reader.video.Close()
		if reader.audio != nil {
			_ = reader.audio.Close()
		}
		_ = reader.stdout.Close()
		err := reader.command.Wait()
		reader.cancel()
		if reader.secondWait != nil {
			<-reader.secondWait
		}
		if err != nil && !forceCancel {
			tail := strings.TrimSpace(reader.stderrRing.String())
			message := "ffmpeg exited with error"
			if tail != "" {
				message = "ffmpeg exited with error: " + tail
			}
			reader.waitErr = media.Wrap(media.ErrExternalTool, "ffmpeg", "", message, err)
		}
	})
	return reader.waitErr
}

func (reader *processStreamReader) Close() error {
	return reader.shutdown(true)
}

// PipeMuxStage adapts Adapter.MuxStreams to pipeline.StreamStage.
type PipeMuxStage struct {
	Adapter   *Adapter
	Container media.Container
}

// Name returns the stage identifier.
func (stage PipeMuxStage) Name() string { return "ffmpeg-pipe-mux" }

// Capabilities declares pipe-capable external muxing.
func (stage PipeMuxStage) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:      true,
		NeedsExternalTool: true,
	}
}

// ExternalTool names the required binary.
func (stage PipeMuxStage) ExternalTool() string { return "ffmpeg" }

// RunStream executes inline pipe muxing across 1 or 2 input streams.
func (stage PipeMuxStage) RunStream(ctx context.Context, inputs []io.ReadCloser, contextInfo pipeline.StageContext) (io.ReadCloser, error) {
	if len(inputs) == 0 || len(inputs) > 2 {
		return nil, media.New(media.ErrInvalidInput, "ffmpeg", "", "pipe mux requires 1 or 2 input streams")
	}
	container := stage.Container
	if container == "" {
		container = contextInfo.TargetContainer
	}
	var audio io.ReadCloser
	if len(inputs) == 2 {
		audio = inputs[1]
	}
	return stage.Adapter.MuxStreams(ctx, inputs[0], audio, container)
}

// FileMuxStage muxes finalized video and audio files atomically with ffmpeg.
type FileMuxStage struct {
	Adapter    *Adapter
	Container  media.Container
	FastStart  bool
	OutputPath string
}

// Name returns the stage identifier.
func (stage FileMuxStage) Name() string { return "ffmpeg-file-mux" }

// Capabilities declares seek-requiring external file muxing.
func (stage FileMuxStage) Capabilities() media.Capabilities {
	return media.Capabilities{
		NeedsSeek:         true,
		NeedsExternalTool: true,
		Idempotent:        true,
	}
}

// ExternalTool names the required binary.
func (stage FileMuxStage) ExternalTool() string { return "ffmpeg" }

// RunFile muxes video and audio artifacts into one atomic output file.
func (stage FileMuxStage) RunFile(ctx context.Context, artifacts []pipeline.Artifact, contextInfo pipeline.StageContext) ([]pipeline.Artifact, error) {
	binaryPath, err := stage.Adapter.ResolveFFmpeg()
	if err != nil {
		return nil, err
	}
	var videoPath, audioPath string
	var extras []pipeline.Artifact
	for _, artifact := range artifacts {
		switch artifact.Role {
		case pipeline.RoleVideo, pipeline.RoleCombined:
			if videoPath == "" {
				videoPath = artifact.Path
				continue
			}
		case pipeline.RoleAudio:
			if audioPath == "" {
				audioPath = artifact.Path
				continue
			}
		}
		extras = append(extras, artifact)
	}
	if videoPath == "" {
		return artifacts, nil
	}

	target := stage.OutputPath
	if target == "" {
		target = contextInfo.OutputBase
	}
	if target == "" {
		return nil, media.New(media.ErrInvalidInput, "ffmpeg", "", "file mux requires an output path")
	}
	extension := filepath.Ext(target)
	tempPath := strings.TrimSuffix(target, extension) + ".mux.tmp" + extension

	arguments, err := BuildFileMuxArguments(videoPath, audioPath, tempPath, stage.Container, stage.FastStart)
	if err != nil {
		return nil, err
	}

	command := exec.CommandContext(ctx, binaryPath, arguments...)
	configureProcessGroup(command)
	stderrRing := newRingBuffer(stderrRingBytes)
	command.Stderr = stderrRing

	if err := command.Run(); err != nil {
		_ = os.Remove(tempPath)
		tail := strings.TrimSpace(stderrRing.String())
		message := "ffmpeg file mux failed"
		if tail != "" {
			message = "ffmpeg file mux failed: " + tail
		}
		return nil, media.Wrap(media.ErrExternalTool, "ffmpeg", "", message, err)
	}

	if err := template.CommitFile(tempPath, target); err != nil {
		_ = os.Remove(tempPath)
		return nil, media.Wrap(media.ErrProtocol, "ffmpeg", "", "failed committing muxed output", err)
	}
	result := append([]pipeline.Artifact{{
		Path:      target,
		Role:      pipeline.RoleCombined,
		Container: stage.Container,
	}}, extras...)
	return result, nil
}

// cancelableReader halts upstream reads immediately when ctx is canceled or stopped is set.
type cancelableReader struct {
	ctx     context.Context
	stopped *atomic.Bool
	reader  io.ReadCloser
}

func (wrapper *cancelableReader) Read(target []byte) (int, error) {
	if wrapper.stopped.Load() || wrapper.ctx.Err() != nil {
		return 0, io.EOF
	}
	count, err := wrapper.reader.Read(target)
	if wrapper.stopped.Load() || wrapper.ctx.Err() != nil {
		return 0, io.EOF
	}
	return count, err
}

func (wrapper *cancelableReader) Close() error {
	return wrapper.reader.Close()
}

// copyStreamWithCancel pumps bytes from source to destination until EOF, error, or ctx cancel.
func copyStreamWithCancel(ctx context.Context, destination io.Writer, source io.Reader) error {
	buffer := make([]byte, 32<<10)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		readCount, readErr := source.Read(buffer)
		if readCount > 0 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, writeErr := destination.Write(buffer[:readCount]); writeErr != nil {
				return writeErr
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

// ringBuffer retains only the last capacity bytes written, preventing deadlocks and bloat.
type ringBuffer struct {
	mutex    sync.Mutex
	capacity int
	data     []byte
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{capacity: capacity}
}

func (buffer *ringBuffer) Write(input []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	if len(input) >= buffer.capacity {
		buffer.data = append(buffer.data[:0], input[len(input)-buffer.capacity:]...)
		return len(input), nil
	}
	overflow := len(buffer.data) + len(input) - buffer.capacity
	if overflow > 0 {
		buffer.data = append(buffer.data[:0], buffer.data[overflow:]...)
	}
	buffer.data = append(buffer.data, input...)
	return len(input), nil
}

func (buffer *ringBuffer) String() string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return string(bytes.Clone(buffer.data))
}
