package jsonpath_test

import (
	"errors"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
)

func TestTypedAccessors(t *testing.T) {
	raw := []byte(`{
		"title": "Sample Video",
		"duration": 185,
		"big_id": 9007199254740993,
		"ratio": 1.77,
		"live": false,
		"items": [
			{"label": "720p", "height": "720"},
			{"label": "1080p", "height": 1080}
		],
		"fallback": null
	}`)

	decoded, err := jsonpath.Decode(raw)
	if err != nil {
		t.Fatalf("Decode() failed: %v", err)
	}

	if got, ok := jsonpath.String(decoded, "title"); !ok || got != "Sample Video" {
		t.Errorf("String(title) = (%q, %v)", got, ok)
	}
	if got, ok := jsonpath.Int64(decoded, "duration"); !ok || got != 185 {
		t.Errorf("Int64(duration) = (%d, %v)", got, ok)
	}
	if got, ok := jsonpath.Int64(decoded, "big_id"); !ok || got != 9007199254740993 {
		t.Errorf("Int64(big_id) = (%d, %v)", got, ok)
	}
	if got, ok := jsonpath.Int64(decoded, "items", 0, "height"); !ok || got != 720 {
		t.Errorf("Int64(string height) = (%d, %v)", got, ok)
	}
	if got, ok := jsonpath.Float64(decoded, "ratio"); !ok || got != 1.77 {
		t.Errorf("Float64(ratio) = (%v, %v)", got, ok)
	}
	if got, ok := jsonpath.Bool(decoded, "live"); !ok || got {
		t.Errorf("Bool(live) = (%v, %v)", got, ok)
	}
	if got, ok := jsonpath.String(decoded, "items", 1, "label"); !ok || got != "1080p" {
		t.Errorf("String(items[1].label) = (%q, %v)", got, ok)
	}
	if _, ok := jsonpath.Get(decoded, "items", -1); ok {
		t.Error("expected negative index to fail")
	}
	if _, ok := jsonpath.Get(decoded, "items", 5); ok {
		t.Error("expected out-of-bounds index to fail")
	}
	if _, ok := jsonpath.Slice(decoded, "items"); !ok {
		t.Error("expected Slice(items) to succeed")
	}
	if _, ok := jsonpath.Map(decoded, "items", 0); !ok {
		t.Error("expected Map(items[0]) to succeed")
	}
	if got, ok := jsonpath.FirstString(decoded, []any{"missing"}, []any{"fallback"}, []any{"title"}); !ok || got != "Sample Video" {
		t.Errorf("FirstString() = (%q, %v), want Sample Video", got, ok)
	}
	if got, ok := jsonpath.First(decoded, []any{"fallback"}, []any{"duration"}); !ok || got == nil {
		t.Errorf("First() = (%v, %v), want duration", got, ok)
	}
}

func TestInt64FloatEdgeCases(t *testing.T) {
	root := map[string]any{
		"exact":    float64(42),
		"fraction": float64(42.5),
		"overflow": float64(1e30),
		"wrong":    true,
	}
	if got, ok := jsonpath.Int64(root, "exact"); !ok || got != 42 {
		t.Errorf("Int64(exact) = (%d, %v)", got, ok)
	}
	for _, key := range []string{"fraction", "overflow", "wrong"} {
		if _, ok := jsonpath.Int64(root, key); ok {
			t.Errorf("expected Int64(%s) to return false", key)
		}
	}
}

func TestExtractObject(t *testing.T) {
	cases := []struct {
		name   string
		source string
		start  int
		want   string
		wantOK bool
	}{
		{
			name:   "nested braces with string braces and escapes",
			source: `  {"msg":"hello } \" { world","nested":{"arr":[1,2,3]}} ; trailing`,
			start:  0,
			want:   `{"msg":"hello } \" { world","nested":{"arr":[1,2,3]}}`,
			wantOK: true,
		},
		{
			name:   "array with comment",
			source: "[1, /* ] fake */ 2, // ]\n3]done",
			start:  0,
			want:   "[1, /* ] fake */ 2, // ]\n3]",
			wantOK: true,
		},
		{
			name:   "unclosed object fails closed",
			source: `{"a": {"b": 1}`,
			start:  0,
			wantOK: false,
		},
		{
			name:   "mismatched closer fails closed",
			source: `{"a": 1]`,
			start:  0,
			wantOK: false,
		},
		{
			name:   "non literal start fails closed",
			source: `function() {}`,
			start:  0,
			wantOK: false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, endIndex, ok := jsonpath.ExtractObject([]byte(testCase.source), testCase.start)
			if ok != testCase.wantOK {
				t.Fatalf("ExtractObject() ok = %v, want %v", ok, testCase.wantOK)
			}
			if ok {
				if string(got) != testCase.want {
					t.Errorf("ExtractObject() = %q, want %q", string(got), testCase.want)
				}
				if endIndex <= testCase.start {
					t.Errorf("invalid endIndex %d", endIndex)
				}
			}
		})
	}
}

func TestFindAssignedJSON(t *testing.T) {
	document := []byte(`
		<script>
			var decoy = 123;
			var ytInitialPlayerResponse = {"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Track {1}"}};
			window["__STATE__"] = {"items":[1,2,3]};
		</script>
	`)

	player, err := jsonpath.FindAssignedJSON(document, "ytInitialPlayerResponse")
	if err != nil {
		t.Fatalf("FindAssignedJSON(ytInitialPlayerResponse) error: %v", err)
	}
	if videoID, ok := jsonpath.String(player, "videoDetails", "videoId"); !ok || videoID != "dQw4w9WgXcQ" {
		t.Fatalf("unexpected videoId = (%q, %v)", videoID, ok)
	}

	state, err := jsonpath.FindAssignedJSON(document, "__STATE__")
	if err != nil {
		t.Fatalf("FindAssignedJSON(__STATE__) error: %v", err)
	}
	items, ok := jsonpath.Slice(state, "items")
	if !ok || len(items) != 3 {
		t.Fatalf("unexpected items = (%v, %v)", items, ok)
	}

	_, err = jsonpath.FindAssignedJSON(document, "missingIdentifier")
	if !errors.Is(err, jsonpath.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
