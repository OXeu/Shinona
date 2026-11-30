package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

func (r *SettingsStore) ComposerDefaults(ctx context.Context, ownerID string) (*run.ComposerDefaults, error) {
	var model, permission, thinking sql.NullString
	err := r.read.WithContext(ctx).
		Raw("SELECT composer_model, composer_permission, composer_thinking FROM users WHERE id = ?", ownerID).
		Row().Scan(&model, &permission, &thinking)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !model.Valid && !permission.Valid && !thinking.Valid {
		return nil, nil
	}
	return &run.ComposerDefaults{Model: model.String, Permission: permission.String, Thinking: thinking.String}, nil
}

func (r *SettingsStore) SaveComposerDefaults(ctx context.Context, ownerID string, defaults run.ComposerDefaults) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		if err := lockRows(tx).Select("id").Take(&userRow{}, "id = ?", ownerID).Error; err != nil {
			return err
		}
		return tx.Model(&userRow{}).Where("id = ?", ownerID).UpdateColumns(map[string]any{
			"composer_model":      defaults.Model,
			"composer_permission": defaults.Permission,
			"composer_thinking":   defaults.Thinking,
		}).Error
	})
}
