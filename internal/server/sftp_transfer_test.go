package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// Faults include bytes stored remotely whose acknowledgments were lost.
type uploadTestFS struct {
	root                                                string
	failAt, unacknowledged, closeFailures, bytesWritten int
	flags                                               []int
	seeks                                               []int64
	mkdirError                                          error
}

func (fs *uploadTestFS) name(remote string) string {
	return filepath.Join(fs.root, filepath.FromSlash(remote))
}
func (fs *uploadTestFS) MkdirAll(remote string) error {
	if fs.mkdirError != nil {
		return fs.mkdirError
	}
	return os.MkdirAll(fs.name(remote), 0755)
}
func (fs *uploadTestFS) Stat(remote string) (os.FileInfo, error) { return os.Stat(fs.name(remote)) }
func (fs *uploadTestFS) OpenUpload(remote string, flags int) (uploadRemoteFile, error) {
	f, err := os.OpenFile(fs.name(remote), flags, 0644)
	if err != nil {
		return nil, err
	}
	fs.flags = append(fs.flags, flags)
	return &uploadTestFile{File: f, fs: fs}, nil
}

type uploadTestFile struct {
	*os.File
	fs *uploadTestFS
}

func (f *uploadTestFile) Write(data []byte) (int, error) {
	if f.fs.failAt > 0 && len(data) > f.fs.failAt {
		confirmed := f.fs.failAt
		n, err := f.File.Write(data[:confirmed+f.fs.unacknowledged])
		f.fs.bytesWritten += n
		f.fs.failAt = 0
		if err != nil {
			return n, err
		}
		return confirmed, io.ErrUnexpectedEOF
	}
	n, err := f.File.Write(data)
	f.fs.bytesWritten += n
	return n, err
}
func (f *uploadTestFile) Seek(offset int64, whence int) (int64, error) {
	f.fs.seeks = append(f.fs.seeks, offset)
	return f.File.Seek(offset, whence)
}
func (f *uploadTestFile) Close() error {
	err := f.File.Close()
	if f.fs.closeFailures > 0 {
		f.fs.closeFailures--
		return io.ErrUnexpectedEOF
	}
	return err
}
func uploadFixture(t *testing.T, data []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "input.bin")
	if err := os.WriteFile(name, data, 0644); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestSFTPResumesConfirmedPrefixAndSkipsCompletedFile(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 65536)
	local := uploadFixture(t, data)
	fs := &uploadTestFS{root: t.TempDir(), failAt: 64 * 1024, unacknowledged: 16 * 1024}
	ctx := withUploadProgress(context.Background())
	if err := transferSFTPFile(ctx, fs, local, "dist/app.bin", "upload", nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected disconnect, got %v", err)
	}
	partial, _ := os.ReadFile(fs.name("dist/app.bin"))
	if len(partial) != 80*1024 {
		t.Fatalf("partial=%d", len(partial))
	}
	if err := transferSFTPFile(ctx, fs, local, "dist/app.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
	actual, _ := os.ReadFile(fs.name("dist/app.bin"))
	if !bytes.Equal(actual, data) {
		t.Fatal("resumed file is corrupted")
	}
	if fs.bytesWritten != len(data)+16*1024 || len(fs.seeks) != 1 || fs.seeks[0] != 64*1024 || fs.flags[1]&os.O_TRUNC != 0 {
		t.Fatalf("transfer restarted: written=%d seeks=%v flags=%v", fs.bytesWritten, fs.seeks, fs.flags)
	}
	// A later file fails; retrying the node must skip the earlier completed file.
	fs.failAt = 32 * 1024
	if err := transferSFTPFile(ctx, fs, local, "dist/second.bin", "upload", nil); err == nil {
		t.Fatal("expected second file failure")
	}
	opens := len(fs.flags)
	if err := transferSFTPFile(ctx, fs, local, "dist/app.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
	if len(fs.flags) != opens {
		t.Fatal("completed file was uploaded again")
	}
	if err := transferSFTPFile(ctx, fs, local, "dist/second.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
	if err := transferSFTPFile(withUploadProgress(context.Background()), fs, local, "dist/app.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
	if fs.flags[len(fs.flags)-1]&os.O_TRUNC == 0 {
		t.Fatal("new task reused previous task's checkpoint")
	}
}

func TestSFTPResumeHandlesMissingRemoteAndChangedSource(t *testing.T) {
	for _, mode := range []string{"removed", "shortened", "source_changed"} {
		t.Run(mode, func(t *testing.T) {
			data := bytes.Repeat([]byte("original"), 65536)
			local := uploadFixture(t, data)
			fs := &uploadTestFS{root: t.TempDir(), failAt: 64 * 1024}
			ctx := withUploadProgress(context.Background())
			if err := transferSFTPFile(ctx, fs, local, "app.bin", "upload", nil); err == nil {
				t.Fatal("expected interruption")
			}
			switch mode {
			case "removed":
				if err := os.Remove(fs.name("app.bin")); err != nil {
					t.Fatal(err)
				}
			case "shortened":
				if err := os.Truncate(fs.name("app.bin"), 16*1024); err != nil {
					t.Fatal(err)
				}
			case "source_changed":
				data = []byte("new source")
				if err := os.WriteFile(local, data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := transferSFTPFile(ctx, fs, local, "app.bin", "upload", nil); err != nil {
				t.Fatal(err)
			}
			actual, _ := os.ReadFile(fs.name("app.bin"))
			if !bytes.Equal(actual, data) {
				t.Fatal("remote file does not match source")
			}
		})
	}
}

func TestSFTPCloseFailureAndCancellation(t *testing.T) {
	data := []byte("uploaded but close reply was lost")
	local := uploadFixture(t, data)
	fs := &uploadTestFS{root: t.TempDir(), closeFailures: 1}
	ctx := withUploadProgress(context.Background())
	if err := transferSFTPFile(ctx, fs, local, "app.bin", "upload", nil); err == nil {
		t.Fatal("close error ignored")
	}
	if err := transferSFTPFile(ctx, fs, local, "app.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
	if fs.bytesWritten != len(data) {
		t.Fatal("close retry resent complete file")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := transferSFTPFile(cancelled, fs, local, "app.bin", "upload", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	start := time.Now()
	if err := waitUploadRetry(cancelled, "sftp_upload", 5); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancellation waited for retry delay")
	}
	fs.mkdirError = errors.New("permission denied")
	if err := transferSFTPFile(ctx, fs, local, "other.bin", "upload", nil); !errors.Is(err, fs.mkdirError) {
		t.Fatal("ignored directory error")
	}
}

func TestSFTPTransferAdapterWithRealServer(t *testing.T) {
	root := t.TempDir()
	connect := func() *sftp.Client {
		t.Helper()
		clientConn, serverConn := net.Pipe()
		server, err := sftp.NewServer(serverConn, sftp.WithServerWorkingDirectory(root))
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = server.Serve(); _ = server.Close() }()
		client, err := sftp.NewClientPipe(clientConn, clientConn, sftp.UseConcurrentWrites(false))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
		return client
	}
	data := bytes.Repeat([]byte("sftp packet data"), 65536)
	local := uploadFixture(t, data)
	ctx := withUploadProgress(context.Background())
	info, _ := os.Stat(local)
	ctx.Value(uploadProgressKey{}).(uploadProgressMap)[local+"\x00app.bin"] = &uploadProgress{size: info.Size(), modified: info.ModTime(), confirmed: 64 * 1024}
	if err := os.WriteFile(filepath.Join(root, "app.bin"), append(append([]byte{}, data[:64*1024]...), []byte("unacknowledged tail")...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := sftpFile(ctx, connect(), local, "app.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
	actual, _ := os.ReadFile(filepath.Join(root, "app.bin"))
	if !bytes.Equal(actual, data) {
		t.Fatal("real SFTP resumed file corrupted")
	}
	if err := sftpFile(ctx, connect(), local, "app.bin", "upload", nil); err != nil {
		t.Fatal(err)
	}
}

func TestUploadRetryDefaultsAndValidation(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{`{"id":"upload","type":"sftp_upload","config":{}}`, 5},
		{`{"id":"upload","type":"sftp_extract"}`, 5},
		{`{"id":"upload","type":"sftp_upload","retries":0}`, 0},
		{`{"id":"upload","type":"sftp_extract","retries":3}`, 3},
		{`{"id":"upload","type":"ssh_command"}`, 0},
	} {
		var node WorkflowNode
		if err := json.Unmarshal([]byte(tc.raw), &node); err != nil {
			t.Fatal(err)
		}
		if node.ID != "upload" || node.Retries != tc.want {
			t.Fatalf("decoded %+v, want retries=%d", node, tc.want)
		}
	}
	for _, invalid := range []int{-1, 11} {
		if validateDefinition(WorkflowDefinition{Nodes: []WorkflowNode{{ID: "upload", Type: "sftp_upload", Retries: invalid}}}) {
			t.Fatalf("accepted retry count %d", invalid)
		}
	}
}

func TestUploadRetryExhaustionFailsNodeAndRun(t *testing.T) {
	a, _ := testApp(t)
	cfg := a.cfg
	cfg.WorkerHeartbeat, cfg.WorkerLease = time.Second, time.Minute
	var owner User
	a.db.First(&owner)
	project := Project{UserID: owner.ID, Name: "retry", Type: "scheduled"}
	if err := a.db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	workflow := Workflow{ProjectID: project.ID, Name: "upload", Definition: `{"nodes":[{"id":"upload","type":"sftp_upload","timeout_seconds":60,"config":{"connection_id":99999,"file_pattern":".*","destination":"/tmp"}}],"edges":[]}`}
	if err := a.db.Create(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	run, err := createEmptyRun(a.db, cfg, workflow, project, "manual", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	executeRunV2(a.db, cfg, "retry-test", run)
	var node WorkflowNodeRun
	if err := a.db.Where("run_id = ?", run.ID).First(&node).Error; err != nil {
		t.Fatal(err)
	}
	a.db.First(&run, run.ID)
	if node.Status != "failed" || node.Attempts != 6 || !strings.Contains(node.ErrorSummary, "重试上限") || run.Status != "failed" {
		t.Fatalf("node=%+v run=%+v", node, run)
	}
}
