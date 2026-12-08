package system

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectSetupDirectoryAndPinSelection(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "my-admin")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"schemaVersion":1,"id":"craft","name":"Craft","preview":"preview.png","menu":{"mode":"explicit","groups":[{"title":"Orders","items":["orders",{"id":"samples","fallbackId":"tracks"}]}]}}`)
	if err := os.WriteFile(filepath.Join(repo, "powerx-admin.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "preview.png"), img.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("POWERX_ADMIN_WORKSPACE", base)
	t.Setenv("POWERX_ADMIN_PROFILE_ID", "craft")
	t.Setenv("POWERX_ADMIN_MANIFEST_SHA256", fmt.Sprintf("%x", sha256.Sum256(manifest)))
	for _, path := range []string{repo, "my-admin"} {
		p, err := inspectAdminDirectory(path, true)
		if err != nil || p.Directory != repo || p.Name != "Craft" || !p.Available || p.MenuCount != 2 || p.Image == "" {
			t.Fatalf("unexpected profile on %s: %v, %v", path, p, err)
		}
	}
	t.Setenv("POWERX_ADMIN_MANIFEST_SHA256", "old")
	p, err := inspectAdminDirectory(repo, false)
	if err != nil || p.Available {
		t.Fatalf("an unbuilt manifest should be recognizable only: %v", err)
	}
	payload := setupConfigPayload{AdminInterface: "craft", AdminInterfaceDirectory: repo, AdminInterfaceDigest: p.Digest}
	if err := validateSetupDraftConfig(payload); err == nil || err.Error() != "setup.errors.adminDirectoryChanged" {
		t.Fatalf("accepted a stale build: %v", err)
	}
	if _, err := inspectAdminDirectory(filepath.Dir(base), true); err == nil {
		t.Fatal("accepted a directory outside the workspace")
	}
	outside := filepath.Join(t.TempDir(), "private.png")
	if err := os.WriteFile(outside, img.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "preview.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "preview.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectAdminDirectory(repo, true); err == nil {
		t.Fatal("accepted a preview outside the repository")
	}
}
