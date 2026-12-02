package run

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/imagedata"
	"github.com/OXeu/shinona/internal/mcpconfig"
)

const (
	MaxImageBytes  = 4 << 20
	MaxImages      = 4
	MaxModelBytes  = 256
	ReadOnly       = "READ_ONLY"
	Workspace      = "WORKSPACE"
	PluginArrowJS  = "arrow_js"
	PluginA2A      = "a2a"
	PluginWebhook  = "webhook"
	PluginSchedule = "schedule"
	PluginNotify   = "notify"
)

var (
	BuiltinTools   = []string{"read", "write", "bash"}
	BuiltinPlugins = []string{PluginArrowJS, PluginA2A, PluginWebhook, PluginSchedule, PluginNotify}

	ErrImages     = errors.New("attach up to four PNG, JPEG, or WebP images totaling at most 4 MiB")
	ErrOptions    = errors.New("invalid composer options")
	ErrNotRunning = errors.New("the run is no longer accepting this action")
	ErrQueueFull  = errors.New("this session's prompt queue is full")
)

type Image struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Data      string `json:"data,omitempty"`
}

type Options struct {
	Model      string
	Permission string
	Thinking   string
	MCP        string   `json:",omitempty"` // Read selections saved by older versions.
	MCPServers []string `json:",omitempty"`
	ArrowJS    bool     `json:",omitzero"`

	SystemPrompt string   `json:"systemPrompt,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	CustomTools  bool     `json:"customTools,omitzero"`
	A2A          bool     `json:"a2a,omitzero"`
	Webhook      bool     `json:"webhook,omitzero"`
	Schedule     bool     `json:"schedule,omitzero"`
	Notify       bool     `json:"notify,omitzero"`
}

// NormalizeTools keeps supported tools in selection order, once per name.
func NormalizeTools(tools []string) []string {
	var normalized []string
	for _, tool := range tools {
		if slices.Contains(BuiltinTools, tool) && !slices.Contains(normalized, tool) {
			normalized = append(normalized, tool)
		}
	}
	return normalized
}

func ValidBuiltinTools(tools []string) bool {
	return len(NormalizeTools(tools)) == len(tools)
}

// ValidThinking reports whether the composer supports the given thinking level.
func ValidThinking(thinking string) bool {
	switch thinking {
	case "", "off", "minimal", "low", "medium", "high", "xhigh":
		return true
	default:
		return false
	}
}

func (o Options) SelectedMCPServers() []string {
	if o.MCPServers == nil && o.MCP != "" {
		return []string{o.MCP}
	}
	return o.MCPServers
}

type ComposerDefaults struct {
	Model      string `json:"model"`
	Permission string `json:"permission"`
	Thinking   string `json:"thinking"`
}

type Payload struct {
	Images  []Image        `json:"images,omitempty"`
	Options Options        `json:"options"`
	System  *SystemMessage `json:"system,omitempty"`
}

type RetryOptions struct {
	Selection *Options
	Model     string // Model-only override for clients that omit Selection.
}

func (o RetryOptions) Apply(previous Options) Options {
	if o.Selection != nil {
		return *o.Selection
	}
	previous.Model = cmp.Or(o.Model, previous.Model)
	return previous
}

type Result struct {
	Output           string
	Parts            []TurnPart
	AgentMessages    []byte // Adapter-encoded messages added after the turn's initial prompt.
	CompactedContext []byte // Optional model context through the completed turn.
	ContextTokens    int
	ContextWindow    int
	TokenUsage       *TokenUsage
}

// TurnPart is ordered display data produced by an agent during one turn.
type TurnPart struct {
	Kind            string `json:"kind"`
	Text            string `json:"text,omitempty"`
	Tool            string `json:"tool,omitempty"`
	Input           string `json:"input,omitempty"`
	Output          string `json:"output,omitempty"`
	Status          string `json:"status,omitempty"`
	EstimatedTokens int32  `json:"estimatedTokens,omitzero"`
}

func validatePrompt(prompt string, images []Image) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if (prompt == "" && len(images) == 0) || utf8.RuneCountInString(prompt) > MaxPromptCharacters {
		return "", ErrInvalidPrompt
	}
	if len(images) > MaxImages {
		return "", ErrImages
	}
	total := 0
	for _, image := range images {
		if len(image.Name) == 0 || utf8.RuneCountInString(image.Name) > 180 {
			return "", ErrImages
		}
		data := imagedata.DecodeAs(image.Data, image.MediaType, MaxImageBytes-total)
		if data == nil {
			return "", ErrImages
		}
		total += len(data)
	}
	return prompt, nil
}

func validOptions(option Options) bool {
	switch option.Permission {
	case "", ReadOnly, Workspace:
	default:
		return false
	}
	if !ValidThinking(option.Thinking) {
		return false
	}
	servers := option.SelectedMCPServers()
	if len(option.Model) > MaxModelBytes || (!option.CustomTools && option.Permission == ReadOnly && len(servers) > 0) {
		return false
	}
	if option.CustomTools && (!ValidBuiltinTools(option.Tools) || utf8.RuneCountInString(option.SystemPrompt) > 16_000) {
		return false
	}
	return mcpconfig.ValidSelection(servers)
}
