package manager

import (
	"context"
	"fmt"
	budget "github.com/ArtisanCloud/PowerX/internal/infra/storage_budget"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
)

// installDirectory 执行各来源共用的目录安装流程，由外层事务控制替换。
// 约定 srcDir 下包含 plugin.yaml，可能还包含 backend/bin/*、frontend/* 等
func (m *managerImpl) installDirectory(ctx context.Context, srcDir string, opts plugin_mgr.InstallOptions, revision string, suppliedCredential *PluginRuntimeCredential, database *databaseSection, commit func(Descriptor) error) (result plugin_mgr.Plugin, installErr error) {
	if opts.Origin.Type == "" {
		opts.Origin = plugin_mgr.InstallOrigin{Type: "local", Channel: "directory"}
	}
	opts.Origin = opts.Origin.Normalized()
	if srcDir == "" {
		return plugin_mgr.Plugin{}, plugin_mgr.NewError(
			plugin_mgr.CodeInvalidArg, plugin_mgr.WithOp("install_file"), plugin_mgr.WithMsg("srcDir is empty"),
		)
	}
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return plugin_mgr.Plugin{}, plugin_mgr.Wrap(plugin_mgr.CodeIOError, err, plugin_mgr.WithOp("install_file"))
	}

	// 1) 读取并合并 manifest（plugin.yaml + catalogs.*）
	man, err := loadManifestWithCatalogs(absSrc)
	if err != nil {
		return plugin_mgr.Plugin{}, err
	}
	if man.ID == "" || man.Version == "" {
		return plugin_mgr.Plugin{}, plugin_mgr.NewError(
			plugin_mgr.CodeInvalidManifest, plugin_mgr.WithOp("install_file"), plugin_mgr.WithMsg("manifest.id or version empty"),
		)
	}
	if opts.Provider.Known() {
		if man.Provider.Known() && !man.Provider.SameProvider(opts.Provider) {
			return plugin_mgr.Plugin{}, plugin_mgr.NewError(plugin_mgr.CodeConflict, plugin_mgr.WithMsg("package provider differs from selected marketplace provider"))
		}
		man.Provider = opts.Provider.Normalized()
	} else {
		man.Provider = man.Provider.Normalized()
	}
	// 安装阶段提前做一次完整校验，避免把坏包复制进 installed 目录。
	if err := NewFSLoader().Validate(ctx, man, absSrc); err != nil {
		return plugin_mgr.Plugin{}, err
	}
	if err := validateInstallPackagePlatform(man, absSrc); err != nil {
		return plugin_mgr.Plugin{}, err
	}
	if _, err := m.requireDeploymentEnv(); err != nil {
		return plugin_mgr.Plugin{}, plugin_mgr.Wrap(
			plugin_mgr.CodeInvalidArg,
			err,
			plugin_mgr.WithOp("install_file.database_isolation_preflight"),
			plugin_mgr.WithPlugin(man.ID),
			plugin_mgr.WithVersion(man.Version),
		)
	}

	sourceBytes, err := budget.TreeBytes(ctx, absSrc)
	if err != nil {
		return plugin_mgr.Plugin{}, err
	}
	writeCtx, release, err := budget.BeginPath(ctx, m.opts.InstalledRoot, "plugin-install-files", sourceBytes+(1<<20))
	if err != nil {
		return plugin_mgr.Plugin{}, err
	}
	defer release()
	ctx = writeCtx

	// 2) 目标目录：<InstalledRoot>/<id>/<version>
	destRoot := filepath.Join(m.opts.InstalledRoot, man.ID, man.Version)
	// 在删除旧产物前恢复并验证凭证，避免 Force 删除唯一保存明文 secret 的配置。
	runtimeCred := suppliedCredential
	if m.opts.RuntimeCredential != nil && runtimeCred == nil {
		runtimeCred, err = m.resolvePluginRuntimeCredential(ctx, man.ID)
		if err == nil {
			err = m.injectRuntimeSTSContract(map[string]string{}, man.ID, runtimeCred)
		}
		if err != nil {
			return plugin_mgr.Plugin{}, plugin_mgr.Wrap(plugin_mgr.CodeLifecycleError, err,
				plugin_mgr.WithOp("install_file.runtime_credential_preflight"),
				plugin_mgr.WithPlugin(man.ID), plugin_mgr.WithVersion(man.Version))
		}
	}

	if _, err := os.Stat(destRoot); err == nil {
		if m.opts.Registry.HasVersion(ctx, man.ID, man.Version) {
			return plugin_mgr.Plugin{}, installConflict("PLUGIN_INSTALL_CHANGED", "目标安装已变化，请刷新后重新确认")
		}
		// 首次安装的遗留目录仍先完成凭证预检；安全替换由外层事务负责。
		if err := os.RemoveAll(destRoot); err != nil {
			return plugin_mgr.Plugin{}, plugin_mgr.Wrap(plugin_mgr.CodeIOError, err, plugin_mgr.WithOp("install_file.cleanup"), plugin_mgr.WithPath(destRoot))
		}
	} else if !os.IsNotExist(err) {
		return plugin_mgr.Plugin{}, err
	}

	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return plugin_mgr.Plugin{}, plugin_mgr.Wrap(
			plugin_mgr.CodeIOError, err, plugin_mgr.WithOp("install_file"), plugin_mgr.WithPath(destRoot),
		)
	}
	checkpoint := func(phase string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if opts.Progress != nil {
			return opts.Progress(ctx, phase, plugin_mgr.Plugin{ID: man.ID, Version: man.Version, Revision: revision})
		}
		return nil
	}
	// 首次安装失败也不能留下可被 Bootstrap 误识别的半成品。
	artifactCommitted := false
	if commit == nil {
		defer func() {
			if installErr == nil || artifactCommitted {
				return
			}
			recoveryCtx := context.WithoutCancel(ctx)
			if m.opts.Registry.HasVersion(recoveryCtx, man.ID, man.Version) {
				if m.http != nil {
					_ = m.Disable(recoveryCtx, man.ID)
				}
				_ = m.opts.Registry.Remove(recoveryCtx, man.ID, man.Version)
				_ = m.opts.Registry.Save(recoveryCtx)
			}
			_ = os.RemoveAll(destRoot)
		}()
	}

	// 3) 拷贝整个目录
	if err := checkpoint("copying"); err != nil {
		return plugin_mgr.Plugin{}, err
	}
	if err := copyDirContext(ctx, absSrc, destRoot); err != nil {
		return plugin_mgr.Plugin{}, plugin_mgr.Wrap(
			plugin_mgr.CodeIOError, err, plugin_mgr.WithOp("install_file"),
			plugin_mgr.WithPath(fmt.Sprintf("%s -> %s", absSrc, destRoot)),
		)
	}
	if err := ensureExecutableBits(destRoot); err != nil {
		return plugin_mgr.Plugin{}, plugin_mgr.Wrap(
			plugin_mgr.CodeIOError, err, plugin_mgr.WithOp("install_file.chmod"),
			plugin_mgr.WithPath(destRoot),
		)
	}
	if err := persistMergedManifest(destRoot, man); err != nil {
		return plugin_mgr.Plugin{}, err
	}

	// 4) 构造 Descriptor（注意：这里的 Descriptor 类型是 manager 包里的）
	paths := plugin_mgr.InstalledPaths{
		Root:              destRoot,
		FrontendAdminDir:  ResolvePath(destRoot, man.Frontend.Admin.StaticDir),
		Entry:             ResolvePath(destRoot, man.Runtime.Entry),
		PublicDir:         ResolvePath(destRoot, "public"),
		ContractsOpenAPI:  ResolvePath(destRoot, "contracts/openapi.yaml"),
		ContractsProtoDir: ResolvePath(destRoot, "contracts/proto"),
		ConfigDir:         ResolvePath(destRoot, "config"),
	}
	if man.Migrations != nil {
		paths.MigrationsDir = ResolvePath(destRoot, man.Migrations.Dir)
		paths.MigrationsEntry = ResolvePath(destRoot, man.Migrations.Entry)
		paths.MigrationsWorkDir = ResolvePath(destRoot, man.Migrations.WorkDir)
	}
	hostCfg, err := m.generateHostConfigWithCredential(man, destRoot, opts.HostConfigSeed, runtimeCred, database)
	if err != nil {
		return plugin_mgr.Plugin{}, plugin_mgr.Wrap(
			plugin_mgr.CodeIOError, err, plugin_mgr.WithOp("install_file.host_config"),
			plugin_mgr.WithPlugin(man.ID), plugin_mgr.WithVersion(man.Version),
		)
	}
	if hostCfg != nil {
		paths.HostValuesFile = hostCfg.ValuesFile
	}
	desc := Descriptor{
		Revision:        revision,
		Manifest:        man,
		Paths:           paths,
		HostConfig:      hostCfg,
		InstallMetadata: opts.Metadata,
		InstallOrigin:   opts.Origin,
	}

	if err := checkpoint("migrating"); err != nil {
		return plugin_mgr.Plugin{}, err
	}
	if rec, err := m.runPluginMigrate(ctx, desc, opts); err != nil {
		return plugin_mgr.Plugin{}, err
	} else if rec != nil {
		desc.Migration = rec
	}
	if m.opts.PostInstallManifest != nil {
		if err := m.opts.PostInstallManifest(ctx, man); err != nil {
			return plugin_mgr.Plugin{}, plugin_mgr.Wrap(
				plugin_mgr.CodeInternal,
				err,
				plugin_mgr.WithOp("install_file.register_permissions"),
				plugin_mgr.WithPlugin(man.ID),
				plugin_mgr.WithVersion(man.Version),
			)
		}
	}

	// 5) 所有入口共用这一提交点；替换入口在这里原子切换单份安装登记。
	if err := checkpoint("committing"); err != nil {
		return plugin_mgr.Plugin{}, err
	}
	if commit != nil {
		if err := commit(desc); err != nil {
			return plugin_mgr.Plugin{}, err
		}
	} else {
		if err := m.opts.Registry.Put(ctx, desc, plugin_mgr.StateInstalled); err != nil {
			return plugin_mgr.Plugin{}, err
		}
		if err := m.opts.Registry.Save(ctx); err != nil {
			return plugin_mgr.Plugin{}, err
		}
	}

	// 提交前的错误清理半成品；已提交产物的激活失败允许显式恢复，不能重复迁移/上传。
	artifactCommitted = true
	// 6) 可选：安装后立即启用
	installedState := plugin_mgr.StateInstalled
	if opts.AutoEnable {
		// 安装后必须切到“本次安装版本”再启用，避免命中旧 current 版本导致 already_enabled。
		activationErr := checkpoint("activating")
		if activationErr == nil {
			_, activationErr = m.SwitchVersion(ctx, man.ID, man.Version, true)
		}
		if err := activationErr; err != nil {
			if commit == nil {
				installed, ok := m.opts.Registry.Get(context.WithoutCancel(ctx), man.ID)
				if ok && installed.Version == man.Version {
					return installed, plugin_mgr.PendingInstallation(installed, "runtime_activation", err)
				}
			}
			return plugin_mgr.Plugin{}, plugin_mgr.Wrap(plugin_mgr.CodeLifecycleError, err, plugin_mgr.WithOp("install_file.enable"))
		}
		installedState = plugin_mgr.StateEnabled
	}

	// 7) 直接返回“刚安装的版本”视图（避免读 current 造成显示老版本）
	return plugin_mgr.Plugin{
		Provider:             man.Provider,
		Revision:             revision,
		Migration:            desc.Migration,
		ID:                   man.ID,
		Version:              man.Version,
		State:                installedState,
		Runtime:              man.Runtime,
		Frontend:             man.Frontend,
		Endpoints:            man.Endpoints,
		RBAC:                 man.RBAC,
		Events:               man.Events,
		RequiredCapabilities: append([]string(nil), man.Capabilities.Required...),
		Paths:                desc.Paths,
		HostConfig:           hostCfg,
		InstallMetadata:      opts.Metadata,
		InstallOrigin:        opts.Origin.Normalized(),
		Name:                 man.Name, Description: man.Description, Metadata: man.Metadata,
	}, nil
}

