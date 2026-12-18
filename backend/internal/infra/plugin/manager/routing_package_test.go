//go:build routing_acceptance && linux

package manager_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager"
	"github.com/ArtisanCloud/PowerX/internal/infra/plugin/manager/supervisor"
	plugininstall "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	pm "github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	craft    = "com.example.craft"
	supplier = "com.example.supplier"
	v1       = "1.0.0"
	v2       = "2.0.0"
)

type nativePackage struct {
	id, version, file, archive, implementation string
	provider                                   pm.ProviderIdentity
}

type runningPlugin struct {
	pkg              nativePackage
	revision, active string
	pin              pm.PinnedHTTPIdentity
	pid, port        int
}

func evidence(t *testing.T, kind string, fields map[string]any) {
	t.Helper()
	fields["event"] = kind
	buf, err := json.Marshal(fields)
	require.NoError(t, err)
	t.Logf("T219 proof %s", buf)
}

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	hash := sha256.New()
	_, err = io.Copy(hash, f)
	require.NoError(t, err)
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// The original compressed archive is retained unchanged through rollback.
// Normalize tar metadata so a clean rebuild can be compared by digest.
func buildPackage(t *testing.T, id, version string) nativePackage {
	t.Helper()
	dir := t.TempDir()
	entry := filepath.Join(dir, "plugin")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false",
		"-ldflags", "-s -w -buildid= -X main.pluginID="+id+" -X main.version="+version,
		"-o", entry, "./testdata/business_routing")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	pkg := nativePackage{id: id, version: version, file: filepath.Join(dir, "plugin.tar.gz"),
		implementation: "sha256:" + fileDigest(t, entry),
		provider:       pm.ProviderIdentity{ID: "publisher-" + strings.TrimPrefix(id, "com.example."), Authority: "https://market.example/api/v1"}}
	manifest := fmt.Sprintf(`id: %s
version: %s
name: Routing acceptance
provider:
  id: %s
  authority: %s
runtime:
  kind: process
  entry: backend/bin/plugin
  pin_executable: true
  env:
    POWERX_GRPC_ADDR: "127.0.0.1:0"
  health: {http: /healthz, interval: 100ms, timeout: 1s}
endpoints:
  http_base_path: /api/v1
frontend:
  admin:
    kind: static
    static_dir: web-admin/.output
routes:
  basePath: /api/v1
`, id, version, pkg.provider.ID, pkg.provider.Authority)
	artifact, err := os.OpenFile(pkg.file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0400)
	require.NoError(t, err)
	z := gzip.NewWriter(artifact)
	w := tar.NewWriter(z)
	add := func(name string, mode int64, data []byte) {
		require.NoError(t, w.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}))
		_, err := w.Write(data)
		require.NoError(t, err)
	}
	bin, err := os.ReadFile(entry)
	require.NoError(t, err)
	add("plugin.yaml", 0644, []byte(manifest))
	add("backend/bin/plugin", 0755, bin)
	add("web-admin/.output/index.html", 0644, []byte("<title>Routing acceptance</title>"))
	require.NoError(t, w.Close())
	require.NoError(t, z.Close())
	require.NoError(t, artifact.Close())
	pkg.archive = fileDigest(t, pkg.file)
	stat, err := os.Stat(pkg.file)
	require.NoError(t, err)
	evidence(t, "package", map[string]any{"plugin": id, "version": version, "provider": pkg.provider.ID,
		"sha256": pkg.archive, "bytes": stat.Size(), "executable": pkg.implementation})
	return pkg
}

func (f *routingFixture) install(pkg nativePackage, phase string) {
	t, ctx := f.t, f.admin
	t.Helper()
	old, replacing := f.running[pkg.id]
	opts := pm.InstallOptions{
		ExpectedPluginID: pkg.id, ExpectedVersion: pkg.version, Provider: pkg.provider, Force: replacing, RequireAbsent: !replacing,
		InstallationRevision: uuid.NewString(), ExpectedRevision: old.revision, AutoEnable: true,
		Origin: pm.InstallOrigin{Type: "local", Channel: "directory", SHA256: pkg.archive},
	}
	require.NoError(t, manager.VerifyRoutingPackage(pkg.file, pkg.archive))
	dir := manager.ExtractRoutingAcceptancePackage(t, pkg.file)
	if replacing {
		src := pm.InstallSource{LocalFile: dir}
		_, err := f.mgr.Upgrade(ctx, pkg.id, pkg.version, src, opts)
		require.True(t, pm.IsCode(err, pm.CodeConflict), "active tenant must block replacement: %v", err)
		require.ErrorContains(t, err, "drain required")
		proof, err := f.http.PinHTTP(ctx, pkg.id, old.pkg.version, old.pkg.implementation)
		require.NoError(t, err)
		require.Equal(t, old.pin, proof)
		evidence(t, "drain_required", map[string]any{"phase": phase, "plugin": pkg.id, "installation": old.revision})
		f.disableTenant(pkg.id)
		_, err = f.mgr.Upgrade(ctx, pkg.id, pkg.version, src, opts)
		require.NoError(t, err)
		f.assertStopped(old)
	} else {
		_, err := f.mgr.InstallFromFile(ctx, dir, opts)
		require.NoError(t, err)
	}
	f.capture(pkg, opts.InstallationRevision, phase)
	// Mirror a successful installation only after the manager, process and
	// executable agree. No TaskBus worker or installation DB is started.
	row := plugininstall.Installation{TenantUUID: f.run.Tenant.String(), ActorID: 1, ActorUUID: reqctx.GetUserUUID(ctx),
		PluginID: pkg.id, Version: pkg.version, Status: "succeeded", RequestID: uuid.NewString(), PrivateRequest: []byte("{}"),
		SourceKind: "local", SourceDigest: pkg.archive, InstalledRevision: opts.InstallationRevision}
	row.UUID = uuid.MustParse(opts.InstallationRevision)
	require.NoError(t, f.db.Create(&row).Error)
}

