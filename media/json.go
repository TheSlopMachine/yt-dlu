package media

import (
	"encoding/json"
	"time"
)

func durationToMilliseconds(duration time.Duration) int64 {
	if duration <= 0 {
		return 0
	}
	return duration.Milliseconds()
}

type chapterJSON struct {
	Title             string `json:"title"`
	StartMilliseconds int64  `json:"start_ms"`
	EndMilliseconds   int64  `json:"end_ms"`
}

// MarshalJSON serializes Chapter durations in integer milliseconds.
func (chapter Chapter) MarshalJSON() ([]byte, error) {
	return json.Marshal(chapterJSON{
		Title:             chapter.Title,
		StartMilliseconds: durationToMilliseconds(chapter.Start),
		EndMilliseconds:   durationToMilliseconds(chapter.End),
	})
}

// UnmarshalJSON parses Chapter durations from integer milliseconds.
func (chapter *Chapter) UnmarshalJSON(data []byte) error {
	var wire chapterJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	chapter.Title = wire.Title
	chapter.Start = time.Duration(wire.StartMilliseconds) * time.Millisecond
	chapter.End = time.Duration(wire.EndMilliseconds) * time.Millisecond
	return nil
}

type sponsorSegmentJSON struct {
	Category          string  `json:"category"`
	Action            string  `json:"action"`
	StartMilliseconds int64   `json:"start_ms"`
	EndMilliseconds   int64   `json:"end_ms"`
	Confidence        float64 `json:"confidence,omitempty"`
}

// MarshalJSON serializes SponsorSegment durations in integer milliseconds.
func (segment SponsorSegment) MarshalJSON() ([]byte, error) {
	return json.Marshal(sponsorSegmentJSON{
		Category:          segment.Category,
		Action:            segment.Action,
		StartMilliseconds: durationToMilliseconds(segment.Start),
		EndMilliseconds:   durationToMilliseconds(segment.End),
		Confidence:        segment.Confidence,
	})
}

// UnmarshalJSON parses SponsorSegment durations from integer milliseconds.
func (segment *SponsorSegment) UnmarshalJSON(data []byte) error {
	var wire sponsorSegmentJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	segment.Category = wire.Category
	segment.Action = wire.Action
	segment.Start = time.Duration(wire.StartMilliseconds) * time.Millisecond
	segment.End = time.Duration(wire.EndMilliseconds) * time.Millisecond
	segment.Confidence = wire.Confidence
	return nil
}

type mediaJSON struct {
	SchemaVersion        int          `json:"schema_version"`
	ID                   string       `json:"id"`
	Extractor            string       `json:"extractor"`
	WebURL               string       `json:"web_url"`
	OriginalURL          string       `json:"original_url,omitempty"`
	Title                string       `json:"title"`
	Description          string       `json:"description,omitempty"`
	Uploader             string       `json:"uploader,omitempty"`
	UploaderID           string       `json:"uploader_id,omitempty"`
	ChannelURL           string       `json:"channel_url,omitempty"`
	PublishedAt          *time.Time   `json:"published_at,omitempty"`
	DurationMilliseconds int64        `json:"duration_ms"`
	LiveStatus           LiveStatus   `json:"live_status"`
	Availability         Availability `json:"availability"`
	AgeLimit             int          `json:"age_limit,omitempty"`
	Tags                 []string     `json:"tags"`
	Language             string       `json:"language,omitempty"`
	Formats              []Format     `json:"formats"`
	Subtitles            []Subtitle   `json:"subtitles"`
	Chapters             []Chapter    `json:"chapters"`
	Thumbnails           []Thumbnail  `json:"thumbnails"`
	Extensions           []Extension  `json:"extensions"`
	FetchedAt            time.Time    `json:"fetched_at"`
}

// MarshalJSON enforces schema_version, duration_ms, UTC timestamps, and
// non-null empty arrays for deterministic machine consumption.
func (item Media) MarshalJSON() ([]byte, error) {
	version := item.SchemaVersion
	if version == 0 {
		version = SchemaVersion
	}
	liveStatus := item.LiveStatus
	if liveStatus == "" {
		liveStatus = LiveNotLive
	}
	availability := item.Availability
	if availability == "" {
		availability = AvailabilityPublic
	}
	var publishedAt *time.Time
	if item.PublishedAt != nil {
		utc := item.PublishedAt.UTC()
		publishedAt = &utc
	}
	tags := item.Tags
	if tags == nil {
		tags = []string{}
	}
	formats := item.Formats
	if formats == nil {
		formats = []Format{}
	}
	subtitles := item.Subtitles
	if subtitles == nil {
		subtitles = []Subtitle{}
	}
	chapters := item.Chapters
	if chapters == nil {
		chapters = []Chapter{}
	}
	thumbnails := item.Thumbnails
	if thumbnails == nil {
		thumbnails = []Thumbnail{}
	}
	extensions := item.Extensions
	if extensions == nil {
		extensions = []Extension{}
	}
	return json.Marshal(mediaJSON{
		SchemaVersion:        version,
		ID:                   item.ID,
		Extractor:            item.Extractor,
		WebURL:               item.WebURL,
		OriginalURL:          item.OriginalURL,
		Title:                item.Title,
		Description:          item.Description,
		Uploader:             item.Uploader,
		UploaderID:           item.UploaderID,
		ChannelURL:           item.ChannelURL,
		PublishedAt:          publishedAt,
		DurationMilliseconds: durationToMilliseconds(item.Duration),
		LiveStatus:           liveStatus,
		Availability:         availability,
		AgeLimit:             item.AgeLimit,
		Tags:                 tags,
		Language:             item.Language,
		Formats:              formats,
		Subtitles:            subtitles,
		Chapters:             chapters,
		Thumbnails:           thumbnails,
		Extensions:           extensions,
		FetchedAt:            item.FetchedAt.UTC(),
	})
}

