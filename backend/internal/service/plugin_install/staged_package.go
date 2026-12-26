package plugininstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"

	budget "github.com/ArtisanCloud/PowerX/internal/infra/storage_budget"
	"golang.org/x/sys/unix"
)

// StagedPackage 是 Root 对本地任务的确认。客户端只能提交整包摘要和长度。
type StagedPackage struct {
	SHA256 string
	Bytes  int64
}

// OpenStagedPackage 仅为原任务的 Root 提供已核验的压缩包快照，调用方负责关闭。
// 入队前仍须经过与 multipart 相同的解包、AcceptSource 和执行期复核。
func (s *Service) OpenStagedPackage(ctx context.Context, id string, pkg StagedPackage) (io.ReadCloser, error) {
	if s == nil || s.opts.Disabled || (s.opts.RequireWorker && !s.running.Load()) {
		return nil, problem(503, "PLUGIN_INSTALL_WORKER_DISABLED")
	}
	row, err := s.owned(ctx, id)
	if err != nil {
		return nil, err
	}
	if row.SourceKind != "local" || row.Status != "awaiting_upload" {
		return nil, problem(409, "PLUGIN_INSTALL_SOURCE_NOT_EXPECTED")
	}
	in, err := s.input(row)
	if err != nil || in.SourceKind != row.SourceKind || in.RequestID != row.RequestID ||
		in.PluginID != row.PluginID || in.Version != row.Version ||
		(in.SHA256 != "" && !strings.EqualFold(in.SHA256, pkg.SHA256)) {
		return nil, problem(409, "PLUGIN_INSTALL_INTENT_INVALID")
	}
	return stagedSnapshot(ctx, s.opts.PackageInbox, id, pkg)
}

// 从根目录逐级打开，拒绝目录或文件链接。目录由运维指定，文件名只取规范的任务 UUID。
func openInbox(dir, id string) (*os.File, error) {
	if dir == "" {
		return nil, problem(409, "PLUGIN_INSTALL_INBOX_DISABLED")
	}
	unsafe := problem(409, "PLUGIN_INSTALL_INBOX_UNSAFE")
	if !canonicalID(id) || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return nil, unsafe
	}
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW
	fd, err := unix.Open("/", flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, unsafe
	}
	for _, component := range strings.Split(dir[1:], "/") {
		next, err := unix.Openat(fd, component, flags|unix.O_DIRECTORY, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, unsafe
		}
		fd = next
	}
	defer unix.Close(fd)
	var parent, file unix.Stat_t
	if unix.Fstat(fd, &parent) != nil || parent.Mode&0077 != 0 {
		return nil, unsafe
	}
	pkg, err := unix.Openat(fd, id+".tar.gz", flags|unix.O_NONBLOCK, 0)
	if err == unix.ENOENT {
		return nil, problem(404, "PLUGIN_INSTALL_STAGED_PACKAGE_NOT_FOUND")
	}
	if err != nil {
		return nil, unsafe
	}
	if unix.Fstat(pkg, &file) != nil || file.Mode&unix.S_IFMT != unix.S_IFREG ||
		file.Mode&07777 != 0400 || file.Nlink != 1 || file.Uid != parent.Uid {
		_ = unix.Close(pkg)
		return nil, unsafe
	}
	return os.NewFile(uintptr(pkg), "staged-package"), nil
}

func stagedSnapshot(ctx context.Context, dir, id string, pkg StagedPackage) (io.ReadCloser, error) {
	if pkg.Bytes <= 0 || pkg.Bytes > MaxSourceBytes || len(pkg.SHA256) != sha256.Size*2 {
		return nil, problem(400, "PLUGIN_INSTALL_STAGED_PACKAGE_INVALID")
	}
	if _, err := hex.DecodeString(pkg.SHA256); err != nil || pkg.SHA256 != strings.ToLower(pkg.SHA256) {
		return nil, problem(400, "PLUGIN_INSTALL_STAGED_PACKAGE_INVALID")
	}
	src, err := openInbox(dir, id)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	mismatch := problem(409, "PLUGIN_INSTALL_STAGED_PACKAGE_MISMATCH")
	if info, err := src.Stat(); err != nil || info.Size() != pkg.Bytes {
		return nil, mismatch
	}
	// 快照打开即取消目录项。校验后只消费同一描述符，避免再次按路径打开时文件已替换。
	tmp, err := os.CreateTemp("", "px-plugin-confirm-*")
	if err != nil {
		return nil, problem(503, "PLUGIN_INSTALL_STAGING_UNAVAILABLE")
	}
	if err := os.Remove(tmp.Name()); err != nil {
		_ = tmp.Close()
		return nil, problem(503, "PLUGIN_INSTALL_STAGING_UNAVAILABLE")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(budget.Writer(ctx, tmp), h), io.LimitReader(sourceReader{ctx, src}, pkg.Bytes+1))
	if err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if n != pkg.Bytes || hex.EncodeToString(h.Sum(nil)) != pkg.SHA256 {
		_ = tmp.Close()
		return nil, mismatch
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		_ = tmp.Close()
		return nil, problem(503, "PLUGIN_INSTALL_STAGING_UNAVAILABLE")
	}
	return tmp, nil
}
