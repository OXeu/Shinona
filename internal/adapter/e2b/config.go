package e2b

import (
	"errors"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	sdk "github.com/eric642/e2b-go-sdk"
)

type Config struct {
	APIKey         string
	Template       string
	BaseURL        string
	ProxyURL       string
	Domain         string
	Timeout        time.Duration
	OnTimeout      string
	APIVersion     string
	WorkspaceUser  string
	WorkDirectory  string
	CleanupTimeout time.Duration
	// Share leases when rebuilding this provider after a settings change.
	ProjectLeases *ProjectLeases
}

func (config Config) validate(store WorkspaceStore) error {
	if strings.EqualFold(os.Getenv("E2B_DEBUG"), "true") {
		return errors.New("E2B_DEBUG must be unset for sandbox provisioning")
	}
	if config.APIKey == "" {
		return errors.New("E2B requires an API key")
	}
	if store == nil {
		return errors.New("E2B requires a project workspace store")
	}
	switch config.APIVersion {
	case "", "auto", "v1", "v2":
	default:
		return errors.New("E2B API version must be auto, v1, or v2")
	}
	if !validWorkspaceUser(config.WorkspaceUser) {
		return errors.New("E2B workspace user must be a user name")
	}
	if config.WorkDirectory != "" && (!path.IsAbs(config.WorkDirectory) || strings.ContainsRune(config.WorkDirectory, 0)) {
		return errors.New("E2B work directory must be an absolute path")
	}
	if config.CleanupTimeout < 0 {
		return errors.New("E2B cleanup timeout must be positive")
	}
	return nil
}

func (config *Config) endpoints() (string, string, error) {
	scheme := "https"
	if config.BaseURL != "" {
		endpoint, err := parseEndpoint(config.BaseURL)
		if err != nil {
			return "", "", err
		}
		scheme = endpoint.Scheme
		if config.Domain == "" {
			config.Domain = strings.TrimPrefix(endpoint.Hostname(), "api.")
		}
	}
	if config.ProxyURL != "" {
		if _, err := parseEndpoint(config.ProxyURL); err != nil {
			return "", "", err
		}
	}
	if config.Domain == "" {
		config.Domain = sdk.DefaultDomain
	}
	apiURL := config.BaseURL
	if apiURL == "" {
		apiURL = "https://api." + config.Domain
		parsed, err := parseEndpoint(apiURL)
		if err != nil || parsed.Host != "api."+config.Domain {
			return "", "", errors.New("E2B domain must be a hostname")
		}
	}
	return apiURL, scheme, nil
}

func validWorkspaceUser(user string) bool {
	return len(user) <= 255 && !strings.ContainsAny(user, ":/ \t\r\n\x00")
}

func parseEndpoint(value string) (*url.URL, error) {
	endpoint, err := url.Parse(value)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery ||
		endpoint.Fragment != "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, errors.New("E2B endpoints must be HTTP(S) base URLs without credentials, query, or fragment")
	}
	return endpoint, nil
}
