package remote

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"math/big"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"downplus/internal/task"
)

// Passive loopback server. For FTPS it rejects USER before AUTH TLS and
// serves bytes exclusively over a protected data channel after PROT P.
type ftpFixture struct {
	data    []byte
	config  *tls.Config
	mode    string
	mu      sync.Mutex
	offsets []int64
}

func (f *ftpFixture) start(t *testing.T) string {
	scheme := "ftp"
	if f.config != nil {
		scheme = "ftps"
	}
	return scheme + "://" + localServer(t, f.serve) + "/file%20name.bin"
}

func (f *ftpFixture) sawOffset(n int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.offsets, n)
}

func (f *ftpFixture) serve(conn net.Conn) {
	var passive *net.TCPListener
	defer func() {
		if passive != nil {
			passive.Close()
		}
	}()
	r := bufio.NewReader(conn)
	reply := func(line string) { fmt.Fprint(conn, line+"\r\n") }
	reply("220 local service")
	var offset int64
	var user string
	var secure, protected bool
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch cmd {
		case "AUTH":
			if f.config == nil || arg != "TLS" || secure {
				reply("502 unsupported")
				return
			}
			reply("234 switching to TLS")
			conn = tls.Server(conn, f.config)
			r = bufio.NewReader(conn)
			secure = true
		case "USER":
			if f.config != nil && !secure {
				return
			}
			user = arg
			reply("331 password")
		case "PASS":
			if user == "anonymous" && arg == "anonymous@" || user == "Alice" && arg == testPassword && f.mode != "deny" {
				reply("230 logged in")
			} else {
				reply("530 denied " + arg)
				return
			}
		case "FEAT":
			reply("211-extensions\r\n MDTM\r\n REST STREAM\r\n211 end")
		case "TYPE", "PBSZ":
			reply("200 ok")
		case "PROT":
			protected = arg == "P" && secure
			reply("200 ok")
		case "SIZE":
			switch {
			case f.mode == "nosize":
				reply("502 unsupported")
			case f.mode == "oversend" || (f.mode == "changed-probe" && f.sawOffset(0)):
				reply(fmt.Sprintf("213 %d", len(f.data)-1))
			default:
				reply(fmt.Sprintf("213 %d", len(f.data)))
			}
		case "MDTM":
			reply("213 20260102123456")
		case "EPSV":
			passive, err = net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				return
			}
			passive.SetDeadline(time.Now().Add(5 * time.Second))
			reply(fmt.Sprintf("229 passive (|||%d|)", passive.Addr().(*net.TCPAddr).Port))
		case "REST":
			if f.mode == "norest" {
				reply("502 unsupported")
				return
			}
			if f.mode != "ignore" {
				offset, _ = strconv.ParseInt(arg, 10, 64)
			}
			reply("350 ready")
		case "RETR":
			if passive == nil || secure && !protected || arg != "/file name.bin" || offset < 0 || offset > int64(len(f.data)) {
				reply("550 unavailable")
				return
			}
			data, err := passive.Accept()
			passive.Close()
			passive = nil
			if err != nil {
				return
			}
			data.SetDeadline(time.Now().Add(5 * time.Second))
			if protected {
				data = tls.Server(data, f.config)
			}
			f.mu.Lock()
			f.offsets = append(f.offsets, offset)
			f.mu.Unlock()
			reply("150 sending")
			part := f.data[offset:]
			if f.mode == "truncate" {
				part = part[:len(part)/2]
			}
			data.Write(part)
			data.Close()
			offset = 0
			if f.mode == "abort" {
				reply("426 aborted")
			} else {
				reply("226 complete")
			}
		case "QUIT":
			return
		default:
			reply("502 unsupported")
		}
	}
}

func testTLS(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}, pool
}

func TestExplicitFTPS(t *testing.T) {
	config, pool := testTLS(t)
	data := payload(300 << 10)
	fixture := &ftpFixture{config: config, data: data}
	raw := fixture.start(t)
	if err := SetPassword(raw, "Alice", testPassword); err != nil {
		t.Fatal(err)
	}
	const n = 128 << 10
	p := prepared(t, raw, "Alice", "", data, n)
	_, err := run(t, &Engine{roots: x509.NewCertPool()}, p)
	wantProblem(t, err, "certificate")
	checkData(t, p.Task.Partial(), data[:n])
	last, err := run(t, &Engine{roots: pool}, p)
	if err != nil || !fixture.sawOffset(n) || last.Checkpoint == nil || !last.Checkpoint.Sealed || last.Checkpoint.Resource.Modified == "" {
		t.Fatalf("FTPS did not complete: %v", err)
	}
	checkData(t, p.Task.Path(), data)
}

