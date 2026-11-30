package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

type projectLockRow struct {
	OwnerID   string `gorm:"primaryKey"`
	ProjectID string `gorm:"primaryKey"`
	LockOwner string
	ExpiresAt time.Time
}

func (projectLockRow) TableName() string { return "project_locks" }

// Claims and workspace changes share a short transaction on the project row.
// After waiting for that row, read committed sees the preceding transaction.
func (p pools) coordinationTransaction(ctx context.Context, apply func(*gorm.DB) error) error {
	if engineOf(p.db) == engineSQLite {
		return p.transaction(ctx, apply)
	}
	return p.transaction(ctx, apply, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func lockProject(tx *gorm.DB, ownerID, projectID string) error {
	var project projectRow
	err := lockRows(tx.Select("id")).Take(&project, "owner_id = ? AND id = ?", ownerID, projectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return run.ErrProject
	}
	return err
}

func (r *ProjectStore) AcquireProjectLock(ctx context.Context, ownerID, projectID, lockOwner string,
	now time.Time, ttl time.Duration,
) (bool, error) {
	acquired := false
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		acquired = false
		if err := lockProject(tx, ownerID, projectID); err != nil {
			return err
		}
		var busy bool
		err := tx.Raw(`SELECT EXISTS (
			SELECT 1 FROM project_locks WHERE owner_id = ? AND project_id = ? AND expires_at > ?
			UNION ALL
			SELECT 1 FROM agent_sessions AS s JOIN runs AS r ON r.session_id = s.id AND r.owner_id = s.owner_id
			WHERE s.owner_id = ? AND s.project_id = ? AND r.status = 'RUNNING' AND r.reverted_at IS NULL
		)`, ownerID, projectID, now, ownerID, projectID).Row().Scan(&busy)
		if err != nil || busy {
			return err
		}
		if err := projectLockScope(tx, ownerID, projectID).Where("expires_at <= ?", now).Delete(&projectLockRow{}).Error; err != nil {
			return err
		}
		record := projectLockRow{OwnerID: ownerID, ProjectID: projectID, LockOwner: lockOwner, ExpiresAt: now.Add(ttl)}
		err = tx.Create(&record).Error
		acquired = err == nil
		return err
	})
	return acquired && err == nil, err
}

func projectLockScope(db *gorm.DB, ownerID, projectID string) *gorm.DB {
	return db.Where("owner_id = ? AND project_id = ?", ownerID, projectID)
}

func (r *ProjectStore) ReleaseProjectLock(ctx context.Context, ownerID, projectID, lockOwner string) error {
	return projectLockScope(r.db.WithContext(ctx), ownerID, projectID).
		Where("lock_owner = ?", lockOwner).Delete(&projectLockRow{}).Error
}
