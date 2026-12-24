package remote

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/textproto"
	"time"

	"downplus/internal/engine"
	"github.com/jlaffaye/ftp"
)

func (s *stream) connectFTP() (*ftp.ServerConn, error) {
	ep := s.tr.ep
	user := ep.username
	if user == "" {
		user = "anonymous"
	}
	password, err := s.tr.password()
	if err != nil {
		return nil, err
	}
	var config *tls.Config
	var control net.Conn
	dial := func(_ string, addr string) (net.Conn, error) {
		conn, err := s.dial(addr)
		if err != nil {
			return nil, err
		}
		if control == nil {
			// The FTP library upgrades the control channel after AUTH TLS.
			control = conn
			return conn, nil
		}
		// A custom dial function bypasses the library's TLS wrapper on data
		// sockets. Handshake lazily, only after REST/RETR on the control socket.
		if config != nil {
			return tls.Client(conn, config), nil
		}
		return conn, nil
	}
	options := []ftp.DialOption{ftp.DialWithDialFunc(dial), ftp.DialWithShutTimeout(15 * time.Second), ftp.DialWithTrustPasvIP(false)}
	if ep.scheme == "ftps" {
		config = &tls.Config{ServerName: ep.host, RootCAs: s.tr.engine.roots, MinVersion: tls.VersionTLS12, ClientSessionCache: tls.NewLRUClientSessionCache(2)}
		options = append(options, ftp.DialWithExplicitTLS(config))
	}
	c, err := ftp.Dial(ep.addr, options...)
	var status *textproto.Error
	if err != nil {
		if config != nil && errors.As(err, &status) && status.Code >= 500 {
			return nil, engine.ProblemFor("certificate", "服务器拒绝显式 FTPS，未降级为明文登录")
		}
		return nil, err
	}
	if err := c.Login(user, password); err != nil {
		var cert *tls.CertificateVerificationError
		var network net.Error
		if errors.As(err, &cert) || errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			(errors.As(err, &status) && status.Code >= 400 && status.Code < 500 && status.Code != ftp.StatusInvalidCredentials) {
			return nil, err
		}
		return nil, engine.ProblemFor("auth", "FTP 登录或数据保护协商失败，请检查账号及服务器设置")
	}
	return c, nil
}

func (s *stream) retrieve(c *ftp.ServerConn, offset int64) (*ftp.Response, error) {
	r, err := c.RetrFrom(s.tr.ep.path, uint64(offset))
	var status *textproto.Error
	if errors.As(err, &status) {
		if status.Code == ftp.StatusNotLoggedIn || status.Code == ftp.StatusFileUnavailable || status.Code == ftp.StatusBadFileName {
			return nil, engine.ProblemFor("auth", "FTP 文件不存在或没有访问权限")
		}
		if offset > 0 && (status.Code >= 500 || status.Code < 400) {
			return nil, rangeError()
		}
	}
	return r, err
}

// A 350 response alone does not prove that the server actually seeks. Check
// that REST size-1 yields exactly one byte and a positive completion before
// allowing any resumed write, even in relaxed mode.
func (s *stream) checkRestart(c *ftp.ServerConn) error {
	r, err := s.retrieve(c, s.size-1)
	if err != nil {
		return err
	}
	var buf [2]byte
	for used := 0; ; {
		allow, err := s.tr.limits.Take(s.ctx, len(buf)-used)
		if err != nil {
			return err
		}
		n, err := r.Read(buf[used : used+allow])
		s.tr.limits.Refund(allow - n)
		used += n
		if used > 1 {
			return rangeError()
		}
		if err == io.EOF {
			if err := r.Close(); err != nil {
				return err
			}
			if used != 1 {
				return rangeError()
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *stream) openFTP() error {
	c, err := s.connectFTP()
	if err != nil {
		return err
	}
	path := s.tr.ep.path
	size, err := c.FileSize(path)
	if err != nil {
		var status *textproto.Error
		if !errors.As(err, &status) || status.Code < 500 {
			return err
		}
		size = -1 // servers without SIZE can still serve a new transfer
	} else if size < 0 {
		return rangeError()
	}
	modified, _ := c.GetTime(path) // MDTM is optional; never synthesize an ETag.
	if err := s.metadata(size, modified); err != nil || s.unsatisfied() {
		return err
	}
	if s.start > 0 {
		if err := s.checkRestart(c); err != nil {
			return err
		}
	}
	r, err := s.retrieve(c, s.start)
	if err != nil {
		return err
	}
	s.reader = r
	s.finish = func() error {
		if err := r.Close(); err != nil { // includes the final 226 control reply
			return err
		}
		if !modified.IsZero() {
			if now, err := c.GetTime(path); err == nil && !now.Equal(modified) {
				return changed()
			}
		}
		_ = c.Quit()
		return nil
	}
	return nil
}
