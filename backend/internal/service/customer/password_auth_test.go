package customer

import (
	"context"
	"testing"
	"time"

	modelcustomer "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/customer"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestPasswordLoginOnlyIssuesForExistingTenantIdentity(t *testing.T) {
	db := newCustomerServiceTestDB(t)
	service := NewCustomerAuthService(db, NewCustomerTokenService(db, []byte("fixture-only"), "fixture", time.Hour))
	ctx := context.Background()
	account := modelcustomer.Account{Type: modelcustomer.AccountTypePerson, Status: "active", DisplayName: "Customer", PrimaryEmail: "profile@example.test"}
	require.NoError(t, db.Create(&account).Error)
	require.NoError(t, db.Create(&modelcustomer.TenantMembership{TenantUUID: miniAppTestTenant, CustomerUUID: account.UUID.String(), Status: "active", Roles: []byte("[]"), Scopes: []byte("[]")}).Error)
	hash, err := bcrypt.GenerateFromPassword([]byte("test password"), bcrypt.MinCost)
	require.NoError(t, err)
	id := modelcustomer.AuthIdentity{CustomerUUID: account.UUID.String(), Provider: "email", ProviderSubject: "login-credential", Email: "Login@example.test", PasswordHash: string(hash), Status: "active"}
	require.NoError(t, db.Create(&id).Error)
	for _, input := range []struct{ tenant, email, password string }{
		{miniAppTestTenant, "profile@example.test", "test password"},
		{miniAppTestTenant, "login@example.test", "wrong password"},
		{miniAppOtherTenant, "login@example.test", "test password"},
	} {
		_, _, err := service.LoginEmailPassword(ctx, input.tenant, input.email, input.password)
		require.ErrorIs(t, err, ErrCustomerCredentialInvalid)
	}
	pair, member, err := service.LoginEmailPassword(ctx, miniAppTestTenant, " LOGIN@example.test ", "test password")
	require.NoError(t, err)
	claims, err := service.tokens.Validate(ctx, pair.AccessToken)
	require.NoError(t, err)
	require.Equal(t, account.UUID.String(), claims.CustomerUUID)
	require.Equal(t, miniAppTestTenant, claims.TenantUUID)
	require.NotEmpty(t, member.MembershipUUID)
	require.NoError(t, db.Model(&modelcustomer.TenantMembership{}).Where("uuid = ?", member.MembershipUUID).Update("status", "suspended").Error)
	_, _, err = service.LoginEmailPassword(ctx, miniAppTestTenant, "login@example.test", "test password")
	require.ErrorIs(t, err, ErrCustomerMembershipInactive)
	var sessions int64
	require.NoError(t, db.Model(&modelcustomer.Session{}).Count(&sessions).Error)
	require.EqualValues(t, 1, sessions)
}
