package plugin

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	budget "github.com/ArtisanCloud/PowerX/internal/infra/storage_budget"
	install "github.com/ArtisanCloud/PowerX/internal/service/plugin_install"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
)

func uploadInvalid() error {
	return dto.NewErrorWithCode(400, "PLUGIN_INSTALL_SOURCE_INVALID", "Invalid plugin package", nil)
}
func uploadPath(root, name string) (string, error) {
	if strings.Contains(name, "\\") || filepath.IsAbs(name) {
		return "", uploadInvalid()
	}
	clean := filepath.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", uploadInvalid()
	}
	return filepath.Join(root, clean), nil
}

type packageOpener interface {
	OpenStagedPackage(context.Context, string, install.StagedPackage) (io.ReadCloser, error)
}

// 预置包与普通上传互斥。仅允许两个单值确认字段，不能同时提交路径、文件或 URL。
func prepareTaskUpload(ctx context.Context, svc packageOpener, id string, form *multipart.Form) (string, func(), error) {
	if form == nil {
		return "", nil, uploadInvalid()
	}
	hashes, hasHash := form.Value["staged_package_sha256"]
	sizes, hasSize := form.Value["staged_package_bytes"]
	if !hasHash && !hasSize {
		return prepareInstallationUpload(ctx, form)
	}
	if len(form.File) != 0 || len(form.Value) != 2 || len(hashes) != 1 || len(sizes) != 1 {
		return "", nil, uploadInvalid()
	}
	size, err := strconv.ParseInt(sizes[0], 10, 64)
	if err != nil || strconv.FormatInt(size, 10) != sizes[0] || size <= 0 || size > install.MaxSourceBytes {
		return "", nil, uploadInvalid()
	}
	in, err := svc.OpenStagedPackage(ctx, id, install.StagedPackage{SHA256: hashes[0], Bytes: size})
	if err != nil {
		return "", nil, err
	}
	defer in.Close()
	return prepareInstallationSource(ctx, nil, in)
}

func prepareInstallationUpload(ctx context.Context, form *multipart.Form) (string, func(), error) {
	if form == nil {
		return "", nil, uploadInvalid()
	}
	if files := form.File["file"]; len(files) == 1 && len(form.File["files"]) == 0 {
		if !isSupportedPackageFile(files[0].Filename) {
			return "", nil, uploadInvalid()
		}
		in, err := files[0].Open()
		if err != nil {
			return "", nil, err
		}
		defer in.Close()
		return prepareInstallationSource(ctx, nil, in)
	}
	return prepareInstallationSource(ctx, form, nil)
}

func prepareInstallationSource(ctx context.Context, form *multipart.Form, archive io.Reader) (string, func(), error) {
	root, e := os.MkdirTemp("", "px-plugin-task-upload-*")
	if e != nil {
		return "", nil, e
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	var bytes int64
	var paths []string
	count := 0
	write := func(name string, size int64, reader io.Reader, executable bool) error {
		count++
		if count > 10000 || size < 0 || size > install.MaxSourceBytes-bytes {
			return uploadInvalid()
		}
		path, e := uploadPath(root, name)
		if e != nil {
			return e
		}
		if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		mode := os.FileMode(0600)
		if executable || isPluginExecutablePath(root, path) {
			mode = 0700
		}
		out, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if e != nil {
			return uploadInvalid()
		}
		n, err := io.Copy(budget.Writer(ctx, out), io.LimitReader(reader, size+1))
		closeErr := out.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if n != size {
			return uploadInvalid()
		}
		bytes += n
		paths = append(paths, name)
		return nil
	}
	if archive != nil {
		gz, e := gzip.NewReader(archive)
		if e != nil {
			return "", cleanup, uploadInvalid()
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		entries := 0
		for {
			hdr, e := tr.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", cleanup, uploadInvalid()
			}
			entries++
			if entries > 10000 {
				return "", cleanup, uploadInvalid()
			}
			if hdr.Typeflag == tar.TypeDir && filepath.Clean(hdr.Name) == "." {
				continue
			}
			path, e := uploadPath(root, hdr.Name)
			if e != nil {
				return "", cleanup, e
			}
			switch hdr.Typeflag {
			case tar.TypeDir:
				if e = os.MkdirAll(path, 0700); e != nil {
					return "", cleanup, e
				}
			case tar.TypeReg, tar.TypeRegA:
				if e = write(hdr.Name, hdr.Size, tr, hdr.Mode&0111 != 0); e != nil {
					return "", cleanup, e
				}
			default:
				return "", cleanup, uploadInvalid()
			}
		}
	} else {
		if form == nil {
			return "", cleanup, uploadInvalid()
		}
		files := form.File["files"]
		if len(files) == 0 || len(files) > 10000 {
			return "", cleanup, uploadInvalid()
		}
		hints := uploadedDirRelPaths(form)
		if len(hints) != 0 && len(hints) != len(files) {
			return "", cleanup, uploadInvalid()
		}
		for i, header := range files {
			name := header.Filename
			if len(hints) > 0 {
				name = hints[i]
			}
			in, e := header.Open()
			if e != nil {
				return "", cleanup, e
			}
			e = write(name, header.Size, in, false)
			_ = in.Close()
			if e != nil {
				return "", cleanup, e
			}
		}
	}
	source := root
	if !hasManifest(source) {
		source = detectUploadedRoot(root, paths)
	}
	if !hasManifest(source) {
		return "", cleanup, uploadInvalid()
	}
	if e = ensureBackendBinsExecutable(source); e != nil {
		return "", cleanup, e
	}
	return source, cleanup, nil
}
