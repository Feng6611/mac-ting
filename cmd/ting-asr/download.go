package main

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ting/internal/model"
)

const (
	downloadInterval = 250 * time.Millisecond
	downloadTimeout  = 30 * time.Second
	stagingDir       = ".downloads"
	part             = stagingDir + "/download.part"
	staging          = stagingDir + "/extracted"
)

func mirrorURL(canonical, mirror string) string {
	if mirror == "" {
		return canonical
	}
	if strings.Contains(mirror, "{url}") {
		return strings.ReplaceAll(mirror, "{url}", canonical)
	}
	return strings.TrimRight(mirror, "/") + "/" + canonical
}

func download(ctx context.Context, modelsDir string, spec model.ModelSpec, mirror string, emit emitter) error {
	if spec.Assets == nil {
		return errors.New("模型缺少资源列表")
	}
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(modelsDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(stagingDir, 0o700); err != nil {
		return err
	}
	info, err := root.Lstat(stagingDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("下载暂存路径必须为目录")
	}
	lock, err := root.OpenFile(stagingDir+"/.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockDownload(ctx, lock); err != nil {
		return err
	}

	// Clean up files left by a previous process that was terminated.
	for _, name := range []string{part, staging} {
		if err := root.RemoveAll(name); err != nil {
			return err
		}
		defer root.RemoveAll(name)
	}
	for _, asset := range spec.Assets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := installAsset(ctx, root, asset, mirror, emit); err != nil {
			return fmt.Errorf("%s: %w", asset.ID, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	emit(model.WorkerEvent{Type: "done", Message: "模型下载完成"})
	return nil
}

func lockDownload(ctx context.Context, lock *os.File) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func assetReady(root *os.Root, target string, checks []string) bool {
	if len(checks) == 0 {
		return false
	}
	for _, name := range checks {
		if !nonemptyFile(root, filepath.Join(target, name)) {
			return false
		}
	}
	return true
}

func installAsset(ctx context.Context, root *os.Root, asset model.ModelAsset, mirror string, emit emitter) error {
	target := filepath.Clean(asset.TargetDir)
	top, _, _ := strings.Cut(target, "/")
	if !localPath(asset.TargetDir) || target == "." || strings.EqualFold(top, stagingDir) {
		return fmt.Errorf("不安全的资源路径：%s", asset.TargetDir)
	}
	for _, name := range asset.CheckFiles {
		if !localPath(name) || filepath.Clean(name) == "." {
			return fmt.Errorf("不安全的校验路径：%s", name)
		}
	}
	if assetReady(root, target, asset.CheckFiles) {
		emit(model.WorkerEvent{Type: "status", Stage: "already_installed", Message: "已安装 " + asset.ID})
		return nil
	}
	canonical, err := url.Parse(asset.URL)
	if err != nil {
		return err
	}
	filename := path.Base(canonical.Path)
	if !localPath(filename) || filename == "." || asset.ID != filepath.Base(asset.ID) || !localPath(asset.ID) || asset.ID == "." {
		return fmt.Errorf("无效的模型资源：%s", asset.ID)
	}
	if asset.Archive != "none" && asset.Archive != "tar.bz2" {
		return fmt.Errorf("不支持的压缩格式：%s", asset.Archive)
	}

	emit(model.WorkerEvent{Type: "status", Stage: "downloading", Message: "正在下载 " + asset.ID})
	file, err := root.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(part)
	err = downloadFile(ctx, mirrorURL(asset.URL, mirror), file, filename, emit)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if asset.Archive == "tar.bz2" {
		return installArchive(ctx, root, target, asset.CheckFiles)
	}

	if len(asset.CheckFiles) == 0 {
		return errors.New("下载资源缺少校验文件列表")
	}
	for _, name := range asset.CheckFiles {
		prospective := filepath.Join(target, name)
		if filepath.Clean(name) == filename {
			prospective = part
		}
		if !nonemptyFile(root, prospective) {
			return fmt.Errorf("下载资源缺少所需文件：%s", name)
		}
	}
	if err := root.MkdirAll(target, 0o755); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return root.Rename(part, filepath.Join(target, filename))
}

func downloadFile(ctx context.Context, address string, output io.Writer, filename string, emit emitter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// An idle timeout covers response headers and stalled reads while allowing
	// large downloads whose total transfer time exceeds 30 seconds.
	idle := time.AfterFunc(downloadTimeout, cancel)
	defer idle.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Ting-Worker/0.1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", res.Status)
	}
	total := max(0, res.ContentLength)
	var downloaded int64
	var lastReport time.Time
	report := func(percent int) {
		emit(model.WorkerEvent{Type: "progress", File: filename, Downloaded: downloaded,
			TotalBytes: total, Percent: percent, Message: "正在下载 " + filename})
		lastReport = time.Now()
	}

	buf := make([]byte, 256*1024)
	for {
		idle.Reset(downloadTimeout)
		n, readErr := io.ReadFull(res.Body, buf)
		idle.Stop()
		if n > 0 {
			if _, err := output.Write(buf[:n]); err != nil {
				return err
			}
			downloaded += int64(n)
			if time.Since(lastReport) >= downloadInterval && (total == 0 || downloaded < total) {
				percent := 0
				if total > 0 {
					percent = int(downloaded * 100 / total)
				}
				report(percent)
			}
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if downloaded == 0 || (total > 0 && downloaded != total) {
		return fmt.Errorf("下载文件大小不完整：%s", filename)
	}
	if remaining := downloadInterval - time.Since(lastReport); remaining > 0 {
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	report(100)
	return nil
}

type contextReader struct {
	context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func extractTarBZ2(ctx context.Context, source io.Reader, dest *os.Root) error {
	compressed := bzip2.NewReader(contextReader{ctx, source})
	data := contextReader{ctx, compressed}
	archive := tar.NewReader(data)
	for {
		entry, err := archive.Next()
		if err == io.EOF {
			// Read through the bzip2 checksum before accepting the archive.
			_, err := io.Copy(io.Discard, data)
			return err
		}
		if err != nil {
			return err
		}
		if !localPath(entry.Name) {
			return fmt.Errorf("不安全的路径：%s", entry.Name)
		}
		switch entry.Typeflag {
		case tar.TypeDir:
			if err := dest.MkdirAll(entry.Name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := dest.MkdirAll(filepath.Dir(entry.Name), 0o755); err != nil {
				return err
			}
			file, err := dest.OpenFile(entry.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(file, archive)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("压缩包含有不支持的条目：%s", entry.Name)
		}
	}
}

func installArchive(ctx context.Context, root *os.Root, target string, checks []string) error {
	if err := root.Mkdir(staging, 0o700); err != nil {
		return err
	}
	defer root.RemoveAll(staging)
	extracted, err := root.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer extracted.Close()
	file, err := root.Open(part)
	if err != nil {
		return err
	}
	err = extractTarBZ2(ctx, file, extracted)
	file.Close()
	if err != nil {
		return err
	}

	source := filepath.Join(staging, filepath.Base(target))
	if !assetReady(root, source, checks) {
		source = staging
		if !assetReady(root, source, checks) {
			return fmt.Errorf("压缩包缺少所需文件：%s", filepath.Base(target))
		}
	}
	if err := root.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := root.Lstat(target); errors.Is(err, os.ErrNotExist) {
		return root.Rename(source, target)
	} else if err != nil {
		return err
	}

	// Exchange the complete candidate with the old installation in a single
	// operation. If the exchange fails, the old installation stays in place.
	sourceDir, err := root.Open(filepath.Dir(source))
	if err != nil {
		return err
	}
	defer sourceDir.Close()
	targetDir, err := root.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer targetDir.Close()
	return unix.RenameatxNp(int(sourceDir.Fd()), filepath.Base(source),
		int(targetDir.Fd()), filepath.Base(target), unix.RENAME_SWAP)
}
