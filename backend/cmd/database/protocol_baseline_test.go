package main

import (
	"context"
	"testing"

	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRecordedProtocolBaselineRequiresLatestSuccess(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previous := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	t.Cleanup(func() { coremodel.PowerXSchema = previous; _ = sqlDB.Close() })
	check := func(source string, want bool) {
		t.Helper()
		ok, err := recordedProtocolBaseline(context.Background(), db, source)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	check(homeProtocolBaseline, false)
	require.NoError(t, db.Exec("CREATE TABLE database_upgrade_runs (release_id TEXT, status TEXT, started_at INT)").Error)
	check(homeProtocolBaseline, false)
	require.NoError(t, db.Exec("INSERT INTO database_upgrade_runs VALUES (?, 'succeeded', 1), ('sha-uncertain','failed',2)", "sha-"+homeProtocolBaseline).Error)
	check(homeProtocolBaseline, true)
	check("unknown", false)
	require.NoError(t, db.Exec("INSERT INTO database_upgrade_runs VALUES ('sha-newer','succeeded',3)").Error)
	check(homeProtocolBaseline, false)
	check("newer", false)

}
