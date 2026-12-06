package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/adapter/pigo"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/responsecache"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/settings"
)

const modelEndpointCacheSize = 128

type modelRuntime struct {
	repo         settings.ModelRepository
	client       *http.Client
	directClient *http.Client
	allowPrivate func(context.Context, string) bool
	policy       httpclient.ModelPolicy
	cache        *responsecache.Cache[string, modelEndpoint]
	owners       keylock.Locks[string]
	mcp          *mcpRuntime
	plugins      pigo.PluginToolSource
}

type modelEndpoint struct {
	base         string
	key          string
	allowPrivate bool
	endpoint     *pigo.Endpoint
}

func newModelRuntime(repo settings.ModelRepository, policy httpclient.ModelPolicy, mcpSettings *mcpRuntime) *modelRuntime {
	return &modelRuntime{
		repo: repo, client: policy.Client(), policy: policy, mcp: mcpSettings,
		cache: responsecache.New[string, modelEndpoint](modelEndpointCacheSize, modelEndpointCacheSize),
	}
}

func (m *modelRuntime) allowsPrivate(ctx context.Context, owner string) bool {
	return owner != "" && m.allowPrivate != nil && m.allowPrivate(ctx, owner)
}

func (m *modelRuntime) settings(ctx context.Context, owner string) (settings.Values, error) {
	if owner == "" {
		return nil, errors.New("model settings require an authenticated account")
	}
	return m.repo.ModelSettings(ctx, owner)
}

func (m *modelRuntime) load(ctx context.Context, owner string) (settings.Values, *pigo.Endpoint, error) {
	release, err := m.owners.Acquire(ctx, owner, true)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	values, endpoint, found, err := m.loadCached(ctx, owner)
	if err != nil || found {
		return values, endpoint, err
	}
	release()

	release, err = m.owners.Acquire(ctx, owner, false)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	// Settings or the cache may have changed while acquiring the write lock.
	values, endpoint, found, err = m.loadCached(ctx, owner)
	if err != nil || found {
		return values, endpoint, err
	}
	base, key := values[settings.ModelBaseURL], values[settings.ModelAPIKey]
	allowPrivate := m.allowsPrivate(ctx, owner)
	endpoint, err = m.endpoint(base, key, allowPrivate)
	if err != nil {
		return nil, nil, err
	}
	m.cache.Put(owner, modelEndpoint{base: base, key: key, allowPrivate: allowPrivate, endpoint: endpoint}, 1)
	return values, endpoint, nil
}

func (m *modelRuntime) loadCached(ctx context.Context, owner string) (settings.Values, *pigo.Endpoint, bool, error) {
	values, err := m.settings(ctx, owner)
	if err != nil {
		return nil, nil, false, err
	}
	base, key := values[settings.ModelBaseURL], values[settings.ModelAPIKey]
	if base == "" {
		return values, nil, true, nil
	}
	allowPrivate := m.allowsPrivate(ctx, owner)
	cached, ok := m.cache.Get(owner)
	if ok && cached.base == base && cached.key == key && cached.allowPrivate == allowPrivate {
		return values, cached.endpoint, true, nil
	}
	return values, nil, false, nil
}

func (m *modelRuntime) endpoint(base, key string, allowPrivate bool) (*pigo.Endpoint, error) {
	client := m.client
	if allowPrivate && m.directClient != nil {
		client = m.directClient
	}
	endpoint, err := pigo.NewEndpoint(base, key, client)
	if err != nil {
		return nil, settings.Invalid("INVALID_MODEL_BASE_URL", err.Error())
	}
	if allowPrivate {
		err = httpclient.CheckURL(base)
	} else {
		err = m.policy.CheckEndpoint(base)
	}
	if err != nil {
		return nil, settings.Invalid("PRIVATE_ENDPOINT", err.Error())
	}
	return endpoint, nil
}

func (m *modelRuntime) ModelFields(ctx context.Context) ([]settings.Field, error) {
	values, err := m.settings(ctx, auth.CurrentUser(ctx).ID)
	if err != nil {
		return nil, err
	}
	return settings.ModelFields(values), nil
}

