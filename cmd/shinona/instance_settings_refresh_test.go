package main

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/settings"
)

type blockedSettingsRefresh struct {
	settings.Repository
	started, finished atomic.Int32
}

func (repo *blockedSettingsRefresh) SettingOverrides(ctx context.Context) (settings.OverrideSnapshot, error) {
	repo.started.Add(1)
	<-ctx.Done()
	repo.finished.Add(1)
	return settings.OverrideSnapshot{}, ctx.Err()
}

func TestInstanceSettingsRefreshDoesNotBlockReadAndEndsOnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := &blockedSettingsRefresh{}
		instance := &instanceSettings{repo: repo}
		current := &runtimeConfig{revision: 1}
		instance.current.Store(current)

		start := time.Now()
		if got := instance.ensureFresh(); got != current || !time.Now().Equal(start) {
			t.Fatal("the initial settings read waited for the database")
		}
		synctest.Wait()
		instance.checkedAt.Store(start.Add(-settingsRefreshTTL).UnixNano())
		if got := instance.ensureFresh(); got != current {
			t.Fatal("a concurrent settings read lost the current configuration")
		}
		synctest.Wait()
		if started, finished := repo.started.Load(), repo.finished.Load(); started != 1 || finished != 0 {
			t.Fatalf("refresh called the database %d times and finished %d times", started, finished)
		}

		time.Sleep(2 * time.Second)
		synctest.Wait()
		if repo.finished.Load() != 1 {
			t.Fatal("refresh exceeded its timeout")
		}
		instance.stopRefresh()
		instance.ensureFresh()
		synctest.Wait()
		if repo.started.Load() != 1 {
			t.Fatal("a settings read started a refresh after shutdown")
		}
	})
}
