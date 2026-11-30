package sqlstore

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

func (r *ProjectStore) WorkspaceSelection(ctx context.Context, ownerID, sessionID string) (run.WorkspaceSelection, error) {
	var selection run.WorkspaceSelection
	err := r.read.WithContext(ctx).Model(&sessionRow{}).
		Select("agent_sessions.project_id, COALESCE(projects.workspace_root, '') AS root").
		Joins("LEFT JOIN projects ON projects.owner_id = agent_sessions.owner_id AND projects.id = agent_sessions.project_id").
		Where("agent_sessions.owner_id = ? AND agent_sessions.id = ? AND agent_sessions.archived_at IS NULL", ownerID, sessionID).
		Take(&selection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return run.WorkspaceSelection{}, run.ErrSession
	}
	return selection, err
}

func (r *ProjectStore) SetWorkspaceRoot(ctx context.Context, ownerID, sessionID, projectID, root string) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		current, err := sessionProject(lockRows(tx), ownerID, sessionID)
		if err != nil {
			return err
		}
		if current != projectID {
			return run.ErrWorkspaceBusy
		}
		if err := lockRows(tx).Select("id").Take(&projectRow{}, "owner_id = ? AND id = ?", ownerID, projectID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return run.ErrProject
			}
			return err
		}
		var value *string
		if root != "" {
			value = &root
		}
		return tx.Model(&projectRow{}).Where("owner_id = ? AND id = ?", ownerID, projectID).
			UpdateColumn("workspace_root", value).Error
	})
}
