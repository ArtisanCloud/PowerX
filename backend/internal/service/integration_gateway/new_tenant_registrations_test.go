package integration_gateway

import (
	"context"
	"testing"
	"time"

	tm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestNewTenantRegistrationsAreIsolatedAndDoNotRestoreDisabledAccess(t *testing.T) {
	db := newCatalogUpgradeDB(t)
	ctx := context.Background()
	s := catalogSeeder(db)
	const identity = "com.corex.iam.identity_context.service_read"
	const inactive = "com.corex.iam.directory.read"
	s.capabilityIDs = []string{identity, inactive}
	for _, id := range s.capabilityIDs {
		record := mediaDefinition(t, id).toRecord(PlatformPluginID, PlatformPluginVersion, time.Now())
		if id == inactive {
			record.Status = "draft"
		}
		_, err := s.repo.Upsert(ctx, record)
		require.NoError(t, err)
	}
	tenant := func() string {
		row := tm.Tenant{Key: uuid.NewString(), Name: "new tenant", Status: tm.TenantStatusActive}
		require.NoError(t, db.Create(&row).Error)
		return row.UUID.String()
	}
	a, b := tenant(), tenant()
	require.NoError(t, s.EnsureNewTenantRegistrations(ctx, b))
	_, err := s.registry.GetLatest(ctx, nil, identity, a)
	require.ErrorIs(t, err, repo.ErrNotFound)
	_, err = s.registry.GetLatest(ctx, nil, inactive, b)
	require.ErrorIs(t, err, repo.ErrNotFound)
	current, err := s.registry.GetLatest(ctx, nil, identity, b)
	require.NoError(t, err)
	require.Equal(t, "published", current.Status)
	next := s.buildPlatformRegistration(mediaDefinition(t, identity), b, time.Now())
	next.Status = "disabled"
	next.Version = current.Version + 1
	disabled, err := s.registry.Update(ctx, nil, next, current.Version)
	require.NoError(t, err)
	require.NoError(t, s.EnsureNewTenantRegistrations(ctx, b))
	after, err := s.registry.GetLatest(ctx, nil, identity, b)
	require.NoError(t, err)
	require.Equal(t, disabled.Version, after.Version)
	require.Equal(t, "disabled", after.Status)
	require.NoError(t, db.Model(&tm.Tenant{}).Where("uuid = ?", a).Update("status", tm.TenantStatusDisabled).Error)
	require.NoError(t, s.EnsureNewTenantRegistrations(ctx, a))
	_, err = s.registry.GetLatest(ctx, nil, identity, a)
	require.ErrorIs(t, err, repo.ErrNotFound)
}
