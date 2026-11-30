package main

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/adapter/scfdispatch"
)

type processRole string

const (
	roleAll  processRole = "all"
	roleAPI  processRole = "api"
	roleStep processRole = "step"
)

func configuredRole(e environment) (processRole, error) {
	role := processRole(strings.TrimSpace(e.value("SHINONA_ROLE", string(roleAll))))
	switch role {
	case roleAll, roleAPI, roleStep:
		return role, nil
	default:
		return "", errors.New("SHINONA_ROLE must be all, api, or step")
	}
}

type stepSettings struct {
	leaseTTL     time.Duration
	budget       time.Duration
	budgetPinned bool
}

func configuredSteps(e environment, role processRole) (stepSettings, error) {
	settings := stepSettings{leaseTTL: 45 * time.Second}
	if role == roleStep {
		settings.budget = 240 * time.Second
	}
	if value, ok := e.lookup("SHINONA_STEP_LEASE_TTL"); ok {
		ttl, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || ttl <= 0 {
			return stepSettings{}, errors.New("SHINONA_STEP_LEASE_TTL must be a positive duration")
		}
		settings.leaseTTL = ttl
	}
	if value, ok := e.lookup("SHINONA_STEP_BUDGET"); ok {
		budget, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || budget < 0 {
			return stepSettings{}, errors.New("SHINONA_STEP_BUDGET must be a nonnegative duration")
		}
		settings.budget, settings.budgetPinned = budget, true
	}
	return settings, nil
}

func configuredSCFDispatcher(e environment) (*scfdispatch.Dispatcher, error) {
	return scfdispatch.New(scfdispatch.ConfigFromEnv(e.lookup))
}

func scfRuntimeOrigin(e environment) (string, error) {
	address := strings.TrimSpace(e.value("SCF_RUNTIME_API", ""))
	if address == "" {
		return "", errors.New("SCF_RUNTIME_API is required for scf-step")
	}
	if ip := net.ParseIP(address); ip != nil && strings.Contains(address, ":") {
		address = "[" + address + "]"
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	origin, err := url.Parse(address)
	if err != nil || origin.Scheme != "http" || origin.Hostname() == "" || origin.User != nil ||
		(origin.EscapedPath() != "" && origin.EscapedPath() != "/") || origin.RawQuery != "" ||
		origin.ForceQuery || origin.Fragment != "" {
		return "", errors.New("SCF_RUNTIME_API must name an HTTP host, optionally with a port")
	}
	port := origin.Port()
	if port == "" {
		port = strings.TrimSpace(e.value("SCF_RUNTIME_API_PORT", ""))
	}
	if port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return "", errors.New("SCF_RUNTIME_API and SCF_RUNTIME_API_PORT must specify a valid port")
		}
		origin.Host = net.JoinHostPort(origin.Hostname(), port)
	}
	return "http://" + origin.Host, nil
}
