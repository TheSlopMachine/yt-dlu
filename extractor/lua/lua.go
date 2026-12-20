// Package lua runs capability-sandboxed Lua 5.1 extractor recipes on top of
// github.com/TheSlopMachine/gopher-lua with uncatchable memory limits and
// context cancellation timeouts.
package lua

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	luaVM "github.com/TheSlopMachine/gopher-lua"
	luaParse "github.com/TheSlopMachine/gopher-lua/parse"

	"github.com/TheSlopMachine/yt-dlu/extract/jsonpath"
	"github.com/TheSlopMachine/yt-dlu/extract/meta"
	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/media"
)

const (
	// DefaultMemoryLimit caps live Lua heap bytes per invocation (16 MiB).
	DefaultMemoryLimit int64 = 16 << 20
	// DefaultTimeout caps execution time for each Lua recipe call.
	DefaultTimeout = 10 * time.Second
)

// Recipe describes one sandboxed Lua extractor script and its static routing metadata.
type Recipe struct {
	Name         string
	Description  string
	Domains      []string
	AllowedHosts []string // Host allowlist for http_get; defaults to Domains when empty.
	URLPattern   string   // RE2 regex matching URLs handled by this recipe.
	Source       string
	MemoryLimit  int64
	Timeout      time.Duration
}

// Extractor adapts a compiled Lua Recipe to extractor.Extractor.
type Extractor struct {
	recipe       Recipe
	pattern      *regexp.Regexp
	allowedHosts map[string]struct{}
	compiled     *luaVM.FunctionProto
	memoryLimit  int64
	timeout      time.Duration
}

// New compiles and validates a Lua extractor recipe without executing it.
func New(recipe Recipe) (*Extractor, error) {
	name := strings.TrimSpace(recipe.Name)
	if name == "" {
		return nil, media.New(media.ErrInvalidInput, "lua", "", "recipe name is required")
	}
	if strings.TrimSpace(recipe.Source) == "" {
		return nil, media.New(media.ErrInvalidInput, name, "", "recipe source is empty")
	}
	var pattern *regexp.Regexp
	if recipe.URLPattern != "" {
		compiledPattern, err := regexp.Compile(recipe.URLPattern)
		if err != nil {
			return nil, media.Wrap(media.ErrInvalidInput, name, "", "invalid recipe URL pattern", err)
		}
		pattern = compiledPattern
	}
	memoryLimit := recipe.MemoryLimit
	if memoryLimit <= 0 {
		memoryLimit = DefaultMemoryLimit
	}
	timeout := recipe.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	hostList := recipe.AllowedHosts
	if len(hostList) == 0 {
		hostList = recipe.Domains
	}
	allowedHosts := make(map[string]struct{}, len(hostList))
	for _, host := range hostList {
		normalized := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(host), "*."))
		if normalized != "" {
			allowedHosts[normalized] = struct{}{}
		}
	}

	chunk, err := luaParse.Parse(strings.NewReader(recipe.Source), name)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, name, "", "failed to parse Lua recipe", err)
	}
	proto, err := luaVM.Compile(chunk, name)
	if err != nil {
		return nil, media.Wrap(media.ErrInvalidInput, name, "", "failed to compile Lua recipe", err)
	}

	recipe.Name = name
	return &Extractor{
		recipe:       recipe,
		pattern:      pattern,
		allowedHosts: allowedHosts,
		compiled:     proto,
		memoryLimit:  memoryLimit,
		timeout:      timeout,
	}, nil
}

// Info returns static metadata suitable for registry registration.
func (site *Extractor) Info() extractor.SiteInfo {
	return extractor.SiteInfo{
		Name:        site.recipe.Name,
		Domains:     append([]string(nil), site.recipe.Domains...),
		Description: site.recipe.Description,
		Capabilities: media.Capabilities{
			SupportsPipe:   true,
			SupportsResume: true,
			Idempotent:     true,
		},
	}
}

// Register adds the compiled Lua recipe to registry.
func (site *Extractor) Register(registry *extractor.Registry) error {
	return registry.Register(func() extractor.Extractor { return site }, site.Info())
}

// Name returns the recipe extractor name.
func (site *Extractor) Name() string { return site.recipe.Name }

// Capabilities returns recipe runtime capabilities.
func (site *Extractor) Capabilities() media.Capabilities { return site.Info().Capabilities }

// Match checks whether rawURL matches the recipe URL pattern and domain list.
func (site *Extractor) Match(rawURL string) (extractor.Match, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return extractor.Match{}, false
	}
	id := parsed.Path
	if site.pattern != nil {
		matches := site.pattern.FindStringSubmatch(rawURL)
		if len(matches) == 0 {
			return extractor.Match{}, false
		}
		if len(matches) > 1 {
			id = matches[1]
		}
	}
	return extractor.Match{
		Extractor: site.recipe.Name,
		ID:        strings.Trim(id, "/"),
		URL:       parsed.String(),
		RawURL:    rawURL,
	}, true
}

