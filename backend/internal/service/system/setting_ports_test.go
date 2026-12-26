package system

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSetupPortChangeKeepsPublicWebSocketEndpoint(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("POWERX_SETUP_DIST_CONFIG_DIR", dir)
	path := filepath.Join(dir, "web-admin.env")
	const public = "NUXT_PUBLIC_WS_ORIGIN=wss://example.invalid\nNUXT_PUBLIC_WS_PATH=/public/ws\n"
	if err := os.WriteFile(path, []byte(public+"POWERX_BACKEND=http://127.0.0.1:8077\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := (&SettingService{}).ApplySetupPortConfig(context.Background(), "", 8080, 3000); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != public+"POWERX_BACKEND=http://127.0.0.1:8080\n" {
		t.Fatalf("unexpected web-admin environment: %q", got)
	}
}
