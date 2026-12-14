package monitorlogs

import (
	"github.com/ArtisanCloud/PowerX/config"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestJournalServiceAndFiltering(t *testing.T) {
	unit, err := currentService("0::/system.slice/powerx-dev-backend.service\n")
	require.NoError(t, err)
	require.Equal(t, "powerx-dev-backend.service", unit)
	for _, path := range []string{"0::/", "0::/user.slice/user@1000.service", "0::/system.slice/evil *.service", "0::/system.slice/docker.scope"} {
		_, err := currentService(path)
		require.Error(t, err)
	}
	input := `{"__REALTIME_TIMESTAMP":"1711000000000000","MESSAGE":"{\"msg\":\"testing\",\"trace_id\":\"trace-a\"}"}
{"__REALTIME_TIMESTAMP":"1711000001000000","MESSAGE":"other"}`
	res, limited, err := readJournal(strings.NewReader(input), QueryRequest{TraceID: "trace-a", Keyword: "testing"})
	require.NoError(t, err)
	require.False(t, limited)
	require.Equal(t, 1, res.Total)
	require.EqualValues(t, 1711000000, res.Items[0].Timestamp.Unix())
	cfg := &config.Config{}
	cfg.LogConfig.Drivers = []string{"journald", "otlp"}
	require.Equal(t, DriverJournald, detectDriver(cfg))
	require.Equal(t, []Driver{DriverJournald, DriverOTLP}, outputChannelsFromConfig(cfg))
	srv := &Service{cfg: cfg, providers: map[Driver]Provider{DriverFile: NewFileProvider(cfg)}}
	_, err = srv.QueryByDriver(QueryRequest{}, DriverFile)
	require.ErrorContains(t, err, "disabled")
}

func TestJournalDisabledForLegacyConfiguration(t *testing.T) {
	s := &Service{cfg: &config.Config{}, providers: map[Driver]Provider{DriverJournald: JournalProvider{}}}
	_, err := s.providerByDriver(DriverJournald)
	require.ErrorContains(t, err, "disabled")
}
