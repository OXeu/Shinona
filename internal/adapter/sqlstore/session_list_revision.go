package sqlstore

import (
	"context"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

// SessionListRevision covers session summaries and project metadata for an account.
func (r *ConversationStore) SessionListRevision(ctx context.Context, owner string) (int64, error) {
	return sessionListRevision(r.read.WithContext(ctx), owner)
}

func sessionListRevision(db *gorm.DB, owner string) (int64, error) {
	var revision int64
	err := db.Raw(`SELECT COALESCE(
		(SELECT revision FROM session_list_revisions WHERE owner_id = ?), 0)`, owner).Row().Scan(&revision)
	return revision, err
}

func (r *ConversationStore) SessionListSnapshot(ctx context.Context, owner string, projectID *string,
	limit int,
) (run.SessionListSnapshot, error) {
	var snapshot run.SessionListSnapshot
	err := r.read.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if snapshot.Revision, err = sessionListRevision(tx, owner); err != nil {
			return err
		}
		if snapshot.Projects, err = listProjects(tx, owner); err != nil {
			return err
		}
		snapshot.Sessions, err = listRecentSessions(tx, owner, projectID, limit)
		return err
	})
	return snapshot, err
}
