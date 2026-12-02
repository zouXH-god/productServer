package server

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/pkg/sftp"
)

// A node owns one progress map across all of its attempts. Progress is never
// inferred from unrelated pre-existing files, or shared with a different run.
type uploadProgressKey struct{}
type uploadProgress struct {
	size          int64
	modified      time.Time
	confirmed     int64
	complete      bool
	remoteModTime time.Time
}
type uploadProgressMap map[string]*uploadProgress

func withUploadProgress(ctx context.Context) context.Context {
	return context.WithValue(ctx, uploadProgressKey{}, uploadProgressMap{})
}

type uploadRemoteFile interface {
	io.Writer
	io.Seeker
	io.Closer
	Stat() (os.FileInfo, error)
	Truncate(int64) error
}
type uploadFileSystem interface {
	MkdirAll(string) error
	Stat(string) (os.FileInfo, error)
	OpenUpload(string, int) (uploadRemoteFile, error)
}
type sftpUploadFileSystem struct{ *sftp.Client }

func (fs sftpUploadFileSystem) OpenUpload(name string, flags int) (uploadRemoteFile, error) {
	return fs.OpenFile(name, flags)
}

func transferSFTPFile(ctx context.Context, fs uploadFileSystem, local, remote, nodeKey string, log *runLogger) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(local)
	if err != nil {
		return err
	}
	defer in.Close()
	source, err := in.Stat()
	if err != nil {
		return err
	}
	progress := &uploadProgress{size: source.Size(), modified: source.ModTime()}
	known := false
	if entries, ok := ctx.Value(uploadProgressKey{}).(uploadProgressMap); ok {
		key := local + "\x00" + remote
		previous := entries[key]
		if previous != nil && previous.size == source.Size() && previous.modified.Equal(source.ModTime()) {
			progress, known = previous, true
		} else {
			entries[key] = progress
		}
	}
	if err := fs.MkdirAll(pathDirRemote(remote)); err != nil {
		return err
	}
	if known {
		info, statErr := fs.Stat(remote)
		if statErr != nil && !os.IsNotExist(statErr) {
			return statErr
		}
		if statErr == nil && info.IsDir() {
			return fmt.Errorf("remote upload path is a directory: %s", remote)
		}
		if progress.complete && statErr == nil && info.Size() == progress.size && info.ModTime().Equal(progress.remoteModTime) {
			stageLog(log, nodeKey, fmt.Sprintf("跳过已完成上传的文件：%s（%s）", remote, humanBytes(progress.size)))
			return nil
		}
		if progress.complete || os.IsNotExist(statErr) {
			progress.confirmed = 0
		} else if info.Size() < progress.confirmed {
			progress.confirmed = info.Size()
		}
	}
	progress.complete = false
	flags := os.O_CREATE | os.O_WRONLY
	if progress.confirmed == 0 {
		flags |= os.O_TRUNC
	}
	out, err := fs.OpenUpload(remote, flags)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()
	if progress.confirmed > 0 {
		// A lost reply can leave an unacknowledged tail. Discard it so only a
		// contiguous prefix confirmed by successful SFTP replies is retained.
		info, err := out.Stat()
		if err != nil {
			return err
		}
		if info.Size() != progress.confirmed {
			if err := out.Truncate(progress.confirmed); err != nil {
				return err
			}
		}
		if _, err := in.Seek(progress.confirmed, io.SeekStart); err != nil {
			return err
		}
		if _, err := out.Seek(progress.confirmed, io.SeekStart); err != nil {
			return err
		}
		stageLog(log, nodeKey, fmt.Sprintf("断点续传 %s：从 %s / %s 继续", remote, humanBytes(progress.confirmed), humanBytes(progress.size)))
	} else {
		stageLog(log, nodeKey, fmt.Sprintf("开始上传 %s（%s）", remote, humanBytes(progress.size)))
	}
	lastReport := time.Now()
	buffer := make([]byte, 256*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := in.Read(buffer)
		if n > 0 {
			written, writeErr := out.Write(buffer[:n])
			progress.confirmed += int64(written)
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
			if log != nil && (time.Since(lastReport) >= 500*time.Millisecond || progress.confirmed == progress.size) {
				percent := float64(0)
				if progress.size > 0 {
					percent = float64(progress.confirmed) * 100 / float64(progress.size)
				}
				log.write(nodeKey, "progress", fmt.Sprintf("上传进度 %.1f%%（%s / %s）", percent, humanBytes(progress.confirmed), humanBytes(progress.size)))
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	err = out.Close()
	closed = true
	if err != nil {
		return err
	}
	info, err := fs.Stat(remote)
	if err != nil {
		return err
	}
	if info.Size() != progress.size {
		return fmt.Errorf("remote file size mismatch: expected %d, got %d", progress.size, info.Size())
	}
	progress.complete, progress.remoteModTime = true, info.ModTime()
	stageLog(log, nodeKey, fmt.Sprintf("上传完成：%s（%s）", remote, humanBytes(progress.confirmed)))
	return nil
}

func waitUploadRetry(ctx context.Context, nodeType string, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !uploadNode(nodeType) || attempt <= 1 {
		return nil
	}
	delay := attempt - 1
	if delay > 5 {
		delay = 5
	}
	timer := time.NewTimer(time.Duration(delay) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
