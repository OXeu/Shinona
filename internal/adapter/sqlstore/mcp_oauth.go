package sqlstore

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type mcpGrantRow struct {
	OwnerID string `gorm:"primaryKey"`
	Server  string `gorm:"primaryKey"`
	Grant   []byte `gorm:"not null;column:grant_value"`
}

func (mcpGrantRow) TableName() string { return "mcp_oauth_grants" }

func (r *SettingsStore) MCPGrant(ctx context.Context, owner, server string) ([]byte, error) {
	var record mcpGrantRow
	err := r.read.WithContext(ctx).Take(&record, "owner_id = ? AND server = ?", owner, server).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return record.Grant, err
}

func (r *SettingsStore) MCPGrants(ctx context.Context, owner string, servers []string) (map[string][]byte, error) {
	var rows []mcpGrantRow
	err := r.read.WithContext(ctx).Select("server", "grant_value").Where("owner_id = ? AND server IN ?", owner, servers).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	grants := make(map[string][]byte, len(rows))
	for _, record := range rows {
		grants[record.Server] = record.Grant
	}
	return grants, nil
}

func (r *SettingsStore) SaveMCPGrant(ctx context.Context, owner, server string, data []byte) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "owner_id"}, {Name: "server"}}, DoUpdates: clause.AssignmentColumns([]string{"grant_value"}),
	}).Create(&mcpGrantRow{OwnerID: owner, Server: server, Grant: data}).Error
}

func (r *SettingsStore) ReplaceMCPGrant(ctx context.Context, owner, server string, previous, data []byte) (bool, error) {
	result := r.db.WithContext(ctx).Model(&mcpGrantRow{}).
		Where("owner_id = ? AND server = ? AND grant_value = ?", owner, server, previous).
		UpdateColumn("grant_value", data)
	return result.RowsAffected == 1, result.Error
}

func (r *SettingsStore) DeleteMCPGrant(ctx context.Context, owner, server string) error {
	return r.db.WithContext(ctx).Where("owner_id = ? AND server = ?", owner, server).Delete(&mcpGrantRow{}).Error
}

func (r *SettingsStore) DeleteMCPGrantIfUnchanged(ctx context.Context, owner, server string, previous []byte) (bool, error) {
	result := r.db.WithContext(ctx).
		Where("owner_id = ? AND server = ? AND grant_value = ?", owner, server, previous).
		Delete(&mcpGrantRow{})
	return result.RowsAffected == 1, result.Error
}
