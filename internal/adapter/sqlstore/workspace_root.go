package sqlstore

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/run"
)

type workspaceRootRow struct {
	OwnerID   string `gorm:"primaryKey;not null"`
	ProjectID string `gorm:"primaryKey;not null"`
	Root      string `gorm:"not null"`
}

func (workspaceRootRow) TableName() string { return "project_workspace_roots" }

func (r *ProjectStore) WorkspaceSelection(ctx context.Context, ownerID, sessionID string) (run.WorkspaceSelection, error) {
	var selection run.WorkspaceSelection
	err := r.read.WithContext(ctx).Model(&sessionRow{}).
		Select("agent_sessions.project_id, COALESCE(roots.root, '') AS root").
		Joins("LEFT JOIN project_workspace_roots AS roots ON roots.owner_id = agent_sessions.owner_id AND roots.project_id = agent_sessions.project_id").
		Where("agent_sessions.owner_id = ? AND agent_sessions.id = ? AND agent_sessions.archived_at IS NULL", ownerID, sessionID).
		Take(&selection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return run.WorkspaceSelection{}, run.ErrSession
	}
	return selection, err
}

func (r *ProjectStore) SetWorkspaceRoot(ctx context.Context, ownerID, sessionID, projectID, root string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := sessionProject(tx, ownerID, sessionID)
		if err != nil {
			return err
		}
		if current != projectID {
			return run.ErrWorkspaceBusy
		}
		if root == "" {
			return tx.Delete(&workspaceRootRow{}, "owner_id = ? AND project_id = ?", ownerID, projectID).Error
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "owner_id"}, {Name: "project_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"root"}),
		}).Create(&workspaceRootRow{OwnerID: ownerID, ProjectID: projectID, Root: root}).Error
	})
}
