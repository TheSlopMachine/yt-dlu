package html_test

import (
	"net/url"
	"regexp"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/extract/html"
)

func TestScanTagsAndAttr(t *testing.T) {
	document := []byte(`
		<html>
		<head>
			<!-- <meta property="og:title" content="Ignored Comment"> -->
			<META property="og:title" content="Hello &amp; World" />
			<meta name='twitter:card' content=player>
		</head>
		<body>
			<script>const decoy = '<meta property="og:title" content="Inside Script">';</script>
			<style>/* <meta property="og:style" content="Inside Style"> */</style>
			<meta property="og:type" content="video.other">
		</body>
		</html>
	`)

	tags := html.ScanTags(document, "meta")
	if len(tags) != 3 {
		t.Fatalf("expected 3 meta tags, got %d: %+v", len(tags), tags)
	}

	cases := []struct {
		index int
		name  string
		want  string
	}{
		{0, "PROPERTY", "og:title"},
		{0, "content", "Hello & World"},
		{1, "name", "twitter:card"},
		{1, "content", "player"},
		{2, "property", "og:type"},
		{2, "content", "video.other"},
	}
	for _, testCase := range cases {
		got, ok := html.Attr(tags[testCase.index], testCase.name)
		if !ok || got != testCase.want {
			t.Errorf("tag[%d] attr %q = (%q, %v), want (%q, true)", testCase.index, testCase.name, got, ok, testCase.want)
		}
	}

	if _, ok := html.Attr(tags[0], "missing"); ok {
		t.Error("expected missing attribute to return false")
	}
	if _, ok := html.Attr(html.Tag{}, "any"); ok {
		t.Error("expected empty tag attribute lookup to return false")
	}
}

func TestTitleAndText(t *testing.T) {
	cases := []struct {
		name     string
		document string
		want     string
	}{
		{
			name:     "simple title with entities and whitespace",
			document: "<html><head><title>  Rock &amp; Roll\n\t<b>Live</b>  </title></head></html>",
			want:     "Rock & Roll Live",
		},
		{
			name:     "commented title ignored",
			document: "<!-- <title>Wrong</title> --><title>Right</title>",
			want:     "Right",
		},
		{
			name:     "missing title",
			document: "<html><head></head></html>",
			want:     "",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := html.Title([]byte(testCase.document)); got != testCase.want {
				t.Fatalf("Title() = %q, want %q", got, testCase.want)
			}
		})
	}

	if got := html.Text(`Hi <!-- hidden --> <a title="a>b">there &lt;3&gt;</a>!`); got != "Hi there <3> !" {
		t.Fatalf("Text() = %q", got)
	}
}

func TestScriptJSONAndScriptsByType(t *testing.T) {
	document := []byte(`
		<script id="other">{"skip":true}</script>
		<script id="__NEXT_DATA__" type="application/json"> {"props":{"ok":true}} </script>
		<script type="application/ld+json; charset=utf-8">{"@type":"VideoObject","name":"Demo"}</script>
		<script type="APPLICATION/LD+JSON">   </script>
		<script type="application/ld+json">{"@type":"AudioObject","name":"Track"}</script>
	`)

	nextData, ok := html.ScriptJSON(document, "__NEXT_DATA__")
	if !ok {
		t.Fatal("expected __NEXT_DATA__ script to be found")
	}
	if string(nextData) != `{"props":{"ok":true}}` {
		t.Fatalf("unexpected __NEXT_DATA__ = %q", string(nextData))
	}
	if _, ok := html.ScriptJSON(document, "missing"); ok {
		t.Fatal("expected missing script id to return false")
	}

	scripts := html.ScriptsByType(document, "application/ld+json")
	if len(scripts) != 2 {
		t.Fatalf("expected 2 non-empty ld+json scripts, got %d", len(scripts))
	}
	if string(scripts[0]) != `{"@type":"VideoObject","name":"Demo"}` {
		t.Fatalf("unexpected first ld+json = %q", string(scripts[0]))
	}
}

func TestResolveURLAndBaseURL(t *testing.T) {
	pageURL, _ := url.Parse("https://example.com/watch/123")
	cases := []struct {
		name      string
		base      *url.URL
		reference string
		want      string
		wantOK    bool
	}{
		{"relative path", pageURL, "/cdn/video.m3u8", "https://example.com/cdn/video.m3u8", true},
		{"protocol relative", pageURL, "//cdn.example.net/v.mp4", "https://cdn.example.net/v.mp4", true},
		{"absolute http", pageURL, "http://media.example.org/a.mp4", "http://media.example.org/a.mp4", true},
		{"reject javascript", pageURL, "javascript:alert(1)", "", false},
		{"reject data", pageURL, "data:text/html,<script>", "", false},
		{"reject file", pageURL, "file:///etc/passwd", "", false},
		{"reject empty", pageURL, "   ", "", false},
		{"reject hostless", nil, "/relative/only", "", false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := html.ResolveURL(testCase.base, testCase.reference)
			if ok != testCase.wantOK || got != testCase.want {
				t.Errorf("ResolveURL(%q) = (%q, %v), want (%q, %v)", testCase.reference, got, ok, testCase.want, testCase.wantOK)
			}
		})
	}

	document := []byte(`<html><head><base href="https://static.example.com/assets/"></head></html>`)
	base := html.BaseURL(document, pageURL)
	if base.String() != "https://static.example.com/assets/" {
		t.Fatalf("BaseURL() = %q", base.String())
	}
}

func TestFirstSubmatch(t *testing.T) {
	pattern := regexp.MustCompile(`video_id=([a-zA-Z0-9_-]+)`)
	got, ok := html.FirstSubmatch(pattern, []byte(`url?video_id=abc_123&x=1`))
	if !ok || got != "abc_123" {
		t.Fatalf("FirstSubmatch() = (%q, %v), want (abc_123, true)", got, ok)
	}
	if _, ok := html.FirstSubmatch(nil, []byte("abc")); ok {
		t.Fatal("expected nil regex to return false")
	}
	whole := regexp.MustCompile(`[0-9]+`)
	if got, ok := html.FirstSubmatch(whole, []byte("id=42")); !ok || got != "42" {
		t.Fatalf("FirstSubmatch(no group) = (%q, %v), want (42, true)", got, ok)
	}
}
