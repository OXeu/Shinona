package sqlstore

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/auth"
)

type AccountStore struct {
	pools
	sessions sessionCache
}

type userRow struct {
	ID            string `gorm:"primaryKey"`
	Email         string `gorm:"not null"`
	Name          string
	AvatarURL     string
	AvatarVersion string
	Admin         bool
	Disabled      bool `gorm:"not null;default:false"`
}

func (userRow) TableName() string { return "users" }

func (row userRow) user() auth.User {
	return auth.User{ID: row.ID, Email: row.Email, Name: row.Name, AvatarURL: row.AvatarURL, AvatarVersion: row.AvatarVersion,
		Admin: row.Admin, Disabled: row.Disabled}
}

type identityRow struct {
	Issuer  string `gorm:"primaryKey"`
	Subject string `gorm:"primaryKey"`
	OwnerID string `gorm:"not null;index"`
}

func (identityRow) TableName() string { return "oauth_identities" }

type loginRow struct {
	Key       string    `gorm:"primaryKey;column:session_key"`
	OwnerID   string    `gorm:"not null;index"`
	ExpiresAt time.Time `gorm:"not null;index"`
}

func (loginRow) TableName() string { return "login_sessions" }

type flowRow struct {
	Key       string    `gorm:"primaryKey;column:flow_key"`
	Nonce     string    `gorm:"not null"`
	Verifier  string    `gorm:"not null"`
	ExpiresAt time.Time `gorm:"not null;index"`
	Version   string
}

func (flowRow) TableName() string { return "oauth_flows" }

func (r *AccountStore) SessionUser(ctx context.Context, key string, now time.Time) (*auth.User, error) {
	cached, generation, found := r.sessions.get(key, now)
	if found {
		return &cached.user, nil
	}

	var entry struct {
		Account       userRow `gorm:"embedded"`
		SessionExpiry time.Time
	}
	err := r.read.WithContext(ctx).Model(&userRow{}).
		Select("users.*, login_sessions.expires_at AS session_expiry").
		Joins("JOIN login_sessions ON login_sessions.owner_id = users.id").
		Take(&entry, "login_sessions.session_key = ? AND login_sessions.expires_at > ? AND users.disabled = ?", key, now, false).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	account := entry.Account.user()
	expiry := now.Add(sessionCacheTTL)
	if entry.SessionExpiry.Before(expiry) {
		expiry = entry.SessionExpiry
	}
	r.sessions.put(key, generation, cachedSession{user: account, expiresAt: expiry})
	return &account, nil
}

func (r *AccountStore) DeleteSession(ctx context.Context, key string) error {
	done := r.sessions.change(key, "")
	defer done()
	return r.db.WithContext(ctx).Delete(&loginRow{}, "session_key = ?", key).Error
}

func (r *AccountStore) SaveFlow(ctx context.Context, flow auth.Flow, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at <= ?", now).Delete(&flowRow{}).Error; err != nil {
			return err
		}
		record := flowRow(flow)
		return tx.Create(&record).Error
	})
}

func (r *AccountStore) ConsumeFlow(ctx context.Context, key string, now time.Time) (*auth.Flow, error) {
	var flow *auth.Flow
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var records []flowRow
		if err := tx.Where("flow_key = ? AND expires_at > ?", key, now).Limit(1).Find(&records).Error; err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		result := tx.Where("flow_key = ?", key).Delete(&flowRow{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		consumed := auth.Flow(records[0])
		flow = &consumed
		return nil
	})
	return flow, err
}

var _ auth.Repository = (*AccountStore)(nil)

// SetAdmin changes privileges for an existing account selected by its ID.
func (r *AccountStore) SetAdmin(ctx context.Context, id string, admin bool) error {
	done := r.sessions.change("", id)
	defer done()
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var user userRow
		if err := lockRows(tx).Take(&user, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return auth.ErrAccountMissing
			}
			return err
		}
		return tx.Model(&user).Update("admin", admin).Error
	})
}
