package system

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ArtisanCloud/PowerX/config"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/gin-gonic/gin"
)

var profileID = regexp.MustCompile("^[a-z][a-z0-9-]{0,63}$")

type setupDirectoryPreview struct {
	Directory string   `json:"directory"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Digest    string   `json:"digest"`
	Groups    []string `json:"groups"`
	MenuCount int      `json:"menu_count"`
	Image     string   `json:"image,omitempty"`
	Available bool     `json:"available"`
}

func readProfileFile(root *os.Root, name string, limit int64) ([]byte, error) {
	if !filepath.IsLocal(name) {
		return nil, os.ErrInvalid
	}
	st, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, os.ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, os.ErrInvalid
	}
	return b, err
}

func adminWorkspace() string {
	if dir := os.Getenv("POWERX_ADMIN_WORKSPACE"); filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	if dir := os.Getenv("POWERX_ADMIN_OVERLAY_DIR"); filepath.IsAbs(dir) {
		return filepath.Dir(dir)
	}
	// Native development commonly starts in either the checkout or backend/.
	for dir, _ := os.Getwd(); dir != "" && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "web-admin", "nuxt.config.ts")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "backend", "go.mod")); err == nil {
				return filepath.Dir(dir)
			}
		}
	}
	return ""
}

func inspectAdminDirectory(input string, withImage bool) (*setupDirectoryPreview, error) {
	base := adminWorkspace()
	if base == "" {
		return nil, errors.New("workspace")
	}
	input = strings.TrimSpace(input)
	if input == "" || len(input) > 1024 {
		return nil, errors.New("directory")
	}
	rel := input
	if filepath.IsAbs(input) {
		var err error
		rel, err = filepath.Rel(base, input)
		if err != nil {
			return nil, errors.New("directory")
		}
	}
	rel = filepath.Clean(rel)
	if rel == "." || !filepath.IsLocal(rel) {
		return nil, errors.New("directory")
	}
	workspace, err := os.OpenRoot(base)
	if err != nil {
		return nil, errors.New("workspace")
	}
	defer workspace.Close()
	repo, err := workspace.OpenRoot(rel)
	if err != nil {
		return nil, errors.New("directory")
	}
	defer repo.Close()
	raw, err := readProfileFile(repo, "powerx-admin.json", 128<<10)
	if err != nil {
		return nil, errors.New("manifest")
	}
	var m struct {
		SchemaVersion     int
		ID, Name, Preview string
		Menu              struct {
			Mode   string
			Groups []struct {
				Title string
				Items []json.RawMessage
			}
		}
	}
	if json.Unmarshal(raw, &m) != nil || m.SchemaVersion != 1 || !profileID.MatchString(m.ID) || m.ID == "standard" || strings.TrimSpace(m.Name) == "" || m.Menu.Mode != "explicit" || m.Menu.Groups == nil {
		return nil, errors.New("manifest")
	}
	digest := sha256.Sum256(raw)
	p := &setupDirectoryPreview{Directory: filepath.Join(base, rel), ID: m.ID, Name: m.Name, Digest: hex.EncodeToString(digest[:]), Groups: []string{}}
	seen := map[string]bool{}
	for _, g := range m.Menu.Groups {
		if strings.TrimSpace(g.Title) == "" || g.Items == nil {
			return nil, errors.New("manifest")
		}
		p.Groups = append(p.Groups, g.Title)
		for _, item := range g.Items {
			var id string
			if err := json.Unmarshal(item, &id); err != nil {
				var fields map[string]string
				if json.Unmarshal(item, &fields) != nil {
					return nil, errors.New("manifest")
				}
				for k := range fields {
					if k != "id" && k != "title" && k != "icon" && k != "fallbackId" {
						return nil, errors.New("manifest")
					}
				}
				id = fields["id"]
			}
			if strings.TrimSpace(id) == "" || seen[id] {
				return nil, errors.New("manifest")
			}
			seen[id] = true
		}
	}
	p.MenuCount = len(seen)
	// The deployment pins what was compiled into this customer bundle.
	p.Available = p.ID == installedAdminProfile() && p.Digest == os.Getenv("POWERX_ADMIN_MANIFEST_SHA256")
	if withImage && m.Preview != "" {
		b, err := readProfileFile(repo, m.Preview, 2<<20)
		if err != nil {
			return nil, errors.New("preview")
		}
		spec, format, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || (format != "png" && format != "jpeg") || spec.Width < 1 || spec.Height < 1 || spec.Width > 8192 || spec.Height > 8192 {
			return nil, errors.New("preview")
		}
		p.Image = "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(b)
	}
	return p, nil
}

func (h *SetupHandler) InspectAdminDirectory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Install.EffectiveStatus() == "installed" {
		dto.ResponseError(c, http.StatusConflict, "installed", nil)
		return
	}
	var req struct {
		Directory string `json:"directory"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.ShouldBindJSON(&req) != nil {
		dto.ResponseError(c, http.StatusBadRequest, "directory", nil)
		return
	}
	p, err := inspectAdminDirectory(req.Directory, true)
	if err != nil {
		dto.ResponseError(c, http.StatusBadRequest, err.Error(), nil)
		return
	}
	dto.ResponseSuccess(c, p)
}
