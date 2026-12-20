// Package pipeline implements the two-mode media processing pipeline:
// inline pipe stages (ModePipe) and finalized file stages (ModeFile).
package pipeline

import (
	"context"
	"fmt"
	"io"
	"os/exec"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// Mode selects inline stream processing or finalized file processing.
type Mode int

const (
	// ModePipe forbids temp files and requires SupportsPipe && !NeedsSeek.
	ModePipe Mode = iota
	// ModeFile runs stages against finalized files on disk.
	ModeFile
)

// ArtifactRole identifies the role of a file artifact inside the pipeline.
type ArtifactRole string

const (
	RoleVideo     ArtifactRole = "video"
	RoleAudio     ArtifactRole = "audio"
	RoleCombined  ArtifactRole = "combined"
	RoleSubtitle  ArtifactRole = "subtitle"
	RoleThumbnail ArtifactRole = "thumbnail"
	RoleMetadata  ArtifactRole = "metadata"
	RoleChapters  ArtifactRole = "chapters"
)

// Artifact describes one finalized file passed between FileStages.
type Artifact struct {
	Path      string
	Role      ArtifactRole
	Container media.Container
	MIMEType  string
	Language  string
}

// StageContext supplies immutable metadata and optional hooks to stages.
type StageContext struct {
	Media           *media.Media
	Plan            media.StreamPlan
	TargetContainer media.Container
	OutputBase      string
	OnEvent         func(media.Event)
}

// Stage is a single named transformation in the media pipeline.
// Stages reuse media.Capabilities and declare any required binary name via ExternalTool.
type Stage interface {
	Name() string
	Capabilities() media.Capabilities
	ExternalTool() string
}

// StreamStage transforms one or more input byte streams inline without temp files.
type StreamStage interface {
	Stage
	RunStream(ctx context.Context, inputs []io.ReadCloser, contextInfo StageContext) (io.ReadCloser, error)
}

// FileStage transforms finalized files on disk and returns the updated artifact list.
type FileStage interface {
	Stage
	RunFile(ctx context.Context, artifacts []Artifact, contextInfo StageContext) ([]Artifact, error)
}

// Processor validates and runs ordered chains of stages.
type Processor interface {
	Validate(mode Mode, stages []Stage) error
	RunPipe(ctx context.Context, inputs []io.ReadCloser, stages []Stage, contextInfo StageContext) (io.ReadCloser, error)
	RunFiles(ctx context.Context, artifacts []Artifact, stages []Stage, contextInfo StageContext) ([]Artifact, error)
}

// DefaultProcessor is the standard stateless pipeline runner.
type DefaultProcessor struct {
	LookPath func(tool string) (string, error)
}

// NewProcessor creates a DefaultProcessor using exec.LookPath for external tools.
func NewProcessor() *DefaultProcessor {
	return &DefaultProcessor{LookPath: exec.LookPath}
}

// Validate checks mode compatibility and external binary availability before I/O begins.
func (processor *DefaultProcessor) Validate(mode Mode, stages []Stage) error {
	lookup := processor.LookPath
	if lookup == nil {
		lookup = exec.LookPath
	}

	for _, stage := range stages {
		if stage == nil {
			continue
		}
		capabilities := stage.Capabilities()
		if mode == ModePipe {
			if !capabilities.SupportsPipe || capabilities.NeedsSeek {
				failure := media.New(
					media.ErrInvalidInput,
					"pipeline",
					"",
					fmt.Sprintf("stage %q cannot run in pipe mode", stage.Name()),
				)
				failure.Hint = "Write to a file or choose a streamable container such as mkv or fmp4."
				return failure
			}
			if _, ok := stage.(StreamStage); !ok {
				return media.New(media.ErrInvalidInput, "pipeline", "", fmt.Sprintf("stage %q does not implement StreamStage", stage.Name()))
			}
		} else {
			if _, ok := stage.(FileStage); !ok {
				return media.New(media.ErrInvalidInput, "pipeline", "", fmt.Sprintf("stage %q does not implement FileStage", stage.Name()))
			}
		}

		tool := stage.ExternalTool()
		if capabilities.NeedsExternalTool || tool != "" {
			if tool == "" {
				return media.New(media.ErrExternalTool, "pipeline", "", fmt.Sprintf("stage %q requires an unnamed external tool", stage.Name()))
			}
			if _, err := lookup(tool); err != nil {
				failure := media.Wrap(media.ErrExternalTool, "pipeline", "", fmt.Sprintf("required external tool %q not found", tool), err)
				failure.Hint = fmt.Sprintf("Install %s and verify with 'yt-dlu doctor'.", tool)
				return failure
			}
		}
	}
	return nil
}

// RunPipe chains StreamStages inline without writing temporary files.
func (processor *DefaultProcessor) RunPipe(ctx context.Context, inputs []io.ReadCloser, stages []Stage, contextInfo StageContext) (io.ReadCloser, error) {
	if err := processor.Validate(ModePipe, stages); err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, media.New(media.ErrInvalidInput, "pipeline", "", "pipe pipeline requires at least one input stream")
	}
	current := inputs
	var output io.ReadCloser
	for _, stage := range stages {
		if stage == nil {
			continue
		}
		streamStage := stage.(StreamStage)
		next, err := streamStage.RunStream(ctx, current, contextInfo)
		if err != nil {
			for _, input := range current {
				_ = input.Close()
			}
			return nil, err
		}
		output = next
		current = []io.ReadCloser{next}
	}
	if output == nil {
		if len(inputs) != 1 {
			return nil, media.New(media.ErrInvalidInput, "pipeline", "", "multiple pipe inputs require a muxing stage")
		}
		return inputs[0], nil
	}
	return output, nil
}

// RunFiles executes FileStages sequentially against finalized disk artifacts.
func (processor *DefaultProcessor) RunFiles(ctx context.Context, artifacts []Artifact, stages []Stage, contextInfo StageContext) ([]Artifact, error) {
	if err := processor.Validate(ModeFile, stages); err != nil {
		return nil, err
	}
	current := append([]Artifact(nil), artifacts...)
	for _, stage := range stages {
		if stage == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, media.Wrap(media.ErrCanceled, "pipeline", "", "pipeline canceled", err)
		}
		next, err := stage.(FileStage).RunFile(ctx, current, contextInfo)
		if err != nil {
			return nil, err
		}
		current = next
	}
	return current, nil
}
