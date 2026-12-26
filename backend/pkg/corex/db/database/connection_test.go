package database

import (
	"math"
	"testing"
	"testing/synctest"
	"time"

	corexdb "github.com/ArtisanCloud/PowerX/pkg/corex/db"
	"github.com/stretchr/testify/require"
)

func TestConnectionPoolLifetime(t *testing.T) {
	for _, tc := range []struct {
		name     string
		minutes  int
		lifetime time.Duration
	}{
		{"configured", 2, 2 * time.Minute},
		{"longer_than_one_hour", 90, 90 * time.Minute},
		{"legacy_default", 0, time.Hour},
		{"negative", -1, time.Hour},
		{"overflow", math.MaxInt, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pool, err := storageSchemaSQLite(t).DB()
				require.NoError(t, err)
				configureConnectionPool(pool, corexdb.DatabaseConfig{
					MaxOpenConns: 1, MaxIdleConns: 1, ConnMaxLifetimeMinutes: tc.minutes,
				})
				ctx := t.Context()
				require.NoError(t, pool.PingContext(ctx))
				time.Sleep(tc.lifetime - time.Second)
				conn, err := pool.Conn(ctx)
				require.NoError(t, err)
				defer conn.Close()
				require.Zero(t, pool.Stats().MaxLifetimeClosed)

				// 模拟缩容独占一条连接跨过到期时刻，仍能执行查询。
				time.Sleep(2 * time.Second)
				var one int
				require.NoError(t, conn.QueryRowContext(ctx, "SELECT 1").Scan(&one))
				require.Equal(t, 1, one)
				require.Zero(t, pool.Stats().MaxLifetimeClosed)
				require.NoError(t, conn.Close())
				require.NoError(t, pool.PingContext(ctx))
				require.EqualValues(t, 1, pool.Stats().MaxLifetimeClosed)
			})
		})
	}
}
