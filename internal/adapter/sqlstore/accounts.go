package sqlstore

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/auth"
)

type avatarRow struct {
	OwnerID   string `gorm:"primaryKey"`
	Version   string
	MediaType string
	Data      []byte
}

func (avatarRow) TableName() string { return "account_avatars" }

func (r *AccountStore) UpdateProfile(ctx context.Context, owner string, change auth.ProfileChange) (auth.User, error) {
	done := r.sessions.change("", owner)
	defer done()
	var row userRow
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		row = userRow{}
		if err := readEnabledAccount(tx, owner, &row); err != nil {
			return err
		}
		row.Name = change.Name
		if change.Avatar != nil {
			row.AvatarVersion = change.Avatar.Version
			if len(change.Avatar.Data) > 0 {
				avatar := avatarRow{OwnerID: owner, Version: row.AvatarVersion, MediaType: change.Avatar.MediaType, Data: change.Avatar.Data}
				if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&avatar).Error; err != nil {
					return err
				}
			} else if err := tx.Delete(&avatarRow{}, "owner_id = ?", owner).Error; err != nil {
				return err
			}
		}
		return tx.Model(&row).Select("name", "avatar_version").Updates(&row).Error
	})
	return row.user(), err
}

func (r *AccountStore) AccountAvatar(ctx context.Context, owner, version string) (*auth.Avatar, error) {
	var row avatarRow
	err := r.read.WithContext(ctx).First(&row, "owner_id = ? AND version = ?", owner, version).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, auth.ErrAccountMissing
	}
	if err != nil {
		return nil, err
	}
	return &auth.Avatar{Version: row.Version, MediaType: row.MediaType, Data: row.Data}, nil
}

func (r *AccountStore) ListAccounts(ctx context.Context, search string, offset, limit int) (auth.AccountPage, error) {
	page := auth.AccountPage{Users: make([]auth.User, 0)}
	err := r.read.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&userRow{})
		if search != "" {
			escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(search)
			pattern := "%" + escaped + "%"
			query = query.Where("email LIKE ? ESCAPE '!' OR name LIKE ? ESCAPE '!' OR id = ?", pattern, pattern, search)
		}
		if err := query.Count(&page.Total).Error; err != nil {
			return err
		}
		var rows []userRow
		if err := query.Order("email, id").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			page.Users = append(page.Users, row.user())
		}
		return nil
	})
	return page, err
}

func (r *AccountStore) SetAccountAccess(ctx context.Context, actor, target string, access auth.AccountAccess) (auth.User, error) {
	done := r.sessions.change("", target)
	defer done()
	var row userRow
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		if err := ensureAdmin(tx, actor); err != nil {
			return err
		}
		if err := lockRows(tx).Take(&row, "id = ?", target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return auth.ErrAccountMissing
			}
			return err
		}
		if access.Admin != nil {
			row.Admin = *access.Admin
		}
		if access.Disabled != nil {
			row.Disabled = *access.Disabled
		}
		if err := tx.Model(&row).Select("admin", "disabled").Updates(&row).Error; err != nil {
			return err
		}
		if row.Disabled {
			return tx.Delete(&loginRow{}, "owner_id = ?", row.ID).Error
		}
		return nil
	})
	return row.user(), err
}

func readEnabledAccount(tx *gorm.DB, owner string, row *userRow) error {
	err := tx.Take(row, "id = ? AND disabled = ?", owner, false).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return auth.ErrAccountMissing
	}
	return err
}

func ensureAdmin(tx *gorm.DB, actor string) error {
	var count int64
	if err := tx.Model(&userRow{}).Where("id = ? AND admin = ? AND disabled = ?", actor, true, false).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return auth.ErrAdminRequired
	}
	return nil
}
