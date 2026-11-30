package sqlstore

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/auth"
)

func (r *AccountStore) OAuthUser(ctx context.Context, identity auth.Identity, id string) (auth.User, error) {
	// Another login or the CLI can insert the same identity after our lookup.
	// In that case the new user row rolls back before we look up the winner.
	for range transactionAttempts {
		user, err := r.findOrCreateOIDCUser(ctx, identity, id)
		if !errors.Is(err, auth.ErrOIDCInUse) {
			return user, err
		}
	}
	return auth.User{}, auth.ErrOIDCInUse
}

func (r *AccountStore) findOrCreateOIDCUser(ctx context.Context, identity auth.Identity, id string) (auth.User, error) {
	var user userRow
	var finishChange func()
	defer func() {
		if finishChange != nil {
			finishChange()
		}
	}()
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		if finishChange != nil {
			finishChange()
			finishChange = nil
		}
		var record identityRow
		err := tx.Take(&record, "issuer = ? AND subject = ?", identity.Issuer, identity.Subject).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			user = userRow{ID: id, Email: identity.Email, Name: identity.Name, AvatarURL: identity.AvatarURL}
			return createOIDCAccount(tx, identity, &user)
		}
		if err != nil {
			return err
		}
		if record.Issuer != identity.Issuer || record.Subject != identity.Subject {
			return auth.ErrOIDCIdentity
		}
		user = userRow{}
		if err := lockRows(tx).Take(&user, "id = ?", record.OwnerID).Error; err != nil {
			return err
		}
		if user.Disabled || user.AvatarURL == identity.AvatarURL {
			return nil
		}
		user.AvatarURL = identity.AvatarURL
		finishChange = r.sessions.change("", user.ID)
		return tx.Model(&user).Update("avatar_url", user.AvatarURL).Error
	})
	return user.user(), err
}

func (r *AccountStore) CreateOIDCUser(ctx context.Context, identity auth.Identity, id string) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		user := userRow{ID: id, Email: identity.Email}
		return createOIDCAccount(tx, identity, &user)
	})
}

func createOIDCAccount(tx *gorm.DB, identity auth.Identity, user *userRow) error {
	if err := tx.Create(user).Error; err != nil {
		return err
	}
	if err := tx.Create(&projectRow{OwnerID: user.ID, ID: "", Name: ""}).Error; err != nil {
		return err
	}
	return insertOIDCIdentity(tx, identity, user.ID)
}

func (r *AccountStore) BindOIDCUser(ctx context.Context, id string, identity auth.Identity) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		// Write-lock even when no identity exists. On PostgreSQL's repeatable
		// read, concurrent binders must retry with a fresh snapshot.
		locked := tx.Exec("UPDATE users SET id = id WHERE id = ?", id)
		if locked.Error != nil {
			return locked.Error
		}
		var user userRow
		if err := tx.Select("id").Take(&user, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return auth.ErrAccountMissing
			}
			return err
		}
		var count int64
		if err := tx.Model(&identityRow{}).Where("owner_id = ?", user.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return auth.ErrOIDCBound
		}
		return insertOIDCIdentity(tx, identity, user.ID)
	})
}

func insertOIDCIdentity(tx *gorm.DB, identity auth.Identity, id string) error {
	err := tx.Create(&identityRow{Issuer: identity.Issuer, Subject: identity.Subject, OwnerID: id}).Error
	if uniqueViolation(err) {
		return auth.ErrOIDCInUse
	}
	return err
}

func (r *AccountStore) SaveOAuthSession(ctx context.Context, key, ownerID string, identity auth.Identity, expiresAt time.Time) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var account userRow
		if err := readEnabledAccount(lockRows(tx), ownerID, &account); err != nil {
			return err
		}
		var binding identityRow
		err := tx.Take(&binding, "issuer = ? AND subject = ? AND owner_id = ?", identity.Issuer, identity.Subject, ownerID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return auth.ErrOIDCIdentity
		}
		if err != nil {
			return err
		}
		if binding.Issuer != identity.Issuer || binding.Subject != identity.Subject {
			return auth.ErrOIDCIdentity
		}
		if err := claimOIDCBootstrap(tx, &account); err != nil {
			return err
		}
		if err := tx.Where("expires_at <= ?", time.Now().UTC()).Delete(&loginRow{}).Error; err != nil {
			return err
		}
		return tx.Create(&loginRow{Key: key, OwnerID: ownerID, ExpiresAt: expiresAt}).Error
	})
}

func claimOIDCBootstrap(tx *gorm.DB, account *userRow) error {
	// The singleton row arbitrates across processes even when users is empty.
	// On PostgreSQL a competing write can require a repeatable-read retry.
	claim := tx.Exec("UPDATE instance_state SET oidc_claimed = ? WHERE id = 1 AND oidc_claimed = ?", true, false)
	if claim.Error != nil || claim.RowsAffected == 0 || account.Admin {
		return claim.Error
	}
	return tx.Model(account).Update("admin", true).Error
}
