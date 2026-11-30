// Package scfdispatch sends durable step events to Tencent Cloud SCF.
package scfdispatch

import (
	"errors"
	"net/http"
	"strings"
)

const (
	defaultEndpoint = "https://scf.tencentcloudapi.com"
	defaultRegion   = "ap-guangzhou"
)

type Config struct {
	FunctionName string
	Namespace    string
	Qualifier    string
	Region       string
	SecretID     string
	SecretKey    string
	SessionToken string
	Endpoint     string
	HTTPClient   *http.Client
}

type credentialEnv struct {
	idKey     string
	secret    string
	tokenKeys []string
}

var credentialEnvs = []credentialEnv{
	{
		idKey:     "SHINONA_SCF_SECRET_ID",
		secret:    "SHINONA_SCF_SECRET_KEY",
		tokenKeys: []string{"SHINONA_SCF_SESSION_TOKEN"},
	},
	{
		idKey:     "TENCENTCLOUD_SECRETID",
		secret:    "TENCENTCLOUD_SECRETKEY",
		tokenKeys: []string{"TENCENTCLOUD_SESSIONTOKEN", "TENCENTCLOUD_SESSION_TOKEN"},
	},
	{
		idKey:     "TENCENTCLOUD_SECRET_ID",
		secret:    "TENCENTCLOUD_SECRET_KEY",
		tokenKeys: []string{"TENCENTCLOUD_SESSION_TOKEN", "TENCENTCLOUD_SESSIONTOKEN"},
	},
	{
		idKey:  "TENCENT_SECRET_ID",
		secret: "TENCENT_SECRET_KEY",
	},
}

func ConfigFromEnv(lookup func(string) (string, bool)) Config {
	value := func(fallback string, keys ...string) string {
		for _, key := range keys {
			if raw, ok := lookup(key); ok && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
		return fallback
	}
	secretID, secretKey, sessionToken := resolveCredentials(value)
	return Config{
		FunctionName: value("", "SHINONA_SCF_STEP_FUNCTION"),
		Namespace:    value("default", "SHINONA_SCF_NAMESPACE"),
		Qualifier:    value("", "SHINONA_SCF_QUALIFIER"),
		Region:       value(defaultRegion, "SHINONA_SCF_REGION", "TENCENTCLOUD_REGION"),
		SecretID:     secretID,
		SecretKey:    secretKey,
		SessionToken: sessionToken,
		Endpoint:     value(defaultEndpoint, "SHINONA_SCF_ENDPOINT"),
	}
}

func resolveCredentials(value func(string, ...string) string) (string, string, string) {
	for _, group := range credentialEnvs {
		id := value("", group.idKey)
		key := value("", group.secret)
		if id == "" && key == "" {
			continue
		}
		var token string
		if len(group.tokenKeys) != 0 {
			token = value("", group.tokenKeys...)
		}
		return id, key, token
	}
	return "", "", ""
}

func (c Config) validate() error {
	var missing []string
	for _, entry := range []struct{ key, value string }{
		{"SHINONA_SCF_STEP_FUNCTION", c.FunctionName},
		{"SHINONA_SCF_SECRET_ID", c.SecretID},
		{"SHINONA_SCF_SECRET_KEY", c.SecretKey},
	} {
		if strings.TrimSpace(entry.value) == "" {
			missing = append(missing, entry.key)
		}
	}
	if len(missing) != 0 {
		return errors.New("missing SCF Invoke configuration: " + strings.Join(missing, ", "))
	}
	return nil
}
