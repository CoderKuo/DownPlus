// Command daemon runs the DownPlus API and its embedded Web console.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"downplus/internal/control"
	"downplus/internal/control/protocol"
	"downplus/internal/runtimeapp"
	"golang.org/x/net/netutil"
)

type options struct {
	listen, origin, data, downloads, token, browser, cert, key string
	remote, shares                                             bool
}

func parse(args []string, output io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("downplus-daemon", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&o.listen, "listen", protocol.DefaultListen, "监听 IP:端口（仅数字 IP）")
	fs.StringVar(&o.data, "data-dir", "", "私有数据目录，默认用户配置目录下 DownPlus/daemon")
	fs.StringVar(&o.downloads, "downloads", "", "固定下载目录，默认 ~/Downloads/DownPlus")
	fs.StringVar(&o.token, "token-file", "", "已有的 64 位十六进制随机令牌文件；本机默认在数据目录生成 access.token")
	fs.StringVar(&o.browser, "browser-token-file", "", "显式启用浏览器接管；单独的私有令牌文件（不存在时生成），仅默认回环地址可用")
	fs.BoolVar(&o.shares, "shares", false, "显式启用内存短口令；凭短码读取，管理令牌发布或撤销，重启后失效")
	fs.BoolVar(&o.remote, "remote", false, "启用远程访问；需同时指定 -origin、-tls-cert、-tls-key、-token-file、-data-dir 和 -downloads")
	fs.StringVar(&o.origin, "origin", "", "唯一对外 HTTPS 源（示例 https://nas.example.org:17890）")
	fs.StringVar(&o.cert, "tls-cert", "", "服务器 PEM 证书链")
	fs.StringVar(&o.key, "tls-key", "", "服务器 PEM 私钥")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	addr, err := netip.ParseAddrPort(o.listen)
	if err != nil || addr.Port() == 0 || addr.Addr().Zone() != "" || fs.NArg() != 0 {
		return o, errors.New("监听地址或参数无效")
	}
	if !o.remote {
		if !addr.Addr().IsLoopback() || o.cert != "" || o.key != "" || o.origin != "" || (o.browser != "" && o.listen != protocol.DefaultListen) {
			return o, errors.New("本机模式仅允许回环地址；浏览器接管仅支持默认端口")
		}
		u, err := protocol.Origin("http://" + addr.String())
		if err != nil {
			return o, err
		}
		o.origin = u.String()
	} else {
		u, err := protocol.Origin(o.origin)
		if err != nil || u.Scheme != "https" || o.cert == "" || o.key == "" || o.token == "" || o.data == "" || o.downloads == "" || o.browser != "" {
			return o, errors.New("远程模式需要安全配置，请查看 -help；不能同时启用浏览器接管")
		}
		o.origin = u.String()
	}
	if o.data == "" {
		o.data, err = protocol.DefaultDataDir()
		if err != nil {
			return o, errors.New("请显式指定数据目录")
		}
	}
	if o.downloads == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return o, errors.New("请显式指定下载目录")
		}
		o.downloads = filepath.Join(home, "Downloads", "DownPlus")
	}
	return o, nil
}

func directory(path string, private bool) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil || filepath.Dir(absolute) == absolute || os.MkdirAll(absolute, 0700) != nil {
		return "", errors.New("无法准备目录")
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil || filepath.Dir(canonical) == canonical {
		return "", errors.New("请使用专用目录")
	}
	st, err := os.Stat(canonical)
	if err != nil || !st.IsDir() || private && runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return "", errors.New("目录不可用，数据目录应仅允许当前用户访问")
	}
	return canonical, nil
}

func contains(root, file string) bool {
	rel, err := filepath.Rel(root, file)
	return err == nil && filepath.IsLocal(rel)
}

func prepare(o *options) (token, browser string, err error) {
	if o.data, err = directory(o.data, true); err != nil {
		return
	}
	if o.downloads, err = directory(o.downloads, false); err != nil {
		return
	}
	// Bind mounts on a NAS can have different paths but the same backing inode.
	db, dbErr := os.Stat(o.data)
	files, filesErr := os.Stat(o.downloads)
	if dbErr != nil || filesErr != nil || os.SameFile(db, files) || contains(o.data, o.downloads) || contains(o.downloads, o.data) {
		return "", "", errors.New("数据和下载目录必须相互独立")
	}
	create := o.token == ""
	if create {
		o.token = filepath.Join(o.data, protocol.TokenName)
	}
	for _, name := range []string{o.browser, o.token, o.key, o.cert} {
		if name == "" {
			continue
		}
		full, e := filepath.Abs(name)
		if e != nil {
			return "", "", errors.New("配置文件路径无效")
		}
		parent, e := filepath.EvalSymlinks(filepath.Dir(full))
		if e != nil || contains(o.downloads, parent) {
			return "", "", errors.New("令牌与证书需置于下载目录之外")
		}
	}
	token, err = protocol.LoadToken(o.token, create)
	if err == nil && o.browser != "" {
		browser, err = protocol.LoadToken(o.browser, true)
	}
	return
}

func serve(ctx context.Context, o options, out io.Writer) (result error) {
	token, browser, err := prepare(&o)
	if err != nil {
		return err
	}
	var secure *tls.Config
	if o.remote {
		pair, err := tls.LoadX509KeyPair(o.cert, o.key)
		u, _ := protocol.Origin(o.origin)
		if err != nil || u == nil || pair.Leaf == nil || pair.Leaf.VerifyHostname(u.Hostname()) != nil || time.Now().Before(pair.Leaf.NotBefore) || time.Now().After(pair.Leaf.NotAfter) {
			return errors.New("请检查 TLS 私钥、证书有效期以及 -origin 对应的主机名")
		}
		secure = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	listener, err := net.Listen("tcp", o.listen)
	if err != nil {
		return errors.New("无法监听指定地址")
	}
	defer listener.Close()
	events := &control.Events{}
	app, err := runtimeapp.OpenDaemon(o.data, o.downloads, events.Publish, control.DownloadClient())
	if err != nil {
		return errors.New("无法打开独立下载数据库")
	}
	defer func() {
		if app.Close() != nil {
			result = errors.Join(result, errors.New("关闭下载数据库失败"))
		}
	}()
	if app.List().Directory != o.downloads || app.SetDirectory(o.downloads) != nil {
		return errors.New("数据目录记录了不同的下载目录，请使用独立的守护进程数据目录")
	}
	api, err := control.New(app.Manager, events, o.origin, token, browser)
	if err != nil {
		return err
	}
	if o.shares {
		api.EnableShares()
	}
	serverCtx, stop := context.WithCancel(ctx)
	defer stop()
	s := &http.Server{Handler: api, TLSConfig: secure,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return serverCtx },
		// Do not log arbitrary request data or client certificate details.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	fmt.Fprintln(out, "DownPlus", o.origin, "管理令牌文件:", o.token)
	limited := netutil.LimitListener(listener, 64)
	ended := make(chan error, 1)
	go func() {
		if secure != nil {
			ended <- s.ServeTLS(limited, "", "")
		} else {
			ended <- s.Serve(limited)
		}
	}()
	select {
	case <-ctx.Done():
	case err := <-ended:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			result = errors.New("管理服务意外停止")
		}
	}
	stop()
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if s.Shutdown(shutdown) != nil {
		_ = s.Close()
		return errors.New("管理服务关闭超时")
	}
	return result
}

func main() {
	o, err := parse(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err == nil {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err = serve(ctx, o, os.Stdout)
		cancel()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
