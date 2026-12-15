package settings

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

//go:embed defaults.toml
var defaultsTOML []byte

// Layer identifies where a setting value comes from.
type Layer string

// Layers in increasing priority.
const (
	LayerDefault Layer = "default"
	LayerUser    Layer = "user"
	LayerProject Layer = "project"
)

func (l Layer) priority() int {
	switch l {
	case LayerUser:
		return 1
	case LayerProject:
		return 2
	default:
		return 0
	}
}

// Startup holds application start behavior.
type Startup struct {
	ReopenLastProject bool `toml:"reopenLastProject" json:"reopenLastProject"`
}

// Editor holds editor appearance and limits.
type Editor struct {
	FontFamily         string `toml:"fontFamily" json:"fontFamily"`
	FontSize           int    `toml:"fontSize" json:"fontSize"`
	TabSize            int    `toml:"tabSize" json:"tabSize"`
	SoftWrap           bool   `toml:"softWrap" json:"softWrap"`
	HighlightMatches   bool   `toml:"highlightMatches" json:"highlightMatches"`
	MaxHighlightSizeKB int    `toml:"maxHighlightSizeKB" json:"maxHighlightSizeKB"`
	MaxOpenSizeKB      int    `toml:"maxOpenSizeKB" json:"maxOpenSizeKB"`
}

// Go holds the Go SDK and build environment.
type Go struct {
	GOROOT string            `toml:"goroot" json:"goroot"`
	Env    map[string]string `toml:"env" json:"env"`
	Tags   []string          `toml:"tags" json:"tags"`
	GOOS   string            `toml:"goos" json:"goos"`
	GOARCH string            `toml:"goarch" json:"goarch"`
	CGO    string            `toml:"cgo" json:"cgo"`
	Vendor string            `toml:"vendor" json:"vendor"`
}

// Project holds project layout settings.
type Project struct {
	ContentRoots []string `toml:"contentRoots" json:"contentRoots"`
	Excludes     []string `toml:"excludes" json:"excludes"`
}

// Save holds actions run on save.
type Save struct {
	Format string `toml:"format" json:"format"`
}

// Markdown configures the Markdown preview.
type Markdown struct {
	PreviewMode string `toml:"previewMode" json:"previewMode"`
}

// JSON configures JSON formatting.
type JSON struct {
	FormatOnSave bool `toml:"formatOnSave" json:"formatOnSave"`
}

// YAML configures YAML formatting.
type YAML struct {
	FormatOnSave bool `toml:"formatOnSave" json:"formatOnSave"`
}

// Gopls configures the Go language server.
type Gopls struct {
	Enabled         bool           `toml:"enabled" json:"enabled"`
	Path            string         `toml:"path" json:"path"`
	UsePlaceholders bool           `toml:"usePlaceholders" json:"usePlaceholders"`
	Staticcheck     bool           `toml:"staticcheck" json:"staticcheck"`
	Settings        map[string]any `toml:"settings" json:"settings"`
}

// Run configures the Run tool window.
type Run struct {
	OutputLimitLines int `toml:"outputLimitLines" json:"outputLimitLines"`
}

// Debug configures the debugger (Delve).
type Debug struct {
	DlvPath        string `toml:"dlvPath" json:"dlvPath"`
	ShowTypes      bool   `toml:"showTypes" json:"showTypes"`
	ShowAddresses  bool   `toml:"showAddresses" json:"showAddresses"`
	ShowUnreadable bool   `toml:"showUnreadable" json:"showUnreadable"`
	InlineValues   bool   `toml:"inlineValues" json:"inlineValues"`
}

// Terminal configures the integrated terminal.
type Terminal struct {
	Shell            string `toml:"shell" json:"shell"`
	ShellIntegration bool   `toml:"shellIntegration" json:"shellIntegration"`
	FontSize         int    `toml:"fontSize" json:"fontSize"`
	Scrollback       int    `toml:"scrollback" json:"scrollback"`
}

// Git configures version control.
type Git struct {
	Path             string `toml:"path" json:"path"`
	PullRebase       bool   `toml:"pullRebase" json:"pullRebase"`
	AutoFetchMinutes int    `toml:"autoFetchMinutes" json:"autoFetchMinutes"`
}

// Lint configures golangci-lint.
type Lint struct {
	Enabled      bool     `toml:"enabled" json:"enabled"`
	OnSave       bool     `toml:"onSave" json:"onSave"`
	GolangciPath string   `toml:"golangciPath" json:"golangciPath"`
	Args         []string `toml:"args" json:"args"`
}

