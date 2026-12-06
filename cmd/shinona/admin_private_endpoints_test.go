package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/settings"
)

const adminPrivateEndpointsEnv = "SHINONA_ALLOW_ADMIN_PRIVATE_ENDPOINTS"

type adminPrivateEndpointRepo struct {
	*sqlstore.SettingsStore
	lookups atomic.Int64
	err     error
}

func (r *adminPrivateEndpointRepo) IsActiveAdmin(ctx context.Context, owner string) (bool, error) {
	r.lookups.Add(1)
	if r.err != nil {
		return true, r.err
	}
	return r.SettingsStore.IsActiveAdmin(ctx, owner)
}

func adminPrivateEndpointsTestApp(t *testing.T, startup string) (*runtime, *sqlstore.Database, *adminPrivateEndpointRepo) {
	t.Helper()
	if startup == "" {
		unsetTestEnv(t, adminPrivateEndpointsEnv)
	} else {
		t.Setenv(adminPrivateEndpointsEnv, startup)
	}
	t.Setenv("SHINONA_TRUSTED_MODEL_ORIGINS", "")
	t.Setenv("SHINONA_TRUSTED_SSH_ADDRESSES", "")
	ctx := t.Context()
	db, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, id := range []string{"admin", "member", "disabled"} {
		identity := auth.Identity{Issuer: "https://fixture.example.test", Subject: id, Email: id + "@example.test"}
		if _, err := db.Accounts.OAuthUser(ctx, identity, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Accounts.SetAdmin(ctx, "admin", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Accounts.SetAccountAccess(ctx, "admin", "disabled", auth.AccountAccess{
		Admin: new(true), Disabled: new(true),
	}); err != nil {
		t.Fatal(err)
	}
	repo := &adminPrivateEndpointRepo{SettingsStore: db.Settings}
	app, err := newRuntime(ctx, repo, db.E2B, nil, run.DefaultWorkspaceTimeouts().Cleanup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app, db, repo
}

func setAdminPrivateEndpoints(t *testing.T, app *runtime, value string) {
	t.Helper()
	if _, err := app.Update(t.Context(), []settings.Change{{Key: settings.AllowAdminPrivateEndpoints, Value: new(value)}}); err != nil {
		t.Fatal(err)
	}
}

func assertAdminPrivateEndpointsError(t *testing.T, err error, code string) {
	t.Helper()
	if invalid, ok := errors.AsType[*settings.ValidationError](err); !ok || invalid.Code != code {
		t.Fatalf("validation error = %v, want %s", err, code)
	}
}

func assertAdminPrivateEndpointsField(t *testing.T, app *runtime, want string, overridden bool) {
	t.Helper()
	fields := app.Fields()
	i := slices.IndexFunc(fields, func(field settings.Field) bool {
		return field.Key == string(settings.AllowAdminPrivateEndpoints)
	})
	if i < 0 {
		t.Fatal("missing allowAdminPrivateEndpoints field")
	}
	field := fields[i]
	if field.Value == nil || *field.Value != want || field.Overridden != overridden ||
		app.AllowAdminPrivateEndpoints() != (want == "true") {
		t.Fatalf("unexpected private endpoints setting: %+v, want %q (overridden=%t)", field, want, overridden)
	}
}

func TestAdminPrivateEndpointsSetting(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		app, _, _ := adminPrivateEndpointsTestApp(t, "")
		assertAdminPrivateEndpointsField(t, app, "false", false)
	})
	t.Run("startup and overrides", func(t *testing.T) {
		app, db, _ := adminPrivateEndpointsTestApp(t, "true")
		assertAdminPrivateEndpointsField(t, app, "true", false)
		ctx := auth.WithUser(t.Context(), auth.User{ID: "admin", Admin: true})
		service := run.NewService(db.RunStores(), app.ResolveForAccount, newUUIDString, &run.Controls{},
			app.ProjectTargets, run.DefaultWorkspaceTimeouts())
		api := gin.New()
		rest.Register(api.Group(rest.Prefix), service, app.restSettings(), slog.New(slog.DiscardHandler), rest.DefaultConfig())
		for _, tc := range []struct {
			input      *string
			want       string
			overridden bool
			code       string
		}{
			{new("invalid"), "true", false, "INVALID_SETTING_VALUE"},
			{new("false"), "false", true, ""},
			{new("true"), "true", true, ""},
			{new(" FALSE "), "false", true, ""},
			{nil, "true", false, ""},
		} {
			body := map[string]any{"changes": []settings.Change{{Key: settings.AllowAdminPrivateEndpoints, Value: tc.input}}}
			response := performREST(t, api, ctx, http.MethodPatch, "/settings/application", body)
			if tc.code != "" {
				if response.Header().Get("X-Shinona-Error-Code") != tc.code {
					t.Fatalf("invalid boolean response: %d %s", response.Code, response.Body)
				}
			} else if response.Code != http.StatusOK {
				t.Fatalf("update private endpoints setting: %d %s", response.Code, response.Body)
			}
			assertAdminPrivateEndpointsField(t, app, tc.want, tc.overridden)
		}
	})
}

func TestAdminPrivateEndpointsOwnerPolicy(t *testing.T) {
	app, _, repo := adminPrivateEndpointsTestApp(t, "false")
	ctx := t.Context()
	admin := auth.WithUser(ctx, auth.User{ID: "admin", Admin: true})
	member := auth.WithUser(ctx, auth.User{ID: "member"})
	disabled := auth.WithUser(ctx, auth.User{ID: "disabled", Admin: true, Disabled: true})
	for _, enabled := range []bool{false, true} {
		if enabled {
			setAdminPrivateEndpoints(t, app, "true")
		}
		for _, tc := range []struct {
			name    string
			ctx     context.Context
			owner   string
			allowed bool
			lookup  bool
		}{
			{"empty owner", admin, "", false, false},
			{"request admin", admin, "admin", true, false},
			{"request member", member, "member", false, false},
			{"request disabled admin", disabled, "disabled", false, false},
			{"background admin", ctx, "admin", true, true},
			{"background member", ctx, "member", false, true},
			{"background disabled admin", ctx, "disabled", false, true},
			{"unknown owner", ctx, "unknown", false, true},
			{"different request owner", member, "admin", true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := repo.lookups.Load()
				want := enabled && tc.allowed
				if got := app.allowPrivateEndpoints(tc.ctx, tc.owner); got != want {
					t.Fatalf("enabled=%t: allowPrivateEndpoints(%s) = %t, want %t", enabled, tc.owner, got, want)
				}
				var wantQueries int64
				if enabled && tc.lookup {
					wantQueries = 1
				}
				if queries := repo.lookups.Load() - before; queries != wantQueries {
					t.Fatalf("enabled=%t: admin lookups = %d, want %d", enabled, queries, wantQueries)
				}
			})
		}
	}
	repo.err = errors.New("admin lookup failed")
	if app.allowPrivateEndpoints(ctx, "admin") {
		t.Fatal("admin lookup error allowed private endpoints")
	}
}

func TestAdminPrivateEndpointsMCP(t *testing.T) {
	app, _, _ := adminPrivateEndpointsTestApp(t, "true")
	ctx := t.Context()
	admin := auth.WithUser(ctx, auth.User{ID: "admin", Admin: true})
	member := auth.WithUser(ctx, auth.User{ID: "member"})
	input := settings.MCPServerInput{Name: "private", URL: "https://10.0.0.30/mcp"}
	if _, err := app.SaveMCPServer(admin, input); err != nil {
		t.Fatal(err)
	}
	if server, ok, err := app.lookupMCP(ctx, "admin", input.Name); err != nil || !ok || server.URL != input.URL {
		t.Fatalf("admin MCP lookup: ok=%t, err=%v", ok, err)
	}
	_, err := app.SaveMCPServer(member, input)
	assertAdminPrivateEndpointsError(t, err, "PRIVATE_ENDPOINT")

	if app.mcpRuntime.directClient == nil || app.mcpRuntime.directClient == app.mcpRuntime.client ||
		app.modelRuntime.directClient != app.mcpRuntime.directClient {
		t.Fatal("missing shared direct HTTP client")
	}
	// Stub both transports so selecting the client never makes a network request.
	var direct, public atomic.Int64
	failure := errors.New("fixture transport stops request")
	app.mcpRuntime.directClient.Transport = modelTransport(func(*http.Request) (*http.Response, error) {
		direct.Add(1)
		return nil, failure
	})
	app.mcpRuntime.client.Transport = modelTransport(func(*http.Request) (*http.Response, error) {
		public.Add(1)
		return nil, failure
	})
	open := func() {
		t.Helper()
		servers, err := app.tools(ctx, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if _, closeTools, err := servers.Open(ctx, "admin", []string{input.Name}); err == nil {
			_ = closeTools()
			t.Fatal("expected the fixture transport to stop the MCP request")
		}
	}
	open()
	if direct.Load() == 0 || public.Load() != 0 {
		t.Fatal("admin MCP tools did not select the direct client")
	}
	setAdminPrivateEndpoints(t, app, "false")
	if _, ok, err := app.lookupMCP(ctx, "admin", input.Name); err != nil || ok {
		t.Fatalf("disabled private MCP lookup: ok=%t, err=%v", ok, err)
	}
	input.PreviousName = new(input.Name)
	_, err = app.SaveMCPServer(admin, input)
	assertAdminPrivateEndpointsError(t, err, "PRIVATE_ENDPOINT")
	before := direct.Load()
	open()
	if public.Load() == 0 || direct.Load() != before {
		t.Fatal("MCP tools did not return to the public client")
	}
}

func TestAdminPrivateEndpointsModel(t *testing.T) {
	app, _, _ := adminPrivateEndpointsTestApp(t, "true")
	ctx := t.Context()
	admin := auth.WithUser(ctx, auth.User{ID: "admin", Admin: true})
	member := auth.WithUser(ctx, auth.User{ID: "member"})
	changes := []settings.Change{
		{Key: settings.ModelBaseURL, Value: new("https://10.0.0.30/v1")},
		{Key: settings.ModelID, Value: new("test-model")},
		{Key: settings.ModelAPIKey, Value: new("test-key")},
	}
	if _, err := app.UpdateModelSettings(admin, changes); err != nil {
		t.Fatal(err)
	}
	// Populate the endpoint cache before testing revocation.
	if _, endpoint, err := app.load(ctx, "admin"); err != nil || endpoint == nil {
		t.Fatalf("load admin model endpoint: %v", err)
	}
	if err := app.modelRuntime.validateAgent(ctx, "admin"); err != nil {
		t.Fatal(err)
	}
	_, err := app.UpdateModelSettings(member, changes)
	assertAdminPrivateEndpointsError(t, err, "PRIVATE_ENDPOINT")
	setAdminPrivateEndpoints(t, app, "false")
	assertAdminPrivateEndpointsError(t, app.modelRuntime.validateAgent(ctx, "admin"), "PRIVATE_ENDPOINT")
}

func TestAdminPrivateEndpointsSSH(t *testing.T) {
	app, _, _ := adminPrivateEndpointsTestApp(t, "true")
	ctx := t.Context()
	admin := auth.WithUser(ctx, auth.User{ID: "admin", Admin: true})
	member := auth.WithUser(ctx, auth.User{ID: "member"})
	hostKey, key := sshTestKey(t)
	server := settings.SSHServer{
		Name: "Private", Address: "10.0.0.30:22", User: "worker",
		HostFingerprint: ssh.FingerprintSHA256(hostKey.PublicKey()), PrivateKey: key,
	}
	saved, err := app.SaveSSHServer(admin, server)
	if err != nil {
		t.Fatal(err)
	}
	name := settings.SSHProviderName(saved.ID)
	if target, err := app.ResolveForAccount(ctx, "admin", name); err != nil || target.Provider == nil {
		t.Fatalf("resolve admin SSH provider: %v", err)
	}
	_, err = app.SaveSSHServer(member, server)
	assertAdminPrivateEndpointsError(t, err, "SSH_PRIVATE_ADDRESS")
	setAdminPrivateEndpoints(t, app, "false")
	_, err = app.ResolveForAccount(ctx, "admin", name)
	assertAdminPrivateEndpointsError(t, err, "SSH_PRIVATE_ADDRESS")
}

func TestAdminPrivateEndpointsPinAgentServices(t *testing.T) {
	app, db, _ := adminPrivateEndpointsTestApp(t, "true")
	ctx := t.Context()
	pins := app.pinAgentServices(ctx, db.PinAgents, nil, slog.New(slog.DiscardHandler))
	for _, service := range []struct {
		name  string
		allow func(context.Context, string) bool
	}{
		{"A2A", pins.A2A.AllowPrivateForOwner},
		{"Notify", pins.Notifications.AllowPrivateForOwner},
		{"ChatOps", pins.ChatOps.AllowPrivateForOwner},
	} {
		t.Run(service.name, func(t *testing.T) {
			if service.allow == nil {
				t.Fatal("missing endpoint policy hook")
			}
			setAdminPrivateEndpoints(t, app, "true")
			if !service.allow(ctx, "admin") || service.allow(ctx, "member") || service.allow(ctx, "disabled") {
				t.Fatal("service did not enforce the owner policy")
			}
			setAdminPrivateEndpoints(t, app, "false")
			if service.allow(ctx, "admin") {
				t.Fatal("service did not observe the disabled setting")
			}
		})
	}
}