func (f *routingFixture) capture(pkg nativePackage, revision, phase string) {
	t, ctx := f.t, f.admin
	t.Helper()
	p, err := f.mgr.Get(ctx, pkg.id)
	require.NoError(t, err)
	require.Equal(t, pkg.version, p.Version)
	require.Equal(t, revision, p.Revision)
	require.True(t, pkg.provider.SameProvider(p.Provider))
	require.Equal(t, pkg.archive, p.InstallOrigin.SHA256)
	require.NotEmpty(t, p.ActivationID)
	require.Equal(t, pm.StateEnabled, p.State)
	require.Eventually(t, func() bool { return manager.InstallationRuntimeReady(f.mgr, p) }, 5*time.Second, 25*time.Millisecond)
	info, ok := manager.TryRuntimeStatus(f.mgr, pkg.id)
	require.True(t, ok && info.Healthy && info.PID > 1 && info.Port > 0)
	proc := "/proc/" + strconv.Itoa(info.PID)
	exe, err := os.Readlink(proc + "/exe")
	require.NoError(t, err)
	cwd, err := os.Readlink(proc + "/cwd")
	require.NoError(t, err)
	t.Logf("T219 process pid=%d port=%d plugin=%s version=%s cwd=%s cmd=%s", info.PID, info.Port, p.ID, p.Version, cwd, exe)
	require.Equal(t, pkg.implementation, "sha256:"+fileDigest(t, proc+"/exe"))
	require.Equal(t, pkg.implementation, "sha256:"+fileDigest(t, p.Paths.Entry))
	pin, err := f.http.PinHTTP(ctx, p.ID, p.Version, pkg.implementation)
	require.NoError(t, err)
	_, err = f.http.PinHTTP(ctx, p.ID, p.Version, "sha256:"+strings.Repeat("0", 64))
	require.ErrorIs(t, err, supervisor.ErrUnpinnedProcess)
	live := runningPlugin{pkg: pkg, revision: p.Revision, active: p.ActivationID, pin: pin, pid: info.PID, port: info.Port}
	f.running[p.ID] = live
	f.processes = append(f.processes, live)
	require.LessOrEqual(t, len(f.running), 2)
	evidence(t, phase, map[string]any{"plugin": p.ID, "version": p.Version, "installation": p.Revision, "activation": p.ActivationID,
		"pid": info.PID, "port": info.Port, "state": p.State, "package_sha256": pkg.archive, "provider": p.Provider.ID})
}

func released(port int) bool {
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 150*time.Millisecond)
	if err != nil {
		return true
	}
	_ = conn.Close()
	return false
}

func (f *routingFixture) assertStopped(old runningPlugin) {
	t := f.t
	t.Helper()
	require.ErrorIs(t, syscall.Kill(old.pid, 0), syscall.ESRCH)
	if info, ok := manager.TryRuntimeStatus(f.mgr, old.pkg.id); !ok || info.Port != old.port || info.PID <= 1 {
		require.True(t, released(old.port))
	}
	_, err := f.http.InvokePinnedHTTP(f.admin, old.pin, pm.PinnedHTTPRequest{Method: http.MethodPost, Path: "/status"})
	require.ErrorIs(t, err, supervisor.ErrUnpinnedProcess)
	delete(f.running, old.pkg.id)
}

func (f *routingFixture) rejectInvalidPackage(pkg nativePackage) {
	t, ctx := f.t, f.admin
	t.Helper()
	old := f.running[pkg.id]
	bad := strings.Repeat("0", 64)
	require.True(t, pm.IsCode(manager.VerifyRoutingPackage(pkg.file, bad), pm.CodeChecksumMismatch))
	dir := manager.ExtractRoutingAcceptancePackage(t, pkg.file)
	_, err := f.mgr.Upgrade(ctx, pkg.id, pkg.version, pm.InstallSource{LocalFile: dir}, pm.InstallOptions{
		ExpectedPluginID: pkg.id, ExpectedVersion: pkg.version, Provider: f.running[craft].pkg.provider,
		Force: true, ExpectedRevision: old.revision, InstallationRevision: uuid.NewString(),
	})
	require.True(t, pm.IsCode(err, pm.CodeConflict), "publisher mismatch: %v", err)
	proof, err := f.http.PinHTTP(ctx, pkg.id, old.pkg.version, old.pkg.implementation)
	require.NoError(t, err)
	require.Equal(t, old.pin, proof)
	evidence(t, "package_rejected", map[string]any{"plugin": pkg.id, "installation": old.revision,
		"reasons": []string{"checksum_mismatch", "provider_mismatch"}, "unchanged": true})
}
