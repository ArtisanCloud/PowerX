package iamintegration

import (
	"context"
	"testing"

	authsvc "github.com/ArtisanCloud/PowerX/internal/service/auth"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	tenant "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	"github.com/stretchr/testify/require"
)

func TestRegisterLinksNewAndExistingUserByUUID(t *testing.T) {
	fx := setupIAMFixture(t)
	svc := authsvc.NewAuthService(fx.DB, authsvc.AuthOptions{})
	const email = "tenant-member@example.invalid"
	var user iam.User
	for i, key := range []string{"iam-tenant-a", "iam-tenant-b"} {
		ten := tenant.Tenant{Key: key, Name: key, Domain: key + ".example.invalid", Status: tenant.TenantStatusActive}
		require.NoError(t, fx.DB.Create(&ten).Error)
		member, err := svc.Register(context.Background(), ten.UUID.String(), "member", email, "test-password", &authsvc.RegisterOptions{UserEmail: email})
		require.NoError(t, err)
		if i == 0 {
			require.NoError(t, fx.DB.First(&user, member.UserID).Error)
			require.NotEmpty(t, user.UUID)
		}
		var persisted iam.Member
		require.NoError(t, fx.DB.First(&persisted, member.ID).Error)
		require.Equal(t, ten.UUID.String(), persisted.TenantUUID)
		require.Equal(t, user.ID, persisted.UserID)
		require.Equal(t, user.UUID.String(), persisted.UserUUID)
	}
}
