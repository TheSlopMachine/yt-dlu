package format

import (
	"errors"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func FuzzParseSelector(fuzz *testing.F) {
	seeds := []string{
		"best",
		"worst",
		"bestvideo+bestaudio/best",
		"bestvideo[height<=1080][vcodec=av1]+bestaudio[acodec=opus]/best",
		"140",
		"(best[container=mp4]/worst)[drm=false]",
		"[height>=]",
		"unknown[foo=bar]",
		"",
	}
	for _, seed := range seeds {
		fuzz.Add(seed)
	}
	fuzz.Fuzz(func(test *testing.T, expression string) {
		if len(expression) > 4096 {
			return
		}
		selector, err := Parse(expression)
		if err != nil {
			if !errors.Is(err, media.ErrInvalidInput) {
				test.Fatalf("expected ErrInvalidInput for invalid selector %q, got %v", expression, err)
			}
			return
		}
		if selector == nil {
			test.Fatalf("Parse(%q) returned nil selector without error", expression)
		}
	})
}
