package sqlstore

import (
	"context"
	"errors"
	"time"
	"uuid"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

type ArtifactStore struct{ pools }

var _ run.ArtifactStore = (*ArtifactStore)(nil)

type artifactRow struct {
	run.Artifact `gorm:"embedded"`
	Data         []byte
}

func (artifactRow) TableName() string { return "session_artifacts" }

func (r *ArtifactStore) CreateArtifact(ctx context.Context, item run.Artifact, data []byte) (run.Artifact, error) {
	if err := item.Validate(data); err != nil {
		return run.Artifact{}, err
	}
	if item.ID == "" {
		item.ID = uuid.New().String()
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now()
	}
	item.CreatedAt = item.CreatedAt.UTC()
	if !item.Persisted {
		data = nil
	}
	record := artifactRow{Artifact: item, Data: data}
	err := r.db.WithContext(ctx).Create(&record).Error
	switch {
	case foreignKeyViolation(r.db, err):
		return run.Artifact{}, run.ErrArtifactNotFound
	case uniqueViolation(err):
		return run.Artifact{}, run.ErrArtifactInvalid
	case err != nil:
		return run.Artifact{}, err
	default:
		return record.Artifact, nil
	}
}

func (r *ArtifactStore) GetArtifact(ctx context.Context, ownerID, id string) (run.Artifact, []byte, error) {
	var record artifactRow
	err := r.read.WithContext(ctx).Where("owner_id = ? AND id = ?", ownerID, id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = run.ErrArtifactNotFound
	}
	return record.Artifact, record.Data, err
}

func (r *ArtifactStore) ListSessionArtifacts(ctx context.Context, ownerID, sessionID string) ([]run.Artifact, error) {
	return listArtifacts(r.read.WithContext(ctx).Where("owner_id = ? AND session_id = ?", ownerID, sessionID))
}

func (r *ArtifactStore) ListTurnArtifacts(ctx context.Context, ownerID, turnID string) ([]run.Artifact, error) {
	return listArtifacts(r.read.WithContext(ctx).Where("owner_id = ? AND turn_id = ?", ownerID, turnID))
}

func listArtifacts(query *gorm.DB) ([]run.Artifact, error) {
	var records []artifactRow
	if err := query.Omit("data").Order("created_at DESC, id DESC").Find(&records).Error; err != nil {
		return nil, err
	}
	items := make([]run.Artifact, len(records))
	for i, record := range records {
		items[i] = record.Artifact
	}
	return items, nil
}

func (r *ArtifactStore) DeleteArtifact(ctx context.Context, ownerID, id string) error {
	result := r.db.WithContext(ctx).Where("owner_id = ? AND id = ?", ownerID, id).Delete(&artifactRow{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return run.ErrArtifactNotFound
	}
	return nil
}
