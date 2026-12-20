package pipeline

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/template"
)

// MetadataSidecarStage writes .info.json and optional .chapters.json sidecar files atomically.
type MetadataSidecarStage struct {
	WriteInfoJSON     bool
	WriteChaptersJSON bool
}

// Name returns the stage identifier.
func (stage MetadataSidecarStage) Name() string { return "metadata-sidecar" }

// Capabilities declares idempotent file-mode pure-Go capability.
func (stage MetadataSidecarStage) Capabilities() media.Capabilities {
	return media.Capabilities{
		Idempotent: true,
	}
}

// ExternalTool returns empty because sidecar writing is pure Go.
func (stage MetadataSidecarStage) ExternalTool() string { return "" }

// RunFile writes configured JSON sidecars next to OutputBase (or the first artifact).
func (stage MetadataSidecarStage) RunFile(_ context.Context, artifacts []Artifact, contextInfo StageContext) ([]Artifact, error) {
	if contextInfo.Media == nil {
		return artifacts, nil
	}
	basePath := contextInfo.OutputBase
	if basePath == "" && len(artifacts) > 0 {
		basePath = artifacts[0].Path
	}
	if basePath == "" {
		return nil, media.New(media.ErrInvalidInput, "pipeline", "", "metadata sidecar stage requires OutputBase or an input artifact")
	}

	result := append([]Artifact(nil), artifacts...)
	if stage.WriteInfoJSON {
		infoPath := basePath + ".info.json"
		encoded, err := json.MarshalIndent(contextInfo.Media, "", "  ")
		if err != nil {
			return nil, media.Wrap(media.ErrProtocol, "pipeline", "", "failed marshaling media metadata", err)
		}
		if err := template.WriteFileAtomic(infoPath, append(encoded, '\n'), 0o644); err != nil {
			return nil, media.Wrap(media.ErrProtocol, "pipeline", "", "failed writing metadata sidecar", err)
		}
		result = append(result, Artifact{
			Path:     infoPath,
			Role:     RoleMetadata,
			MIMEType: "application/json",
		})
	}

	if stage.WriteChaptersJSON && len(contextInfo.Media.Chapters) > 0 {
		chaptersPath := basePath + ".chapters.json"
		encoded, err := json.MarshalIndent(contextInfo.Media.Chapters, "", "  ")
		if err != nil {
			return nil, media.Wrap(media.ErrProtocol, "pipeline", "", "failed marshaling chapters", err)
		}
		if err := template.WriteFileAtomic(chaptersPath, append(encoded, '\n'), 0o644); err != nil {
			return nil, media.Wrap(media.ErrProtocol, "pipeline", "", "failed writing chapters sidecar", err)
		}
		result = append(result, Artifact{
			Path:     chaptersPath,
			Role:     RoleChapters,
			MIMEType: "application/json",
		})
	}
	return result, nil
}

// FormatFFMetadata renders media metadata and chapters as an FFMETADATA1 document.
func FormatFFMetadata(item *media.Media) string {
	var builder strings.Builder
	builder.WriteString(";FFMETADATA1\n")
	if item == nil {
		return builder.String()
	}
	writeField := func(key, value string) {
		if value == "" {
			return
		}
		builder.WriteString(key)
		builder.WriteByte('=')
		builder.WriteString(escapeFFMetadataValue(value))
		builder.WriteByte('\n')
	}
	writeField("title", item.Title)
	writeField("artist", item.Uploader)
	writeField("comment", item.WebURL)
	writeField("description", item.Description)
	if item.PublishedAt != nil {
		writeField("date", item.PublishedAt.UTC().Format("2006-01-02"))
	}
	for _, chapter := range item.Chapters {
		builder.WriteString("\n[CHAPTER]\nTIMEBASE=1/1000\n")
		builder.WriteString("START=" + formatInt64(chapter.Start.Milliseconds()) + "\n")
		builder.WriteString("END=" + formatInt64(chapter.End.Milliseconds()) + "\n")
		writeField("title", chapter.Title)
	}
	return builder.String()
}

func escapeFFMetadataValue(value string) string {
	return strings.NewReplacer(
		`\`, `\\`,
		`=`, `\=`,
		`;`, `\;`,
		`#`, `\#`,
		"\n", "\\\n",
	).Replace(value)
}

func formatInt64(number int64) string {
	if number == 0 {
		return "0"
	}
	negative := number < 0
	if negative {
		number = -number
	}
	var digits [24]byte
	index := len(digits)
	for number > 0 {
		index--
		digits[index] = byte('0' + number%10)
		number /= 10
	}
	if negative {
		index--
		digits[index] = '-'
	}
	return string(digits[index:])
}
