package plugin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	install "github.com/ArtisanCloud/PowerX/internal/service/plugin_install"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type stagedFixture struct {
	t       *testing.T
	id      string
	body    []byte
	request install.StagedPackage
	calls   int
}

func (f *stagedFixture) OpenStagedPackage(_ context.Context, id string, p install.StagedPackage) (io.ReadCloser, error) {
	f.calls++
	require.Equal(f.t, f.id, id)
	require.Equal(f.t, f.request, p)
	return io.NopCloser(bytes.NewReader(f.body)), nil
}

func TestTaskStagedUploadUsesArchiveChecks(t *testing.T) {
	for _, name := range []string{"payload/plugin.yaml", "../plugin.yaml"} {
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			gz := gzip.NewWriter(&b)
			tw := tar.NewWriter(gz)
			data := []byte("id: com.example.test\nversion: 1.0.0\n")
			require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(data))}))
			_, err := tw.Write(data)
			require.NoError(t, err)
			require.NoError(t, tw.Close())
			require.NoError(t, gz.Close())
			f := &stagedFixture{t: t, id: uuid.NewString(), body: b.Bytes()}
			f.request = install.StagedPackage{SHA256: fmt.Sprintf("%x", sha256.Sum256(f.body)), Bytes: int64(b.Len())}
			form := &multipart.Form{Value: map[string][]string{
				"staged_package_sha256": {f.request.SHA256},
				"staged_package_bytes":  {strconv.Itoa(b.Len())},
			}}
			root, cleanup, err := prepareTaskUpload(context.Background(), f, f.id, form)
			require.NotNil(t, cleanup)
			defer cleanup()
			require.Equal(t, 1, f.calls)
			if name == "../plugin.yaml" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			got, err := os.ReadFile(filepath.Join(root, "plugin.yaml"))
			require.NoError(t, err)
			require.Equal(t, data, got)
		})
	}
}

func TestTaskStagedUploadRejectsAmbiguousForms(t *testing.T) {
	for _, mode := range []string{"file", "url", "path", "missing", "duplicate", "negative", "oversized", "noncanonical"} {
		t.Run(mode, func(t *testing.T) {
			f := &stagedFixture{t: t, id: uuid.NewString()}
			form := &multipart.Form{Value: map[string][]string{
				"staged_package_sha256": {fmt.Sprintf("%064x", 1)}, "staged_package_bytes": {"1"},
			}}
			switch mode {
			case "file":
				form.File = map[string][]*multipart.FileHeader{"file": {{Filename: "package.tar.gz"}}}
			case "url", "path":
				form.Value[mode] = []string{"other"}
			case "missing":
				delete(form.Value, "staged_package_sha256")
			case "duplicate":
				form.Value["staged_package_sha256"] = []string{"a", "b"}
			case "negative":
				form.Value["staged_package_bytes"] = []string{"-1"}
			case "oversized":
				form.Value["staged_package_bytes"] = []string{strconv.FormatInt(install.MaxSourceBytes+1, 10)}
			case "noncanonical":
				form.Value["staged_package_bytes"] = []string{"01"}
			}
			_, _, err := prepareTaskUpload(context.Background(), f, f.id, form)
			require.Error(t, err)
			require.Zero(t, f.calls)
		})
	}
}

func TestTaskStagedUploadKeepsOrdinaryDirectoryUpload(t *testing.T) {
	form := taskUploadForm(t, map[string]string{"plugin.yaml": "id: com.example.test\nversion: 1.0.0\n"})
	root, cleanup, err := prepareTaskUpload(context.Background(), nil, uuid.NewString(), form)
	require.NoError(t, err)
	defer cleanup()
	require.FileExists(t, filepath.Join(root, "plugin.yaml"))
}
