package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

type SettingsStore struct{ pools }

type settingValue struct {
	Key   settings.Key `gorm:"column:setting_key"`
	Value string
}

type modelSettingValue struct {
	OwnerID string
	Key     settings.Key `gorm:"column:setting_key"`
	Value   string
}

func (r *SettingsStore) SettingOverrides(ctx context.Context) (settings.OverrideSnapshot, error) {
	var rows []struct {
		Revision int64
		Key      *settings.Key `gorm:"column:setting_key"`
		Value    string
	}
	err := r.read.WithContext(ctx).Raw(`
		SELECT settings_revision AS revision, setting_key, COALESCE(value, '') AS value
		FROM instance_state
		LEFT JOIN instance_settings ON 1 = 1
		WHERE id = 1
	`).Scan(&rows).Error
	if err != nil {
		return settings.OverrideSnapshot{}, err
	}
	if len(rows) == 0 {
		return settings.OverrideSnapshot{}, errors.New("missing instance state")
	}
	result := settings.OverrideSnapshot{Revision: rows[0].Revision, Values: make(settings.Values, len(rows))}
	for _, row := range rows {
		if row.Key != nil {
			result.Values[*row.Key] = row.Value
		}
	}
	return result, nil
}

func (r *SettingsStore) SaveSettingOverrides(ctx context.Context, expectedRevision int64, values settings.Values) (bool, error) {
	var updated bool
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		updated = false
		result := tx.Exec(`UPDATE instance_state SET settings_revision = settings_revision + 1
			WHERE id = 1 AND settings_revision = ?`, expectedRevision)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if err := tx.Exec("DELETE FROM instance_settings").Error; err != nil {
			return err
		}
		if err := insertInstanceSettings(tx, values); err != nil {
			return err
		}
		updated = true
		return nil
	})
	return err == nil && updated, err
}

func (r *SettingsStore) ModelSettings(ctx context.Context, owner string) (settings.Values, error) {
	return readSettingValues(r.read.WithContext(ctx).Raw(`
		SELECT setting_key, value FROM model_settings WHERE owner_id = ?
	`, owner))
}

func (r *SettingsStore) SaveModelSettings(ctx context.Context, owner string, values settings.Values) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		if len(values) == 0 {
			if err := tx.Select("id").Take(&userRow{}, "id = ?", owner).Error; err != nil {
				return err
			}
		}
		if err := tx.Exec("DELETE FROM model_settings WHERE owner_id = ?", owner).Error; err != nil {
			return err
		}
		return insertModelSettings(tx, owner, values)
	})
}

func readSettingValues(query *gorm.DB) (settings.Values, error) {
	var rows []settingValue
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	values := make(settings.Values, len(rows))
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	return values, nil
}

func insertInstanceSettings(tx *gorm.DB, values settings.Values) error {
	if len(values) == 0 {
		return nil
	}
	entries := make([]settingValue, 0, len(values))
	for key, value := range values {
		entries = append(entries, settingValue{Key: key, Value: value})
	}
	return tx.Table("instance_settings").CreateInBatches(entries, 100).Error
}

func insertModelSettings(tx *gorm.DB, owner string, values settings.Values) error {
	if len(values) == 0 {
		return nil
	}
	entries := make([]modelSettingValue, 0, len(values))
	for key, value := range values {
		entries = append(entries, modelSettingValue{OwnerID: owner, Key: key, Value: value})
	}
	return tx.Table("model_settings").CreateInBatches(entries, 100).Error
}

func (r *SettingsStore) Policy(ctx context.Context, ownerID string) (sandbox.Policy, error) {
	var policy string
	err := r.read.WithContext(ctx).Raw("SELECT COALESCE(sandbox_policy, '') FROM users WHERE id = ?", ownerID).Row().Scan(&policy)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return sandbox.Policy(policy), err
}

func (r *SettingsStore) IsActiveAdmin(ctx context.Context, ownerID string) (bool, error) {
	if ownerID == "" {
		return false, nil
	}
	var count int64
	err := r.read.WithContext(ctx).Model(&userRow{}).
		Where("id = ? AND admin = ? AND disabled = ?", ownerID, true, false).Count(&count).Error
	return count > 0, err
}

func (r *SettingsStore) SetPolicy(ctx context.Context, ownerID string, choice sandbox.Policy) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		if err := lockRows(tx).Select("id").Take(&userRow{}, "id = ?", ownerID).Error; err != nil {
			return err
		}
		return tx.Model(&userRow{}).Where("id = ?", ownerID).UpdateColumn("sandbox_policy", string(choice)).Error
	})
}

var _ settings.Repository = (*SettingsStore)(nil)
var _ settings.ModelRepository = (*SettingsStore)(nil)
