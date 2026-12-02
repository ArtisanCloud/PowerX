package config

import (
	"strings"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/productinfo"
)

func TestEffectiveSystemVersionPrefersFormalBuild(t *testing.T) {
	prevVersion, prevSHA := productinfo.ReleaseID, productinfo.SourceCommit
	t.Cleanup(func() { productinfo.ReleaseID, productinfo.SourceCommit = prevVersion, prevSHA })
	cfg := &Config{Version: "v1.0.0"}
	productinfo.SourceCommit = strings.Repeat("a", 40)
	productinfo.ReleaseID = "v1.1.0"
	if got := cfg.EffectiveSystemVersion(); got != "v1.1.0" {
		t.Fatalf("stable build version = %q", got)
	}
	productinfo.ReleaseID = "dev-aaaaaaaaaaaa"
	if got := cfg.EffectiveSystemVersion(); got != "v1.0.0" {
		t.Fatalf("unversioned build changed existing compatibility: %q", got)
	}
}
