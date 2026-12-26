package storagegovrepo

import (
	"context"
	"fmt"
	"testing"
	"time"

	core "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/storage_governance"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRetentionIdleExpiryBoundaries(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	schema := core.PowerXSchema
	core.PowerXSchema = "main"
	defer func() { core.PowerXSchema = schema }()
	require.NoError(t, db.AutoMigrate(&m.CleanupRun{}))
	ctx := context.Background()
	ledger := NewRetentionRunRepository(db, "first")
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -31)
	add := func(id, state string, created, expires time.Time, repo *RetentionRunRepository) {
		row := &m.CleanupRun{RunID: id, Version: 1, State: state, ExpiresAt: expires, Document: datatypes.JSON(`{}`)}
		row.CreatedAt = created
		require.NoError(t, repo.Create(ctx, db, row))
	}
	for i := 0; i < 501; i++ {
		add(fmt.Sprint(i), "completed", old, old, ledger)
	}
	add("boundary", "completed", now.AddDate(0, 0, -30), old, ledger)
	add("uncertain", "unconfirmed", old, old, ledger)
	add("preview", "preview", old, now.Add(time.Minute), ledger)
	add("expired", "consumed", old, old, ledger)
	add("other", "completed", old, old, NewRetentionRunRepository(db, "second"))
	add("scan", "checkpoint", old, old, NewRetentionScanRepository(db, "first"))
	for _, want := range []int64{7, 5, 5} {
		require.NoError(t, ledger.TrimExpired(ctx, db, now))
		var n int64
		require.NoError(t, db.Unscoped().Model(&m.CleanupRun{}).Count(&n).Error)
		require.Equal(t, want, n)
	}
	for _, id := range []string{"boundary", "uncertain", "preview"} {
		_, err := ledger.Get(ctx, db, id)
		require.NoError(t, err)
	}
	require.NoError(t, ledger.CheckCapacity(ctx, db))
}