// AI configures coding agents and Goi's MCP server.
type AI struct {
	MCPServer    bool              `toml:"mcpServer" json:"mcpServer"`
	ClaudeIDE    bool              `toml:"claudeIde" json:"claudeIde"`
	GeminiIDE    bool              `toml:"geminiIde" json:"geminiIde"`
	ExternalMCP  bool              `toml:"externalMcp" json:"externalMcp"`
	MCPPort      int               `toml:"mcpPort" json:"mcpPort"`
	DefaultAgent string            `toml:"defaultAgent" json:"defaultAgent"`
	Agents       map[string]string `toml:"agents" json:"agents"`
	// TerminalAgents adds agent CLIs to the AI Agent terminals: id =
	// command line, with {mcpConfig} and {mcpUrl} placeholders.
	TerminalAgents map[string]string `toml:"terminalAgents" json:"terminalAgents"`
}

// UI holds theme and keymap selection.
type UI struct {
	Theme  string `toml:"theme" json:"theme"`
	Scheme string `toml:"scheme" json:"scheme"`
	Keymap string `toml:"keymap" json:"keymap"`
}

// Settings is the effective, merged configuration.
type Settings struct {
	Startup  Startup             `toml:"startup" json:"startup"`
	Editor   Editor              `toml:"editor" json:"editor"`
	Go       Go                  `toml:"go" json:"go"`
	Project  Project             `toml:"project" json:"project"`
	Save     Save                `toml:"save" json:"save"`
	Markdown Markdown            `toml:"markdown" json:"markdown"`
	JSON     JSON                `toml:"json" json:"json"`
	YAML     YAML                `toml:"yaml" json:"yaml"`
	Gopls    Gopls               `toml:"gopls" json:"gopls"`
	Run      Run                 `toml:"run" json:"run"`
	Debug    Debug               `toml:"debug" json:"debug"`
	Terminal Terminal            `toml:"terminal" json:"terminal"`
	Git      Git                 `toml:"git" json:"git"`
	Lint     Lint                `toml:"lint" json:"lint"`
	AI       AI                  `toml:"ai" json:"ai"`
	UI       UI                  `toml:"ui" json:"ui"`
	Keys     map[string][]string `toml:"keys" json:"keys"`

	// Extra holds the merged top-level sections the struct doesn't model:
	// the app pack's own (Pyi: [python]). Read them with Value.
	Extra map[string]any `toml:"-" json:"extra"`
}

// Value returns the effective value at a dotted key of a pack section
// ("python.interpreter"), or nil.
func (s Settings) Value(key string) any {
	var cur any = s.Extra
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

// String returns Value(key) as a string ("" when unset or not a string).
func (s Settings) String(key string) string {
	v, _ := s.Value(key).(string)
	return v
}

// modelled are the top-level keys of Settings' fields.
var modelled = func() map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeOf(Settings{})
	for i := range t.NumField() {
		if tag := t.Field(i).Tag.Get("toml"); tag != "" && tag != "-" {
			out[strings.Split(tag, ",")[0]] = true
		}
	}
	return out
}()

// extraSections returns the top-level sections of doc Settings doesn't
// model.
func extraSections(doc map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range doc {
		if !modelled[k] {
			out[k] = v
		}
	}
	return out
}

// ChangedEvent is the payload of events.TopicSettingsChanged.
type ChangedEvent struct {
	Layer     Layer    `json:"layer"`
	Effective Settings `json:"effective"`
}

// Provider is read/write access to layered settings.
type Provider interface {
	Effective() Settings
	Origin(key string) Layer
	Set(layer Layer, key string, value any) error
	Subscribe(fn func(Settings)) (cancel func())
}

// decode converts a merged generic document into Settings.
func decode(doc map[string]any) (Settings, error) {
	b, err := json.Marshal(doc)
	if err != nil {
		return Settings{}, fmt.Errorf("settings: encode: %w", err)
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return Settings{}, fmt.Errorf("settings: invalid value: %w", err)
	}
	s.Extra = extraSections(doc)
	if s.Go.Env == nil {
		s.Go.Env = map[string]string{}
	}
	if s.Keys == nil {
		s.Keys = map[string][]string{}
	}
	if s.Lint.Args == nil {
		s.Lint.Args = []string{}
	}
	if s.AI.Agents == nil {
		s.AI.Agents = map[string]string{}
	}
	if s.AI.TerminalAgents == nil {
		s.AI.TerminalAgents = map[string]string{}
	}
	if s.Gopls.Settings == nil {
		s.Gopls.Settings = map[string]any{}
	}
	return s, nil
}
