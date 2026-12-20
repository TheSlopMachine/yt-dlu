package cli

import (
	"time"

	"github.com/TheSlopMachine/lifecycle/configuration"
	"github.com/TheSlopMachine/lifecycle/directories"
)

// Settings holds the typed lifecycle configuration schema keys for yt-dlu.
// Every key is stored in dotenv format with the YT_DLU_ prefix.
type Settings struct {
	Schema *configuration.Schema

	DefaultFormat    *configuration.Key[string]
	OutputDir        *configuration.Key[string]
	OutputTemplate   *configuration.Key[string]
	Concurrency      *configuration.Key[int]
	Timeout          *configuration.Key[time.Duration]
	Retries          *configuration.Key[int]
	RateLimit        *configuration.Key[string]
	ProxyURL         *configuration.Key[string]
	ProxyPoolEnabled *configuration.Key[bool]
	ProxyPoolFile    *configuration.Key[string]
	CookiesFile      *configuration.Key[string]
	UserAgent        *configuration.Key[string]
	FFmpegPath       *configuration.Key[string]
	FFprobePath      *configuration.Key[string]
	JSRuntime        *configuration.Key[string]
	ArchiveFile      *configuration.Key[string]
	CacheDir         *configuration.Key[string]
	CacheTTL         *configuration.Key[time.Duration]
	Color            *configuration.Key[string]
	LogLevel         *configuration.Key[string]
	Language         *configuration.Key[string]
	NoUpdateCheck    *configuration.Key[bool]
}

// NewSettings constructs the version-1 yt-dlu configuration schema.
func NewSettings() *Settings {
	schema := configuration.NewSchema()
	return &Settings{
		Schema: schema,
		DefaultFormat: configuration.Add(schema, configuration.Text(
			"DEFAULT_FORMAT", "bestvideo+bestaudio/best",
			configuration.Description("ytdlu.config.default_format"),
		)),
		OutputDir: configuration.Add(schema, configuration.Text(
			"OUTPUT_DIR", "",
			configuration.Optional(),
			configuration.Description("ytdlu.config.output_dir"),
		)),
		OutputTemplate: configuration.Add(schema, configuration.Text(
			"OUTPUT_TEMPLATE", "{{title}} [{{id}}].{{extension}}",
			configuration.Description("ytdlu.config.output_template"),
		)),
		Concurrency: configuration.Add(schema, configuration.Integer(
			"CONCURRENCY", 4, 1, 32,
			configuration.Description("ytdlu.config.concurrency"),
		)),
		Timeout: configuration.Add(schema, configuration.Duration(
			"TIMEOUT", 30*time.Second,
			configuration.Description("ytdlu.config.timeout"),
		)),
		Retries: configuration.Add(schema, configuration.Integer(
			"RETRIES", 3, 0, 20,
			configuration.Description("ytdlu.config.retries"),
		)),
		RateLimit: configuration.Add(schema, configuration.Text(
			"RATE_LIMIT", "",
			configuration.Optional(),
			configuration.Description("ytdlu.config.rate_limit"),
		)),
		ProxyURL: configuration.Add(schema, configuration.Text(
			"PROXY_URL", "",
			configuration.Optional(),
			configuration.Secret(),
			configuration.Description("ytdlu.config.proxy_url"),
		)),
		ProxyPoolEnabled: configuration.Add(schema, configuration.Boolean(
			"PROXY_POOL_ENABLED", false,
			configuration.Description("ytdlu.config.proxy_pool_enabled"),
		)),
		ProxyPoolFile: configuration.Add(schema, configuration.Text(
			"PROXY_POOL_FILE", "",
			configuration.Optional(),
			configuration.Description("ytdlu.config.proxy_pool_file"),
		)),
		CookiesFile: configuration.Add(schema, configuration.Path(
			"COOKIES_FILE", directories.Configuration, "cookies.txt",
			configuration.Optional(),
			configuration.Description("ytdlu.config.cookies_file"),
		)),
		UserAgent: configuration.Add(schema, configuration.Text(
			"USER_AGENT", "",
			configuration.Optional(),
			configuration.Description("ytdlu.config.user_agent"),
		)),
		FFmpegPath: configuration.Add(schema, configuration.Path(
			"FFMPEG_PATH", directories.Data, "ffmpeg",
			configuration.Optional(),
			configuration.Description("ytdlu.config.ffmpeg_path"),
		)),
		FFprobePath: configuration.Add(schema, configuration.Path(
			"FFPROBE_PATH", directories.Data, "ffprobe",
			configuration.Optional(),
			configuration.Description("ytdlu.config.ffprobe_path"),
		)),
		JSRuntime: configuration.Add(schema, configuration.Choice(
			"JS_RUNTIME", "auto",
			[]string{"auto", "embedded", "deno", "node", "quickjs", "bun", "none"},
			configuration.Description("ytdlu.config.js_runtime"),
		)),
		ArchiveFile: configuration.Add(schema, configuration.Text(
			"ARCHIVE_FILE", "",
			configuration.Optional(),
			configuration.Description("ytdlu.config.archive_file"),
		)),
		CacheDir: configuration.Add(schema, configuration.Path(
			"CACHE_DIR", directories.Cache, "cache",
			configuration.Optional(),
			configuration.Description("ytdlu.config.cache_dir"),
		)),
		CacheTTL: configuration.Add(schema, configuration.Duration(
			"CACHE_TTL", 6*time.Hour,
			configuration.Description("ytdlu.config.cache_ttl"),
		)),
		Color: configuration.Add(schema, configuration.Choice(
			"COLOR", "auto",
			[]string{"auto", "always", "never"},
			configuration.Description("ytdlu.config.color"),
		)),
		LogLevel: configuration.Add(schema, configuration.Choice(
			"LOG_LEVEL", "info",
			[]string{"error", "warn", "info", "debug"},
			configuration.Description("ytdlu.config.log_level"),
		)),
		Language: configuration.Add(schema, configuration.Choice(
			"LANGUAGE", "",
			[]string{"en", "ru"},
			configuration.Optional(),
			configuration.Description("ytdlu.config.language"),
		)),
		NoUpdateCheck: configuration.Add(schema, configuration.Boolean(
			"NO_UPDATE_CHECK", false,
			configuration.Description("ytdlu.config.no_update_check"),
		)),
	}
}

// migrations holds forward-only configuration migrations.
// Released migrations are frozen and must never be modified or removed.
var migrations = []configuration.Migration{}