func (m *modelRuntime) UpdateModelSettings(ctx context.Context, changes []settings.Change) ([]settings.Field, error) {
	owner := auth.CurrentUser(ctx).ID
	release, err := m.owners.Acquire(ctx, owner, false)
	if err != nil {
		return nil, err
	}
	defer release()
	previous, err := m.settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	next, err := settings.ApplyModel(previous, changes)
	if err != nil {
		return nil, err
	}
	base := next[settings.ModelBaseURL]
	if !sameModelBase(base, previous[settings.ModelBaseURL]) && !slices.ContainsFunc(changes, func(change settings.Change) bool {
		return change.Key == settings.ModelAPIKey
	}) {
		delete(next, settings.ModelAPIKey)
	}
	if base != "" {
		if _, err := m.endpoint(base, next[settings.ModelAPIKey], m.allowsPrivate(ctx, owner)); err != nil {
			return nil, err
		}
	}
	if err := m.repo.SaveModelSettings(ctx, owner, next); err != nil {
		return nil, err
	}
	m.cache.Delete(owner)
	return settings.ModelFields(next), nil
}

func (m *modelRuntime) resolveAgent(ctx context.Context, owner string) (run.Agent, error) {
	values, endpoint, err := m.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	if err := checkModelConfig(values, endpoint); err != nil {
		return nil, err
	}
	tools, err := m.mcp.tools(ctx, owner)
	if err != nil {
		return nil, err
	}
	return pigo.New(endpoint, values[settings.ModelID], tools).WithPluginTools(m.plugins), nil
}

func (m *modelRuntime) validateAgent(ctx context.Context, owner string) error {
	values, endpoint, found, err := m.loadCached(ctx, owner)
	if err != nil {
		return err
	}
	if !found {
		endpoint, err = m.endpoint(values[settings.ModelBaseURL], values[settings.ModelAPIKey], m.allowsPrivate(ctx, owner))
		if err != nil {
			return err
		}
	}
	return checkModelConfig(values, endpoint)
}

func checkModelConfig(values settings.Values, endpoint *pigo.Endpoint) error {
	if endpoint == nil || values[settings.ModelID] == "" || values[settings.ModelAPIKey] == "" {
		return run.ErrModelConfig
	}
	return nil
}

func (m *modelRuntime) ComposerOptions(ctx context.Context) (rest.ComposerOptions, error) {
	owner := auth.CurrentUser(ctx).ID
	values, endpoint, err := m.load(ctx, owner)
	if err != nil {
		return rest.ComposerOptions{}, err
	}
	tools, err := m.mcp.tools(ctx, owner)
	if err != nil {
		return rest.ComposerOptions{}, err
	}
	names, err := tools.Names(ctx, owner)
	if err != nil {
		return rest.ComposerOptions{}, err
	}
	options := rest.ComposerOptions{
		Models: []rest.ModelInfo{}, MCPServers: names,
	}
	if endpoint == nil {
		return options, nil
	}
	models, loading := endpoint.CachedCatalog()
	options.ModelsLoading = loading
	options.Models = modelInfos(models)
	id := values[settings.ModelID]
	options.DefaultModel = id
	if id != "" {
		window := int32(min(math.MaxInt32, max(0, endpoint.Model(id).ContextWindow)))
		for i, model := range options.Models {
			if model.ID == id {
				options.Models[i].ContextWindow = window
				return options, nil
			}
		}
		options.Models = append([]rest.ModelInfo{{ID: id, ContextWindow: window}}, options.Models...)
	}
	return options, nil
}

func (m *modelRuntime) FetchModels(ctx context.Context, base, key *string) ([]rest.ModelInfo, error) {
	owner := auth.CurrentUser(ctx).ID
	values, endpoint, err := m.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	savedBase, savedKey := values[settings.ModelBaseURL], values[settings.ModelAPIKey]
	target := savedBase
	if base != nil {
		target = strings.TrimSpace(*base)
	}
	token := ""
	if key != nil {
		token = strings.TrimSpace(*key)
	} else if sameModelBase(target, savedBase) {
		token = savedKey
	}
	if endpoint == nil || !sameModelBase(target, savedBase) || token != savedKey {
		endpoint, err = m.endpoint(target, token, m.allowsPrivate(ctx, owner))
		if err != nil {
			return nil, err
		}
	}
	models, err := endpoint.Catalog(ctx, true)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("fetch model catalog: %w", err)
	}
	return modelInfos(models), nil
}

func sameModelBase(a, b string) bool {
	return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

func modelInfos(models []pigo.ModelInfo) []rest.ModelInfo {
	result := make([]rest.ModelInfo, len(models))
	for i, model := range models {
		result[i] = rest.ModelInfo{ID: model.ID, ContextWindow: model.ContextWindow}
	}
	return result
}
