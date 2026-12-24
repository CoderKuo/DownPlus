package remote

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Only one immutable, synthetic file is visible through the test subsystem.
type sftpFixture struct {
	data    []byte
	info    os.FileInfo
	pin     string
	known   string
	raw     string
	auths   atomic.Int32
	resumed atomic.Bool
}

const resumeAt = 133117

func (f *sftpFixture) ReadAt(p []byte, off int64) (int, error) {
	if off == resumeAt {
		f.resumed.Store(true)
	}
	return bytes.NewReader(f.data).ReadAt(p, off)
}
func (f *sftpFixture) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	if r.Filepath != "/file name.bin" {
		return nil, os.ErrNotExist
	}
	return f, nil
}
func (f *sftpFixture) Filelist(*sftp.Request) (sftp.ListerAt, error) { return f, nil }
func (f *sftpFixture) ListAt(items []os.FileInfo, offset int64) (int, error) {
	if offset != 0 {
		return 0, io.EOF
	}
	items[0] = f.info
	return 1, io.EOF
}

func newSFTP(t *testing.T, data []byte) *sftpFixture {
	t.Helper()
	f := &sftpFixture{data: data}
	path := filepath.Join(t.TempDir(), "file name.bin")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	if f.info, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		f.auths.Add(1)
		if meta.User() != "Alice" || string(pass) != testPassword {
			return nil, errors.New("denied")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	addr := localServer(t, func(conn net.Conn) {
		server, channels, requests, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for ch := range channels {
			if ch.ChannelType() != "session" {
				ch.Reject(ssh.UnknownChannelType, "unsupported")
				continue
			}
			channel, reqs, err := ch.Accept()
			if err != nil {
				return
			}
			for req := range reqs {
				var msg struct{ Name string }
				ok := req.Type == "subsystem" && ssh.Unmarshal(req.Payload, &msg) == nil && msg.Name == "sftp"
				req.Reply(ok, nil)
				if ok {
					srv := sftp.NewRequestServer(channel, sftp.Handlers{FileGet: f, FileList: f})
					_ = srv.Serve()
					srv.Close()
					return
				}
			}
		}
	})
	f.raw = "sftp://" + addr + "/file%20name.bin"
	f.pin = ssh.FingerprintSHA256(signer.PublicKey())
	f.known = filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{addr}, signer.PublicKey()) + "\n"
	if err := os.WriteFile(f.known, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SetPassword(f.raw, "Alice", testPassword); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSFTPDownloadAndResume(t *testing.T) {
	data := payload(400 << 10)
	f := newSFTP(t, data)
	for _, tc := range []struct {
		name, pin string
		prefix    int
	}{{"known_hosts", "", 0}, {"pin", f.pin, resumeAt}} {
		t.Run(tc.name, func(t *testing.T) {
			p := prepared(t, f.raw, "Alice", tc.pin, data, tc.prefix)
			p.Task.ExpectedSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
			last, err := run(t, &Engine{knownHosts: f.known}, p)
			if err != nil || last.Checkpoint == nil || !last.Checkpoint.Sealed || last.SHA256 != p.Task.ExpectedSHA256 || last.Total != int64(len(data)) {
				t.Fatalf("SFTP download failed: %v %+v", err, last)
			}
			checkData(t, p.Task.Path(), data)
		})
	}
	if !f.resumed.Load() {
		t.Fatal("no read at resume offset")
	}
}

func TestSFTPHostKeysAndAuth(t *testing.T) {
	f := newSFTP(t, payload(1<<10))
	e := &Engine{knownHosts: f.known}
	p := prepared(t, f.raw, "Alice", "SHA256:"+strings.Repeat("A", 43), f.data, 25)
	_, err := run(t, e, p) // explicit wrong pin must override the correct known_hosts
	wantProblem(t, err, "certificate")
	p.Task.HostKey = ""
	if err := os.WriteFile(f.known, nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, e, p)
	wantProblem(t, err, "certificate")
	if f.auths.Load() != 0 {
		t.Fatal("unverified SSH host received a password")
	}
	p.Task.HostKey = f.pin
	if err := SetPassword(f.raw, "Alice", "incorrect"); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, e, p)
	wantProblem(t, err, "auth")
	checkData(t, p.Task.Partial(), f.data[:25])
	notPublished(t, p.Task)
}
