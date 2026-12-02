package sqlstore

import (
	"context"
	"errors"
	"time"
	"uuid"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

type SnapshotStore struct{ pools }

var _ run.SnapshotStore = (*SnapshotStore)(nil)

type snapshotRow run.SandboxSnapshot

func (snapshotRow) TableName() string { return "sandbox_snapshots" }

func (r *SnapshotStore) ListSnapshots(ctx context.Context, ownerID string) ([]run.SandboxSnapshot, error) {
	var records []snapshotRow
	if err := snapshotScope(r.read.WithContext(ctx), ownerID).Order("created_at DESC, id DESC").Find(&records).Error; err != nil {
		return nil, err
	}
	items := make([]run.SandboxSnapshot, len(records))
	for i, record := range records {
		items[i] = run.SandboxSnapshot(record)
	}
	return items, nil
}

func (r *SnapshotStore) GetSnapshot(ctx context.Context, ownerID, id string) (run.SandboxSnapshot, error) {
	var record snapshotRow
	err := snapshotScope(r.read.WithContext(ctx), ownerID).Where("id = ?", id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = run.ErrSnapshotNotFound
	}
	return run.SandboxSnapshot(record), err
}

func (r *SnapshotStore) CreateSnapshot(ctx context.Context, snap run.SandboxSnapshot) (run.SandboxSnapshot, error) {
	if snap.ID == "" {
		snap.ID = uuid.New().String()
	}
	if snap.CreatedAt.IsZero() {
		snap.CreatedAt = time.Now()
	}
	// Use the precision supported by all three engines for the returned record.
	snap.CreatedAt = snap.CreatedAt.UTC().Truncate(time.Microsecond)
	record := snapshotRow(snap)
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		// Different projects share the account quota. Lock their common owner
		// before counting so concurrent inserts see the preceding commit.
		var owner userRow
		err := lockRows(tx.Select("id")).Take(&owner, "id = ?", snap.OwnerID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return run.ErrSnapshotNotFound
		}
		if err != nil {
			return err
		}
		count, err := countSnapshots(tx, snap.OwnerID)
		if err != nil {
			return err
		}
		if count >= run.MaxSnapshotsPerAccount {
			return run.ErrSnapshotQuota
		}
		return tx.Create(&record).Error
	})
	if err != nil {
		return run.SandboxSnapshot{}, err
	}
	return run.SandboxSnapshot(record), nil
}

func (r *SnapshotStore) DeleteSnapshot(ctx context.Context, ownerID, id string) error {
	result := snapshotScope(r.db.WithContext(ctx), ownerID).Where("id = ?", id).Delete(&snapshotRow{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return run.ErrSnapshotNotFound
	}
	return nil
}

func (r *SnapshotStore) CountSnapshots(ctx context.Context, ownerID string) (int64, error) {
	return countSnapshots(r.read.WithContext(ctx), ownerID)
}

func countSnapshots(db *gorm.DB, ownerID string) (int64, error) {
	var count int64
	err := snapshotScope(db, ownerID).Count(&count).Error
	return count, err
}

func snapshotScope(db *gorm.DB, ownerID string) *gorm.DB {
	return db.Model(&snapshotRow{}).Where("owner_id = ?", ownerID)
}
