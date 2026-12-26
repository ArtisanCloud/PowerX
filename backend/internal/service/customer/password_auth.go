package customer

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	modelcustomer "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/customer"
	"golang.org/x/crypto/bcrypt"
)

const EmailPasswordChannel = "email_password"

// LoginEmailPassword checks an enrolled login identity. Account profile emails
// can change independently and must never be used as proof of identity.
func (s *CustomerAuthService) LoginEmailPassword(ctx context.Context, tenantUUID, email, password string) (TokenPair, Membership, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 || len(password) == 0 || len(password) > 72 {
		return TokenPair{}, Membership{}, ErrCustomerCredentialInvalid
	}
	var matches []modelcustomer.AuthIdentity
	identities := (modelcustomer.AuthIdentity{}).TableName()
	members := (modelcustomer.TenantMembership{}).TableName()
	result := s.db.WithContext(ctx).Model(&modelcustomer.AuthIdentity{}).
		Select(identities+".customer_uuid", identities+".password_hash").
		Joins("JOIN "+members+" AS m ON m.customer_uuid = "+identities+".customer_uuid AND m.tenant_uuid = ? AND m.deleted_at IS NULL", tenantUUID).
		Where("provider = ? AND lower(email) = ? AND "+identities+".status = ?", "email", email, modelcustomer.StatusActive).
		Limit(2).Find(&matches)
	if result.Error != nil {
		return TokenPair{}, Membership{}, ErrCustomerUpstreamDependency
	}
	if len(matches) != 1 || bcrypt.CompareHashAndPassword([]byte(matches[0].PasswordHash), []byte(password)) != nil {
		return TokenPair{}, Membership{}, ErrCustomerCredentialInvalid
	}
	membership, err := s.memberships.ResolveCurrent(ctx, tenantUUID, matches[0].CustomerUUID)
	if errors.Is(err, ErrCustomerMembershipNotFound) {
		return TokenPair{}, Membership{}, ErrCustomerCredentialInvalid
	}
	if err != nil {
		return TokenPair{}, Membership{}, err
	}
	pair, err := s.tokens.IssuePair(ctx, membership)
	return pair, membership, err
}
