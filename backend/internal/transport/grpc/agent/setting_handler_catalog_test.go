package agentgrpc

import (
	"context"
	"testing"

	commonv1 "github.com/ArtisanCloud/PowerX/api/grpc/gen/go/common/v1"
	settingv1 "github.com/ArtisanCloud/PowerX/api/grpc/gen/go/powerx/setting"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestListModelsRequiresAuthenticatedTenant(t *testing.T) {
	// Caller attributes alone must not cause a lookup with another tenant's API key.
	s := &SettingAIServiceServer{}
	resp, err := s.ListModels(context.Background(), &settingv1.ListModelsRequest{
		Provider: "openai",
		Ctx:      &commonv1.RequestContext{Attributes: map[string]string{"tenant_uuid": "00000000-0000-4000-8000-000000000001"}},
	})
	require.Nil(t, resp)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}