// Extract executes the recipe inside a fresh, memory-limited, context-bounded VM.
// The recipe must define a global function `extract(target)` returning a Lua table.
func (site *Extractor) Extract(ctx context.Context, dependencies extractor.Dependencies, target extractor.Match) (*media.Media, error) {
	runContext, cancel := context.WithTimeout(ctx, site.timeout)
	defer cancel()

	state := luaVM.NewState(luaVM.Options{
		SkipOpenLibs: true,
		MemoryLimit:  site.memoryLimit,
	})
	defer state.Close()
	state.SetContext(runContext)

	// Open strictly safe stdlib modules only (no os, io, debug, package, or loadlib).
	for _, library := range []struct {
		name string
		open luaVM.LGFunction
	}{
		{luaVM.BaseLibName, luaVM.OpenBase},
		{luaVM.TabLibName, luaVM.OpenTable},
		{luaVM.StringLibName, luaVM.OpenString},
		{luaVM.MathLibName, luaVM.OpenMath},
	} {
		state.Push(state.NewFunction(library.open))
		state.Push(luaVM.LString(library.name))
		state.Call(1, 0)
	}
	// Strip unsafe dynamic code loading globals even from base.
	for _, forbidden := range []string{"dofile", "loadfile", "load", "loadstring"} {
		state.SetGlobal(forbidden, luaVM.LNil)
	}

	site.registerHostHelpers(state, runContext, dependencies)

	function := state.NewFunctionFromProto(site.compiled)
	state.Push(function)
	if err := state.PCall(0, 0, nil); err != nil {
		return nil, site.classifyError(target.URL, err, runContext)
	}

	extractFunction := state.GetGlobal("extract")
	if extractFunction.Type() != luaVM.LTFunction {
		return nil, media.New(media.ErrProtocol, site.recipe.Name, target.URL, "Lua recipe missing extract(target) function")
	}

	targetTable := state.NewTable()
	state.SetField(targetTable, "id", luaVM.LString(target.ID))
	state.SetField(targetTable, "url", luaVM.LString(target.URL))
	state.SetField(targetTable, "raw_url", luaVM.LString(target.RawURL))

	if err := state.CallByParam(luaVM.P{
		Fn:      extractFunction,
		NRet:    1,
		Protect: true,
	}, targetTable); err != nil {
		return nil, site.classifyError(target.URL, err, runContext)
	}

	resultValue := state.Get(-1)
	state.Pop(1)
	resultTable, ok := resultValue.(*luaVM.LTable)
	if !ok {
		return nil, media.New(media.ErrProtocol, site.recipe.Name, target.URL, "Lua extract(target) must return a table")
	}
	return tableToMedia(site.recipe.Name, target, resultTable)
}

func (site *Extractor) registerHostHelpers(state *luaVM.LState, ctx context.Context, dependencies extractor.Dependencies) {
	state.SetGlobal("http_get", state.NewFunction(func(vm *luaVM.LState) int {
		rawURL := vm.CheckString(1)
		if !site.isHostAllowed(rawURL) {
			vm.RaiseError("host not allowed by recipe allowlist: %s", media.RedactURL(rawURL))
			return 0
		}
		body, _, err := extractor.FetchBytes(ctx, dependencies, site.recipe.Name, rawURL, nil)
		if err != nil {
			vm.RaiseError("http_get failed: %s", err.Error())
			return 0
		}
		vm.AccountBytes(int64(len(body)))
		vm.Push(luaVM.LString(body))
		return 1
	}))

	state.SetGlobal("json_decode", state.NewFunction(func(vm *luaVM.LState) int {
		raw := vm.CheckString(1)
		decoded, err := jsonpath.Decode([]byte(raw))
		if err != nil {
			vm.Push(luaVM.LNil)
			vm.Push(luaVM.LString(err.Error()))
			return 2
		}
		vm.Push(goToLua(vm, decoded))
		return 1
	}))

	state.SetGlobal("meta_extract", state.NewFunction(func(vm *luaVM.LState) int {
		rawHTML := vm.CheckString(1)
		rawPageURL := vm.OptString(2, "")
		pageURL, _ := url.Parse(rawPageURL)
		extracted := meta.Extract([]byte(rawHTML), pageURL)
		table := vm.NewTable()
		vm.SetField(table, "title", luaVM.LString(extracted.Title))
		vm.SetField(table, "description", luaVM.LString(extracted.Description))
		vm.SetField(table, "uploader", luaVM.LString(extracted.Uploader))
		vm.SetField(table, "thumbnail_url", luaVM.LString(extracted.ThumbnailURL))
		mediaTags := vm.NewTable()
		for index, candidate := range extracted.MediaTags {
			entry := vm.NewTable()
			vm.SetField(entry, "url", luaVM.LString(candidate.URL))
			vm.SetField(entry, "content_type", luaVM.LString(candidate.ContentType))
			vm.RawSetInt(mediaTags, index+1, entry)
		}
		vm.SetField(table, "media_tags", mediaTags)
		vm.Push(table)
		return 1
	}))
}