func validateInstallPackagePlatform(man plugin_mgr.Manifest, root string) error {
	candidates := executableCompatibilityCandidates(man)
	for _, candidate := range candidates {
		if err := validateExecutableCompatibility(root, candidate, man.ID, man.Version); err != nil {
			return err
		}
	}
	return nil
}

func executableCompatibilityCandidates(man plugin_mgr.Manifest) []string {
	seen := map[string]bool{}
	var out []string
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || !isPluginPackageExecutablePath(path) || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	if man.Runtime.Kind == plugin_mgr.RuntimeKindProcess {
		add(man.Runtime.Entry)
	}
	if man.Frontend.Admin.Kind == plugin_mgr.FrontendKindProcess && man.Frontend.Admin.Process != nil {
		add(man.Frontend.Admin.Process.Entry)
	}
	if man.Migrations != nil {
		add(man.Migrations.Entry)
		add(man.Migrations.RollbackEntry)
	}
	return out
}

func isPluginPackageExecutablePath(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	if filepath.IsAbs(path) {
		return true
	}
	if strings.HasPrefix(path, ".") || strings.ContainsAny(path, `/\`) {
		return true
	}
	return false
}

func validateExecutableCompatibility(root, relPath, pluginID, version string) error {
	if filepath.IsAbs(relPath) {
		return plugin_mgr.NewError(
			plugin_mgr.CodeInvalidManifest,
			plugin_mgr.WithOp("install_file.platform_preflight"),
			plugin_mgr.WithPlugin(pluginID),
			plugin_mgr.WithVersion(version),
			plugin_mgr.WithPath(relPath),
			plugin_mgr.WithMsg("executable entry must be relative to plugin root"),
		)
	}
	cleanRel := filepath.Clean(relPath)
	if cleanRel == "." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) || cleanRel == ".." {
		return plugin_mgr.NewError(
			plugin_mgr.CodeInvalidManifest,
			plugin_mgr.WithOp("install_file.platform_preflight"),
			plugin_mgr.WithPlugin(pluginID),
			plugin_mgr.WithVersion(version),
			plugin_mgr.WithPath(relPath),
			plugin_mgr.WithMsg("executable entry escapes plugin root"),
		)
	}
	path := filepath.Join(root, cleanRel)
	info, err := os.Stat(path)
	if err != nil {
		return plugin_mgr.Wrap(
			plugin_mgr.CodeMissingFile,
			err,
			plugin_mgr.WithOp("install_file.platform_preflight"),
			plugin_mgr.WithPlugin(pluginID),
			plugin_mgr.WithVersion(version),
			plugin_mgr.WithPath(cleanRel),
		)
	}
	if info.IsDir() {
		return plugin_mgr.NewError(
			plugin_mgr.CodeInvalidManifest,
			plugin_mgr.WithOp("install_file.platform_preflight"),
			plugin_mgr.WithPlugin(pluginID),
			plugin_mgr.WithVersion(version),
			plugin_mgr.WithPath(cleanRel),
			plugin_mgr.WithMsg("executable entry is a directory"),
		)
	}
	format, osName, arch, err := detectExecutableFormat(path)
	if err != nil {
		return plugin_mgr.Wrap(
			plugin_mgr.CodeIOError,
			err,
			plugin_mgr.WithOp("install_file.platform_preflight"),
			plugin_mgr.WithPlugin(pluginID),
			plugin_mgr.WithVersion(version),
			plugin_mgr.WithPath(cleanRel),
		)
	}
	if format == "" {
		return nil
	}
	if osName != runtime.GOOS || arch != runtime.GOARCH {
		return plugin_mgr.NewError(
			plugin_mgr.CodeInvalidArg,
			plugin_mgr.WithOp("install_file.platform_preflight"),
			plugin_mgr.WithPlugin(pluginID),
			plugin_mgr.WithVersion(version),
			plugin_mgr.WithPath(cleanRel),
			plugin_mgr.WithMsg("incompatible executable %s: package target %s/%s (%s), host target %s/%s", cleanRel, osName, arch, format, runtime.GOOS, runtime.GOARCH),
		)
	}
	return nil
}

func detectExecutableFormat(path string) (format, osName, arch string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", "", err
	}
	defer f.Close()

	var hdr [20]byte
	n, err := f.Read(hdr[:])
	if err != nil && n == 0 {
		return "", "", "", err
	}
	if n < 4 {
		return "", "", "", nil
	}
	if hdr[0] == 0x7f && hdr[1] == 'E' && hdr[2] == 'L' && hdr[3] == 'F' {
		if n < 20 {
			return "elf", "", "", nil
		}
		machine := uint16(hdr[18]) | uint16(hdr[19])<<8
		switch machine {
		case 0x3e:
			return "elf", "linux", "amd64", nil
		case 0xb7:
			return "elf", "linux", "arm64", nil
		case 0x03:
			return "elf", "linux", "386", nil
		default:
			return "elf", "linux", fmt.Sprintf("machine-0x%x", machine), nil
		}
	}
	magicBE := uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3])
	magicLE := uint32(hdr[3])<<24 | uint32(hdr[2])<<16 | uint32(hdr[1])<<8 | uint32(hdr[0])
	switch magicBE {
	case 0xfeedface, 0xfeedfacf:
		if n < 8 {
			return "mach-o", "darwin", "", nil
		}
		cpuType := uint32(hdr[4])<<24 | uint32(hdr[5])<<16 | uint32(hdr[6])<<8 | uint32(hdr[7])
		return "mach-o", "darwin", machoArch(cpuType), nil
	case 0xcafebabe, 0xcafebabf:
		return "mach-o-fat", "darwin", "universal", nil
	}
	switch magicLE {
	case 0xfeedface, 0xfeedfacf:
		if n < 8 {
			return "mach-o", "darwin", "", nil
		}
		cpuType := uint32(hdr[7])<<24 | uint32(hdr[6])<<16 | uint32(hdr[5])<<8 | uint32(hdr[4])
		return "mach-o", "darwin", machoArch(cpuType), nil
	}
	return "", "", "", nil
}

func machoArch(cpuType uint32) string {
	switch cpuType {
	case 0x01000007:
		return "amd64"
	case 0x0100000c:
		return "arm64"
	case 0x00000007:
		return "386"
	default:
		return fmt.Sprintf("cpu-0x%x", cpuType)
	}
}

// 轻量目录拷贝（忽略 .git / .DS_Store）
func copyDir(src, dst string) error { return copyDirContext(context.Background(), src, dst) }
func copyDirContext(ctx context.Context, src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		base := filepath.Base(p)
		if base == ".git" || base == ".DS_Store" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, e := os.Open(p)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
		if e != nil {
			return e
		}
		_, e = io.Copy(budget.Writer(ctx, out), in)
		closed := out.Close()
		if e != nil {
			return e
		}
		return closed
	})
}

func ensureExecutableBits(root string) error {
	for _, rel := range []string{filepath.Join("bin", "plugin"), filepath.Join("bin", "migrate")} {
		path := filepath.Join(root, rel)
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.IsDir() {
			continue
		}
		if info.Mode()&0o111 == 0 {
			if err := os.Chmod(path, info.Mode()|0o755); err != nil {
				return err
			}
		}
	}
	return nil
}
