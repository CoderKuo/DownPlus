package remote

import (
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"downplus/internal/engine"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func validFingerprint(pin string) bool {
	raw, ok := strings.CutPrefix(pin, "SHA256:")
	decoded, err := base64.RawStdEncoding.Strict().DecodeString(raw)
	return ok && len(raw) == 43 && err == nil && len(decoded) == 32
}

func (tr *transport) verifier() (ssh.HostKeyCallback, error) {
	invalid := engine.ProblemFor("certificate", "SFTP 主机未知、指纹不匹配或已吊销，请核实主机密钥")
	if tr.pin != "" {
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != tr.pin {
				return invalid
			}
			return nil
		}, nil
	}
	path := tr.engine.knownHosts
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, invalid
		}
		path = filepath.Join(home, ".ssh", "known_hosts")
	}
	check, err := knownhosts.New(path)
	if err != nil {
		return nil, engine.ProblemFor("certificate", "无法读取 SSH known_hosts，请检查文件或指定可信主机指纹")
	}
	return func(host string, addr net.Addr, key ssh.PublicKey) error {
		if err := check(host, addr, key); err != nil {
			return invalid
		}
		return nil
	}, nil
}

func (s *stream) openSFTP() error {
	check, err := s.tr.verifier()
	if err != nil {
		return err
	}
	ep := s.tr.ep
	password, err := s.tr.password()
	if err != nil {
		return err
	}
	raw, err := s.dial(ep.addr)
	if err != nil {
		return err
	}
	cfg := &ssh.ClientConfig{User: ep.username, HostKeyCallback: check, Auth: []ssh.AuthMethod{ssh.Password(password)}}
	conn, channels, requests, err := ssh.NewClientConn(raw, ep.addr, cfg)
	if err != nil {
		if strings.Contains(err.Error(), "ssh: unable to authenticate") {
			return engine.ProblemFor("auth", "SFTP 登录失败，请检查账号和密码")
		}
		return err
	}
	client := ssh.NewClient(conn, channels, requests)
	s.cleanup = append(s.cleanup, func() { client.Close() })
	fs, err := sftp.NewClient(client)
	if err != nil {
		return err
	}
	s.cleanup = append(s.cleanup, func() { fs.Close() })
	file, err := fs.Open(ep.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return engine.ProblemFor("auth", "SFTP 文件不存在或没有访问权限")
		}
		return err
	}
	// Stat the open handle, not a path that might have been replaced.
	st, err := file.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() < 0 {
		return engine.ProblemFor("auth", "请选择 SFTP 普通文件")
	}
	if err := s.metadata(st.Size(), st.ModTime()); err != nil || s.unsatisfied() {
		return err
	}
	if pos, err := file.Seek(s.start, io.SeekStart); err != nil || pos != s.start {
		return rangeError()
	}
	s.reader = file
	s.finish = func() error {
		current, err := file.Stat()
		if err != nil {
			return err
		}
		if current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime()) {
			return changed()
		}
		return file.Close()
	}
	return nil
}