func (site *Extractor) isHostAllowed(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return false
	}
	for allowed := range site.allowedHosts {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func (site *Extractor) classifyError(rawURL string, err error, runContext context.Context) error {
	if luaVM.IsMemoryLimitError(err) {
		return &media.Error{
			Kind:      media.ErrExhausted,
			Extractor: site.recipe.Name,
			URL:       media.RedactURL(rawURL),
			Message:   "Lua recipe exceeded memory limit",
			Cause:     err,
		}
	}
	if errors.Is(runContext.Err(), context.DeadlineExceeded) {
		return &media.Error{
			Kind:      media.ErrExhausted,
			Extractor: site.recipe.Name,
			URL:       media.RedactURL(rawURL),
			Message:   "Lua recipe timed out",
			Cause:     runContext.Err(),
		}
	}
	if errors.Is(runContext.Err(), context.Canceled) {
		return media.Wrap(media.ErrCanceled, site.recipe.Name, rawURL, "Lua recipe canceled", runContext.Err())
	}
	return media.Wrap(media.ErrProtocol, site.recipe.Name, rawURL, "Lua recipe execution failed", err)
}

func tableToMedia(extractorName string, target extractor.Match, table *luaVM.LTable) (*media.Media, error) {
	title := tableString(table, "title")
	if title == "" {
		title = target.ID
	}
	var formats []media.Format
	if formatsValue := table.RawGetString("formats"); formatsValue.Type() == luaVM.LTTable {
		formatsTable := formatsValue.(*luaVM.LTable)
		formatsTable.ForEach(func(key, value luaVM.LValue) {
			entry, ok := value.(*luaVM.LTable)
			if !ok {
				return
			}
			streamURL := tableString(entry, "url")
			if streamURL == "" {
				return
			}
			formatID := tableString(entry, "id")
			if formatID == "" {
				formatID = fmt.Sprintf("f-%d", len(formats)+1)
			}
			protocol := media.NormalizeProtocol(tableString(entry, "protocol"))
			if protocol == "" {
				protocol = media.ProtocolHTTPS
			}
			container := media.NormalizeContainer(tableString(entry, "container"))
			formats = append(formats, media.Format{
				ID:        formatID,
				URL:       streamURL,
				Protocol:  protocol,
				Container: container,
			})
		})
	}
	if len(formats) == 0 {
		return nil, media.New(media.ErrNotFound, extractorName, target.URL, "Lua recipe returned no playable formats")
	}
	return &media.Media{
		SchemaVersion: media.SchemaVersion,
		ID:            target.ID,
		Extractor:     extractorName,
		WebURL:        target.URL,
		OriginalURL:   target.RawURL,
		Title:         title,
		Description:   tableString(table, "description"),
		Uploader:      tableString(table, "uploader"),
		LiveStatus:    media.LiveNotLive,
		Availability:  media.AvailabilityPublic,
		Formats:       formats,
		FetchedAt:     time.Now().UTC(),
	}, nil
}

func tableString(table *luaVM.LTable, key string) string {
	value := table.RawGetString(key)
	if value.Type() == luaVM.LTString {
		return value.String()
	}
	return ""
}

func goToLua(vm *luaVM.LState, value any) luaVM.LValue {
	switch typed := value.(type) {
	case nil:
		return luaVM.LNil
	case bool:
		return luaVM.LBool(typed)
	case string:
		return luaVM.LString(typed)
	case float64:
		return luaVM.LNumber(typed)
	case int64:
		return luaVM.LNumber(typed)
	case jsonNumber:
		if parsed, err := typed.Float64(); err == nil {
			return luaVM.LNumber(parsed)
		}
		return luaVM.LString(typed.String())
	case []any:
		table := vm.NewTable()
		for index, entry := range typed {
			vm.RawSetInt(table, index+1, goToLua(vm, entry))
		}
		return table
	case map[string]any:
		table := vm.NewTable()
		for key, entry := range typed {
			vm.SetField(table, key, goToLua(vm, entry))
		}
		return table
	default:
		return luaVM.LString(fmt.Sprint(typed))
	}
}

type jsonNumber interface {
	Float64() (float64, error)
	String() string
}
