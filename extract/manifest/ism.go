package manifest

import (
	"bytes"
	"encoding/xml"
	"strconv"
	"strings"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// ISMManifest represents a parsed Microsoft Smooth Streaming manifest.
type ISMManifest struct {
	BaseURL          string
	MajorVersion     int
	MinorVersion     int
	TimeScale        int64
	Duration         time.Duration
	IsLive           bool
	HasDRM           bool
	ProtectionHeader string
	Streams          []ISMStreamIndex
}

// ISMStreamIndex represents one audio, video, or text stream index.
type ISMStreamIndex struct {
	Type          string // "video", "audio", "text"
	Subtype       string
	Name          string
	Language      string
	URLTemplate   string
	ChunksCount   int
	MaxWidth      int
	MaxHeight     int
	QualityLevels []ISMQualityLevel
	Chunks        []ISMChunk
}

// ISMQualityLevel describes one encoded bitrate level inside an ISM stream.
type ISMQualityLevel struct {
	Index              int
	Bitrate            int64
	FourCC             string
	CodecPrivateData   string
	MaxWidth           int
	MaxHeight          int
	SamplingRate       int
	Channels           int
	BitsPerSample      int
	PacketSize         int
	AudioTag           int
	NALUnitLengthField int
}

// ISMChunk describes one segment timestamp/duration entry.
type ISMChunk struct {
	Number   int
	Time     int64
	Duration int64
}

// ISMStreamSegment is a resolved Smooth Streaming segment URL.
type ISMStreamSegment struct {
	URL      string
	Number   int
	Time     int64
	Duration int64
}

type xmlISM struct {
	MajorVersion int               `xml:"MajorVersion,attr"`
	MinorVersion int               `xml:"MinorVersion,attr"`
	TimeScale    int64             `xml:"TimeScale,attr"`
	Duration     int64             `xml:"Duration,attr"`
	IsLive       bool              `xml:"IsLive,attr"`
	Protection   *xmlISMProtection `xml:"Protection"`
	StreamIndex  []xmlISMStream    `xml:"StreamIndex"`
}

type xmlISMProtection struct {
	ProtectionHeader struct {
		SystemID string `xml:"SystemID,attr"`
		Value    string `xml:",chardata"`
	} `xml:"ProtectionHeader"`
}

type xmlISMStream struct {
	Type          string           `xml:"Type,attr"`
	Subtype       string           `xml:"Subtype,attr"`
	Name          string           `xml:"Name,attr"`
	Language      string           `xml:"Language,attr"`
	URL           string           `xml:"Url,attr"`
	ChunksAttr    int              `xml:"Chunks,attr"`
	MaxWidth      int              `xml:"MaxWidth,attr"`
	MaxHeight     int              `xml:"MaxHeight,attr"`
	QualityLevels []xmlISMQuality  `xml:"QualityLevel"`
	Chunks        []xmlISMChunkTag `xml:"c"`
}

type xmlISMQuality struct {
	Index              int    `xml:"Index,attr"`
	Bitrate            int64  `xml:"Bitrate,attr"`
	FourCC             string `xml:"FourCC,attr"`
	CodecPrivateData   string `xml:"CodecPrivateData,attr"`
	MaxWidth           int    `xml:"MaxWidth,attr"`
	MaxHeight          int    `xml:"MaxHeight,attr"`
	SamplingRate       int    `xml:"SamplingRate,attr"`
	Channels           int    `xml:"Channels,attr"`
	BitsPerSample      int    `xml:"BitsPerSample,attr"`
	PacketSize         int    `xml:"PacketSize,attr"`
	AudioTag           int    `xml:"AudioTag,attr"`
	NALUnitLengthField int    `xml:"NALUnitLengthField,attr"`
}

type xmlISMChunkTag struct {
	Number   *int   `xml:"n,attr"`
	Time     *int64 `xml:"t,attr"`
	Duration int64  `xml:"d,attr"`
}

// ParseISM parses a Microsoft Smooth Streaming XML manifest.
func ParseISM(body []byte, baseURL string) (*ISMManifest, error) {
	trimmed := bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	var raw xmlISM
	if err := xml.Unmarshal(trimmed, &raw); err != nil {
		return nil, media.Wrap(media.ErrProtocol, "manifest", baseURL, "failed to parse ISM manifest XML", err)
	}

	timeScale := raw.TimeScale
	if timeScale <= 0 {
		timeScale = 10000000 // Smooth Streaming default 100ns ticks.
	}

	manifest := &ISMManifest{
		BaseURL:      baseURL,
		MajorVersion: raw.MajorVersion,
		MinorVersion: raw.MinorVersion,
		TimeScale:    timeScale,
		IsLive:       raw.IsLive,
	}
	if raw.Duration > 0 {
		manifest.Duration = time.Duration(float64(raw.Duration) / float64(timeScale) * float64(time.Second))
	}
	if raw.Protection != nil && (raw.Protection.ProtectionHeader.SystemID != "" || strings.TrimSpace(raw.Protection.ProtectionHeader.Value) != "") {
		manifest.HasDRM = true
		manifest.ProtectionHeader = raw.Protection.ProtectionHeader.SystemID
	}

	for _, rawStream := range raw.StreamIndex {
		stream := ISMStreamIndex{
			Type:        strings.ToLower(rawStream.Type),
			Subtype:     rawStream.Subtype,
			Name:        rawStream.Name,
			Language:    rawStream.Language,
			URLTemplate: rawStream.URL,
			ChunksCount: rawStream.ChunksAttr,
			MaxWidth:    rawStream.MaxWidth,
			MaxHeight:   rawStream.MaxHeight,
		}
		for _, rawLevel := range rawStream.QualityLevels {
			stream.QualityLevels = append(stream.QualityLevels, ISMQualityLevel{
				Index:              rawLevel.Index,
				Bitrate:            rawLevel.Bitrate,
				FourCC:             rawLevel.FourCC,
				CodecPrivateData:   rawLevel.CodecPrivateData,
				MaxWidth:           rawLevel.MaxWidth,
				MaxHeight:          rawLevel.MaxHeight,
				SamplingRate:       rawLevel.SamplingRate,
				Channels:           rawLevel.Channels,
				BitsPerSample:      rawLevel.BitsPerSample,
				PacketSize:         rawLevel.PacketSize,
				AudioTag:           rawLevel.AudioTag,
				NALUnitLengthField: rawLevel.NALUnitLengthField,
			})
		}
		var currentTime int64
		currentNumber := 0
		for _, rawChunk := range rawStream.Chunks {
			if rawChunk.Number != nil {
				currentNumber = *rawChunk.Number
			}
			if rawChunk.Time != nil {
				currentTime = *rawChunk.Time
			}
			stream.Chunks = append(stream.Chunks, ISMChunk{
				Number:   currentNumber,
				Time:     currentTime,
				Duration: rawChunk.Duration,
			})
			currentTime += rawChunk.Duration
			currentNumber++
		}
		manifest.Streams = append(manifest.Streams, stream)
	}
	return manifest, nil
}

// ExpandSegments resolves segment URLs for the specified quality level.
func (stream *ISMStreamIndex) ExpandSegments(baseURL string, level ISMQualityLevel) ([]ISMStreamSegment, error) {
	if stream.URLTemplate == "" {
		return nil, media.New(media.ErrProtocol, "manifest", baseURL, "ISM stream index has empty URL template")
	}
	bitrateText := strconv.FormatInt(level.Bitrate, 10)
	segments := make([]ISMStreamSegment, 0, len(stream.Chunks))
	for _, chunk := range stream.Chunks {
		timeText := strconv.FormatInt(chunk.Time, 10)
		replaced := strings.NewReplacer(
			"{bitrate}", bitrateText,
			"{Bitrate}", bitrateText,
			"{start time}", timeText,
			"{start_time}", timeText,
		).Replace(stream.URLTemplate)
		segments = append(segments, ISMStreamSegment{
			URL:      resolveManifestURL(baseURL, replaced),
			Number:   chunk.Number,
			Time:     chunk.Time,
			Duration: chunk.Duration,
		})
	}
	return segments, nil
}
