package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	cardBodyLimit = 1 << 20
	current       = "1.0"
	legacy        = "0.3"
	jsonRPC       = "JSONRPC"
	textPlain     = "text/plain"
)

type AgentCard struct {
	Name                 string                     `json:"name"`
	Description          string                     `json:"description"`
	URL                  string                     `json:"url,omitempty"`
	Version              string                     `json:"version"`
	ProtocolVersion      string                     `json:"protocolVersion,omitempty"`
	Provider             *AgentProvider             `json:"provider,omitempty"`
	Capabilities         AgentCapabilities          `json:"capabilities"`
	DefaultInputModes    []string                   `json:"defaultInputModes"`
	DefaultOutputModes   []string                   `json:"defaultOutputModes"`
	SupportedInterfaces  []AgentInterface           `json:"supportedInterfaces,omitempty"`
	AdditionalInterfaces []LegacyAgentInterface     `json:"additionalInterfaces,omitempty"`
	PreferredTransport   string                     `json:"preferredTransport,omitempty"`
	SecuritySchemes      map[string]json.RawMessage `json:"securitySchemes,omitempty"`
	SecurityRequirements []json.RawMessage          `json:"securityRequirements,omitempty"`
	Security             []map[string][]string      `json:"security,omitempty"`
	Skills               []AgentSkill               `json:"skills"`
}

type AgentInterface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion"`
}

type LegacyAgentInterface struct {
	URL       string `json:"url"`
	Transport string `json:"transport"`
}

type AgentProvider struct {
	Organization string `json:"organization"`
	URL          string `json:"url"`
}

type AgentCapabilities struct {
	Streaming bool `json:"streaming"`
}

type AgentSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
	InputModes  []string `json:"inputModes,omitempty"`
	OutputModes []string `json:"outputModes,omitempty"`
}

func BuildAgentCard(origin string, agent pinagent.Agent) AgentCard {
	_, endpoint := accessURLs(origin, agent.ID)
	description := agent.Description
	if strings.TrimSpace(description) == "" {
		description = "A Shinona Pin Agent that accepts messages."
	}
	return AgentCard{
		Name: agent.Name, Description: description, URL: endpoint, Version: "1.0.0",
		ProtocolVersion: legacy, PreferredTransport: jsonRPC,
		Provider:          &AgentProvider{Organization: "Shinona", URL: strings.TrimRight(origin, "/")},
		DefaultInputModes: []string{textPlain}, DefaultOutputModes: []string{textPlain},
		SupportedInterfaces: []AgentInterface{
			{URL: endpoint, ProtocolBinding: jsonRPC, ProtocolVersion: current},
			{URL: endpoint, ProtocolBinding: jsonRPC, ProtocolVersion: legacy},
		},
		SecuritySchemes: map[string]json.RawMessage{
			"bearer": json.RawMessage(`{"type":"http","scheme":"bearer","httpAuthSecurityScheme":{"scheme":"Bearer"}}`),
		},
		SecurityRequirements: []json.RawMessage{json.RawMessage(`{"schemes":{"bearer":{}}}`)},
		Security:             []map[string][]string{{"bearer": {}}},
		Skills:               []AgentSkill{{ID: "chat", Name: agent.Name, Description: description, Tags: []string{"pin-agent"}}},
	}
}

func (s *Service) FetchAgentCard(ctx context.Context, cardURL, authToken string) (AgentCard, string, error) {
	return s.fetchAgentCard(ctx, "", cardURL, authToken)
}

func (s *Service) fetchAgentCard(ctx context.Context, owner, cardURL, authToken string) (AgentCard, string, error) {
	allowPrivate := s.allowsPrivate(ctx, owner)
	base, err := s.endpointURL(strings.TrimSpace(cardURL), allowPrivate)
	if err != nil {
		return AgentCard{}, "", fmt.Errorf("agent card URL: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return AgentCard{}, "", fmt.Errorf("create agent card request: %w", err)
	}
	var card AgentCard
	if err := s.readRemoteJSON(req, allowPrivate, authToken, cardBodyLimit, &card); err != nil {
		return AgentCard{}, "", fmt.Errorf("fetch agent card: %w", err)
	}
	address := card.rpcEndpoint()
	if strings.TrimSpace(address) == "" {
		return AgentCard{}, "", fmt.Errorf("%w: agent card has no JSON-RPC endpoint", pinagent.ErrInvalid)
	}
	resolved, err := base.Parse(strings.TrimSpace(address))
	if err != nil {
		return AgentCard{}, "", fmt.Errorf("%w: malformed agent endpoint", pinagent.ErrInvalid)
	}
	endpoint, err := s.endpointURL(resolved.String(), allowPrivate)
	if err != nil {
		return AgentCard{}, "", fmt.Errorf("agent endpoint: %w", err)
	}
	return card, endpoint.String(), nil
}

func (c AgentCard) rpcEndpoint() string {
	var rpc, unspecified string
	for _, iface := range c.SupportedInterfaces {
		endpoint := strings.TrimSpace(iface.URL)
		if endpoint == "" {
			continue
		}
		jsonBinding := isJSONRPC(iface.ProtocolBinding)
		switch {
		case jsonBinding && iface.ProtocolVersion == current:
			return endpoint
		case jsonBinding && rpc == "":
			rpc = endpoint
		case iface.ProtocolBinding == "" && unspecified == "":
			unspecified = endpoint
		}
	}
	if rpc != "" {
		return rpc
	}
	if endpoint := strings.TrimSpace(c.URL); endpoint != "" && (c.PreferredTransport == "" || isJSONRPC(c.PreferredTransport)) {
		return endpoint
	}
	for _, iface := range c.AdditionalInterfaces {
		if endpoint := strings.TrimSpace(iface.URL); endpoint != "" && isJSONRPC(iface.Transport) {
			return endpoint
		}
	}
	return unspecified
}

func isJSONRPC(binding string) bool {
	return strings.EqualFold(strings.ReplaceAll(strings.TrimSpace(binding), "-", ""), jsonRPC)
}

func (s *Service) endpointURL(raw string, allowPrivate bool) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.User != nil ||
		(target.Scheme != "https" && target.Scheme != "http") {
		return nil, fmt.Errorf("%w: %w", pinagent.ErrInvalid, httpclient.ErrInvalidEndpoint)
	}
	if !allowPrivate {
		if err := httpclient.CheckEndpoint(raw); err != nil {
			return nil, fmt.Errorf("%w: %w", pinagent.ErrInvalid, err)
		}
	}
	return target, nil
}