// UnmarshalJSON parses a versioned Media JSON document.
func (item *Media) UnmarshalJSON(data []byte) error {
	var wire mediaJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	item.SchemaVersion = wire.SchemaVersion
	item.ID = wire.ID
	item.Extractor = wire.Extractor
	item.WebURL = wire.WebURL
	item.OriginalURL = wire.OriginalURL
	item.Title = wire.Title
	item.Description = wire.Description
	item.Uploader = wire.Uploader
	item.UploaderID = wire.UploaderID
	item.ChannelURL = wire.ChannelURL
	item.PublishedAt = wire.PublishedAt
	item.Duration = time.Duration(wire.DurationMilliseconds) * time.Millisecond
	item.LiveStatus = wire.LiveStatus
	item.Availability = wire.Availability
	item.AgeLimit = wire.AgeLimit
	item.Tags = wire.Tags
	item.Language = wire.Language
	item.Formats = wire.Formats
	item.Subtitles = wire.Subtitles
	item.Chapters = wire.Chapters
	item.Thumbnails = wire.Thumbnails
	item.Extensions = wire.Extensions
	item.FetchedAt = wire.FetchedAt
	return nil
}

type progressJSON struct {
	TrackRole       TrackRole `json:"track_role,omitempty"`
	BytesDownloaded int64     `json:"bytes_downloaded"`
	BytesTotal      int64     `json:"bytes_total"`
	Percent         float64   `json:"percent"`
	BytesPerSecond  int64     `json:"bytes_per_second"`
	ETAMilliseconds int64     `json:"eta_ms"`
	SegmentsDone    int       `json:"segments_done,omitempty"`
	SegmentsTotal   int       `json:"segments_total,omitempty"`
	Attempt         int       `json:"attempt,omitempty"`
}

// MarshalJSON serializes Progress ETA in integer milliseconds.
func (progress Progress) MarshalJSON() ([]byte, error) {
	return json.Marshal(progressJSON{
		TrackRole:       progress.TrackRole,
		BytesDownloaded: progress.BytesDownloaded,
		BytesTotal:      progress.BytesTotal,
		Percent:         progress.Percent,
		BytesPerSecond:  progress.BytesPerSecond,
		ETAMilliseconds: durationToMilliseconds(progress.ETA),
		SegmentsDone:    progress.SegmentsDone,
		SegmentsTotal:   progress.SegmentsTotal,
		Attempt:         progress.Attempt,
	})
}

// UnmarshalJSON parses Progress ETA from integer milliseconds.
func (progress *Progress) UnmarshalJSON(data []byte) error {
	var wire progressJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	progress.TrackRole = wire.TrackRole
	progress.BytesDownloaded = wire.BytesDownloaded
	progress.BytesTotal = wire.BytesTotal
	progress.Percent = wire.Percent
	progress.BytesPerSecond = wire.BytesPerSecond
	progress.ETA = time.Duration(wire.ETAMilliseconds) * time.Millisecond
	progress.SegmentsDone = wire.SegmentsDone
	progress.SegmentsTotal = wire.SegmentsTotal
	progress.Attempt = wire.Attempt
	return nil
}

type eventJSON struct {
	SchemaVersion int       `json:"schema_version"`
	Kind          EventKind `json:"kind"`
	Timestamp     time.Time `json:"timestamp"`
	MediaID       string    `json:"media_id,omitempty"`
	URL           string    `json:"url,omitempty"`
	Progress      Progress  `json:"progress"`
	Message       string    `json:"message,omitempty"`
	Error         *Error    `json:"error,omitempty"`
}

// MarshalJSON serializes Event with schema_version, UTC timestamp, and redacted URL.
func (event Event) MarshalJSON() ([]byte, error) {
	version := event.SchemaVersion
	if version == 0 {
		version = SchemaVersion
	}
	return json.Marshal(eventJSON{
		SchemaVersion: version,
		Kind:          event.Kind,
		Timestamp:     event.Timestamp.UTC(),
		MediaID:       event.MediaID,
		URL:           RedactURL(event.URL),
		Progress:      event.Progress,
		Message:       event.Message,
		Error:         event.Error,
	})
}
