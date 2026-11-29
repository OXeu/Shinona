package sqlstore

import (
	"testing"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestConcurrentProjectSandboxBindingReturnsTheSameProvider(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "projects"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner")
	project := run.Project{ID: "project", OwnerID: "owner", Name: "Project"}
	if err := repo.Projects.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	type result struct {
		config run.ProjectSandboxConfig
		err    error
	}
	begin, results := make(chan struct{}), make(chan result, 2)
	for _, candidate := range []string{sandbox.ProviderE2B, sandbox.ProviderSSH} {
		go func() {
			<-begin
			config, err := repo.Projects.RememberProjectSandboxProvider(ctx, project.OwnerID, project.ID, candidate)
			results <- result{config, err}
		}()
	}
	close(begin)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.config.Provider == "" || first.config != second.config {
		t.Fatalf("provider bindings disagree: %+v, %+v", first, second)
	}
	stored, err := repo.Projects.ProjectSandboxConfig(ctx, project.OwnerID, project.ID)
	if err != nil || stored == nil || *stored != first.config {
		t.Fatalf("stored binding does not match the returned bindings: %+v, %v", stored, err)
	}
}
