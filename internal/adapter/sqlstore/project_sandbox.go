package sqlstore

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

type projectSandboxColumns struct {
	SSHServerID    *string `gorm:"column:ssh_server_id"`
	Provider       *string `gorm:"column:sandbox_provider"`
	Template       *string `gorm:"column:sandbox_template"`
	TimeoutSeconds *int    `gorm:"column:sandbox_timeout_seconds"`
	OnTimeout      *string `gorm:"column:sandbox_on_timeout"`
}

func (r *ProjectStore) ProjectSandboxConfig(ctx context.Context, ownerID, projectID string) (*run.ProjectSandboxConfig, error) {
	return readProjectSandboxConfig(r.read.WithContext(ctx), ownerID, projectID)
}

func readProjectSandboxConfig(db *gorm.DB, ownerID, projectID string) (*run.ProjectSandboxConfig, error) {
	var record projectSandboxColumns
	err := db.Table("projects").
		Select("ssh_server_id, sandbox_provider, sandbox_template, sandbox_timeout_seconds, sandbox_on_timeout").
		Take(&record, "owner_id = ? AND id = ?", ownerID, projectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return record.config(), nil
}

func (record projectSandboxColumns) config() *run.ProjectSandboxConfig {
	if record.SSHServerID == nil && record.Provider == nil && record.Template == nil &&
		record.TimeoutSeconds == nil && record.OnTimeout == nil {
		return nil
	}
	config := run.ProjectSandboxConfig{
		Provider:       derefString(record.Provider),
		Template:       derefString(record.Template),
		TimeoutSeconds: derefInt(record.TimeoutSeconds),
		OnTimeout:      derefString(record.OnTimeout),
	}
	if record.SSHServerID != nil {
		config.Provider = settings.SSHProviderName(*record.SSHServerID)
	}
	return &config
}

func (r *ProjectStore) SaveProjectSandboxConfig(ctx context.Context, ownerID, projectID string, config run.ProjectSandboxConfig) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		columns, err := projectSandboxUpdates(tx, ownerID, projectID, config)
		if err != nil {
			return err
		}
		return tx.Model(&projectRow{}).Where("owner_id = ? AND id = ?", ownerID, projectID).
			UpdateColumns(columns).Error
	})
}

func (r *ProjectStore) RememberProjectSandboxProvider(ctx context.Context, ownerID, projectID,
	provider string,
) (run.ProjectSandboxConfig, error) {
	var saved run.ProjectSandboxConfig
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		columns, err := projectSandboxUpdates(tx, ownerID, projectID, run.ProjectSandboxConfig{Provider: provider})
		if err != nil {
			return err
		}
		where := "owner_id = ? AND id = ? AND ssh_server_id IS NULL AND sandbox_provider IS NULL" +
			" AND sandbox_template IS NULL AND sandbox_timeout_seconds IS NULL AND sandbox_on_timeout IS NULL"
		if err := tx.Model(&projectRow{}).
			Where(where, ownerID, projectID).
			UpdateColumns(columns).Error; err != nil {
			return err
		}
		// Another transaction may have saved the binding first. A locking read
		// returns its row instead of this transaction's earlier snapshot.
		current, err := readProjectSandboxConfig(lockRows(tx), ownerID, projectID)
		if err != nil {
			return err
		}
		if current == nil {
			return run.ErrProject
		}
		saved = *current
		return nil
	})
	return saved, err
}

func projectSandboxUpdates(tx *gorm.DB, ownerID, projectID string, config run.ProjectSandboxConfig) (map[string]any, error) {
	var sshServerID *string
	provider := config.Provider
	if id, personal := settings.SSHProviderServerID(config.Provider); personal {
		provider = sandbox.ProviderSSH
		sshServerID = &id
	}
	if sshServerID != nil {
		if _, err := findSSHServer(tx.Select("id"), ownerID, *sshServerID); err != nil {
			return nil, err
		}
	}
	var project projectRow
	if err := lockRows(tx).Select("id").Take(&project, "owner_id = ? AND id = ?", ownerID, projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, run.ErrProject
		}
		return nil, err
	}
	return map[string]any{
		"ssh_server_id":           sshServerID,
		"sandbox_provider":        provider,
		"sandbox_template":        config.Template,
		"sandbox_timeout_seconds": config.TimeoutSeconds,
		"sandbox_on_timeout":      config.OnTimeout,
	}, nil
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefInt(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
