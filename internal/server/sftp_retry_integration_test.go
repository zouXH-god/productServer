package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type interruptUploadWriter struct {
	sftp.FileWriter
	connection    *ssh.ServerConn
	mu            *sync.Mutex
	interrupted   *bool
	resumedOffset *int64
}

func (w interruptUploadWriter) Filewrite(request *sftp.Request) (io.WriterAt, error) {
	file, err := w.FileWriter.Filewrite(request)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	resumed := *w.interrupted
	w.mu.Unlock()
	return &interruptUploadFile{WriterAt: file, owner: w, resumed: resumed, first: true}, nil
}

type interruptUploadFile struct {
	io.WriterAt
	owner          interruptUploadWriter
	resumed, first bool
}

func (f *interruptUploadFile) WriteAt(data []byte, offset int64) (int, error) {
	f.owner.mu.Lock()
	if f.first && f.resumed {
		*f.owner.resumedOffset = offset
	}
	f.first = false
	interrupt := !*f.owner.interrupted && offset >= 128*1024
	if interrupt {
		*f.owner.interrupted = true
	}
	f.owner.mu.Unlock()
	n, err := f.WriterAt.WriteAt(data, offset)
	if interrupt {
		// The server stored this packet, but the client never receives its ack.
		_ = f.owner.connection.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}
func (f *interruptUploadFile) Close() error {
	if closer, ok := f.WriterAt.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

func TestSFTPNodeReconnectsAndResumesAfterRealSSHDisconnect(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.SecretEncryptionKey = "12345678901234567890123456789012"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostPrivate)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	serverConfig.AddHostKey(signer)
	storage := sftp.InMemHandler()
	var mu sync.Mutex
	interrupted, resumedOffset := false, int64(-1)
	go func() {
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				connection, channels, requests, err := ssh.NewServerConn(socket, serverConfig)
				if err != nil {
					_ = socket.Close()
					return
				}
				defer connection.Close()
				go ssh.DiscardRequests(requests)
				for request := range channels {
					channel, requests, err := request.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range requests {
							_ = r.Reply(r.Type == "subsystem", nil)
						}
					}()
					handlers := storage
					handlers.FilePut = interruptUploadWriter{storage.FilePut, connection, &mu, &interrupted, &resumedOffset}
					server := sftp.NewRequestServer(channel, handlers)
					_ = server.Serve()
					_ = server.Close()
				}
			}()
		}
	}()
	var owner User
	a.db.First(&owner)
	project := Project{UserID: owner.ID, Name: "resume", Type: "scheduled"}
	if err := a.db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	password, err := encryptSecret(a.cfg.SecretEncryptionKey, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(strings.Split(listener.Addr().String(), ":")[1])
	connection := SSHConnection{UserID: owner.ID, Name: "resume-test", Host: "127.0.0.1", Port: port, Username: "test", AuthType: "password", PasswordEncrypted: password, TimeoutSeconds: 5}
	if err := a.db.Create(&connection).Error; err != nil {
		t.Fatal(err)
	}
	run := WorkflowRun{ProjectID: project.ID, Status: "running"}
	if err := a.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, work := filepath.Join(root, "input"), filepath.Join(root, "work")
	if err := os.MkdirAll(input, 0755); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("verified content"), 65536)
	if err := os.WriteFile(filepath.Join(input, "app.bin"), data, 0644); err != nil {
		t.Fatal(err)
	}
	log := &runLogger{path: filepath.Join(root, "run.jsonl"), db: a.db, runID: run.ID}
	node := WorkflowNode{ID: "upload", Type: "sftp_upload", Retries: 1, TimeoutSeconds: 30, Config: map[string]any{"connection_id": float64(connection.ID), "file_pattern": ".*", "destination": "/upload"}}
	result := executeRuntimeNode(context.Background(), a.db, a.cfg, run, project, Release{}, node, input, work, log, runtimeValues{}, "", nil)
	var stored WorkflowNodeRun
	a.db.Where("run_id = ?", run.ID).First(&stored)
	if !result.OK || stored.Status != "succeeded" || stored.Attempts != 2 {
		t.Fatalf("result=%+v node=%+v", result, stored)
	}
	mu.Lock()
	confirmedOffset := resumedOffset
	mu.Unlock()
	if confirmedOffset != 128*1024 {
		t.Fatalf("upload restarted or skipped unconfirmed data: resumed offset %d", confirmedOffset)
	}
	client, err := a.sshClient(connection.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	sf, err := sftp.NewClient(client)
	if err != nil {
		t.Fatal(err)
	}
	defer sf.Close()
	remote, err := sf.Open("/upload/app.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	actual, err := io.ReadAll(remote)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatalf("remote content mismatch: %v", err)
	}
	lines, err := os.ReadFile(log.path)
	if err != nil || !bytes.Contains(lines, []byte("断点续传")) {
		t.Fatalf("missing resume log: %v", err)
	}
}
