package capability

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSPUStatusContractHasNoGenericInternalTransport(t *testing.T) {
	v := NewValidator(ValidatorOptions{})
	draft := SPUStatusDraft(uuid.NewString())
	issues, err := v.ValidateContractDraft(context.Background(), &draft)
	require.NoError(t, err)
	require.Empty(t, issues)
	for _, alter := range []func(*CapabilityContractDraft){
		func(d *CapabilityContractDraft) { d.CapabilityKey = "other.plugin.read" },
		func(d *CapabilityContractDraft) { d.ProviderID = "com.other" },
		func(d *CapabilityContractDraft) { d.ToolGrantRequired = false },
		func(d *CapabilityContractDraft) { d.IOSchemas[0].SchemaHash = d.IOSchemas[1].SchemaHash },
		func(d *CapabilityContractDraft) {
			d.TransportProfiles[0].EndpointSelector = map[string]any{"url": "https://example.invalid"}
		},
		func(d *CapabilityContractDraft) { d.TransportProfiles[0].Mode = "fallback" },
		func(d *CapabilityContractDraft) {
			d.TransportProfiles = append(d.TransportProfiles, d.TransportProfiles[0])
		},
	} {
		d := SPUStatusDraft(draft.TenantUUID)
		alter(&d)
		issues, err := v.ValidateContractDraft(context.Background(), &d)
		require.NoError(t, err)
		require.NotEmpty(t, issues)
	}
}