func TestFTPResumeConflicts(t *testing.T) {
	data := payload(480 << 10)
	const n = 90 << 10
	for _, tt := range []struct{ mode, issue string }{{"ignore", "range"}, {"norest", "range"}, {"nosize", "range"}, {"changed", "conflict"}, {"shorter", "conflict"}, {"strict", "uncertain"}} {
		t.Run(tt.mode, func(t *testing.T) {
			remote := bytes.Clone(data)
			if tt.mode == "changed" {
				remote[2] ^= 0xff
			}
			if tt.mode == "shorter" {
				remote = remote[:len(remote)-1]
			}
			fixture := &ftpFixture{data: remote, mode: tt.mode}
			p := prepared(t, fixture.start(t), "", "", data, n)
			if tt.mode == "strict" {
				p.Task.Policy = task.Strict
			}
			p.AllowUncertain = true
			_, err := run(t, New(), p)
			wantProblem(t, err, tt.issue)
			checkData(t, p.Task.Partial(), data[:n])
			notPublished(t, p.Task)
		})
	}
}

func TestFTPRepairAndVerify(t *testing.T) {
	data := payload(int(task.BlockSize) + 61923)
	fixture := &ftpFixture{data: data}
	p := prepared(t, fixture.start(t), "", "", data, int(task.BlockSize)+21)
	if err := os.WriteFile(p.Task.Partial(), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	p.FullCheck = true
	p.Task.ExpectedSHA256 = strings.Repeat("1", 64)
	last, err := run(t, New(), p)
	wantProblem(t, err, "digest")
	if last.Downloaded != int64(len(data)) || last.Checkpoint == nil || last.Checkpoint.Sealed {
		t.Fatalf("bad failed checkpoint: %+v", last)
	}
	checkData(t, p.Task.Partial(), data)
	notPublished(t, p.Task)
}

func TestFTPBadLengths(t *testing.T) {
	data := payload(9 << 20)
	for _, tc := range []struct{ mode, issue string }{{"oversend", "range"}, {"changed-probe", "conflict"}} {
		t.Run(tc.mode, func(t *testing.T) {
			fixture := &ftpFixture{data: data, mode: tc.mode}
			p := prepared(t, fixture.start(t), "", "", nil, 0)
			if tc.mode == "changed-probe" {
				p.Task.ExpectedSHA256 = strings.Repeat("2", 64)
			}
			last, err := run(t, New(), p)
			wantProblem(t, err, tc.issue)
			if last.Downloaded >= int64(len(data))-1 || tc.mode == "changed-probe" && last.Downloaded != 0 {
				t.Fatalf("unexpected retained length %d", last.Downloaded)
			}
			checkData(t, p.Task.Partial(), data[:last.Downloaded])
			notPublished(t, p.Task)
		})
	}
}

func TestFTPTransferOutcomes(t *testing.T) {
	for _, mode := range []string{"empty", "nosize", "truncate", "abort", "deny"} {
		t.Run(mode, func(t *testing.T) {
			data := payload(320 << 10)
			if mode == "empty" {
				data = nil
			}
			fixture := &ftpFixture{data: data, mode: mode}
			raw := fixture.start(t)
			var user string
			if mode == "deny" {
				user = "Alice"
				if err := SetPassword(raw, user, testPassword); err != nil {
					t.Fatal(err)
				}
			}
			p := prepared(t, raw, user, "", nil, 0)
			last, err := run(t, New(), p)
			switch mode {
			case "empty", "nosize":
				if err != nil || last.Total != int64(len(data)) || !last.Checkpoint.Sealed {
					t.Fatalf("download failed: %+v %v", last, err)
				}
				checkData(t, p.Task.Path(), data)
			case "deny":
				wantProblem(t, err, "auth")
				notPublished(t, p.Task)
			default:
				wantProblem(t, err, "network")
				if last.Downloaded <= 0 || last.Downloaded >= int64(len(data)) || last.Checkpoint.Sealed {
					t.Fatalf("bad interruption: %+v", last)
				}
				checkData(t, p.Task.Partial(), data[:last.Downloaded])
				notPublished(t, p.Task)
			}
		})
	}
}
