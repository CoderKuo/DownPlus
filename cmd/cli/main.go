// Command cli controls a running daemon. Credentials and signed URLs are never
// accepted as command-line flags; use a token file and pipe URLs through stdin.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"downplus/internal/control/protocol"
	"downplus/internal/task"
)

const usage = `DownPlus CLI · 下载任务管理
用法: downplus-cli [-server 源] [-token-file 文件] [-json] 命令 [参数]
  list                              查询所有任务与全局限速
  get ID                            查看单个任务详情
  add [-name 文件名] [-paused]      从标准输入读取一个 HTTP(S) 地址
  batch [-paused]                   从标准输入逐行读取 1–100 个地址
  pause|resume|retry|cancel ID      暂停 / 恢复 / 重试 / 取消
  remove ID                         仅移除已停止的任务记录，不删除文件
  connections ID 0..64              调整连接数上限，0 为自动
  limit ID BPS | global-limit BPS   任务或全局限速（字节/秒，0 为不限速）
  recheck ID | update-url ID        复核或从标准输入更新地址并继续
  policy ID smart|strict|relaxed    设置已停止任务的续传策略
  priority ID -1|0|1                低 / 普通 / 高优先级
add、batch 可指定 -limit BPS、-connections 0..64（0 自动，自动最多 8 路）、-policy、-priority、-at RFC3339；
add 另支持 -sha256、-sha512。请勿在命令行粘贴访问令牌或带签名的链接。
非默认服务需要显式指定令牌文件；远程仅支持 HTTPS。
`

var invalid = errors.New("命令参数无效；使用 downplus-cli -help 查看用法")

type command struct {
	path     string
	body     any
	response any
}

func links(in io.Reader, multiple bool) ([]string, error) {
	r := &io.LimitedReader{R: in, N: protocol.MaxBody + 1}
	s := bufio.NewScanner(r)
	var urls []string
	for s.Scan() {
		text := strings.TrimSpace(s.Text())
		if text == "" {
			continue
		}
		if len(text) > protocol.MaxURL || len(urls) == protocol.MaxBatch || !multiple && len(urls) > 0 {
			return nil, invalid
		}
		urls = append(urls, text)
	}
	if s.Err() != nil || r.N <= 0 || len(urls) == 0 {
		return nil, invalid
	}
	return urls, nil
}

func create(args []string, in io.Reader) (command, error) {
	batch := args[0] == "batch"
	var opt protocol.Input
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&opt.StartPaused, "paused", false, "")
	fs.Int64Var(&opt.SpeedLimit, "limit", 0, "")
	fs.IntVar(&opt.MaxConnections, "connections", 0, "")
	fs.StringVar(&opt.Policy, "policy", "smart", "")
	fs.IntVar(&opt.Priority, "priority", 0, "")
	at := fs.String("at", "", "")
	if !batch {
		fs.StringVar(&opt.Name, "name", "", "")
		fs.StringVar(&opt.ExpectedSHA256, "sha256", "", "")
		fs.StringVar(&opt.ExpectedSHA512, "sha512", "", "")
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || opt.MaxConnections < 0 || opt.MaxConnections > task.MaxHTTPConnections {
		return command{}, invalid
	}
	if *at != "" {
		start, err := time.Parse(time.RFC3339, *at)
		if err != nil || !start.After(time.Now()) || opt.StartPaused {
			return command{}, invalid
		}
		opt.StartAt = start.UnixMilli()
	}
	urls, err := links(in, batch)
	if err != nil {
		return command{}, err
	}
	var req protocol.Create
	for _, link := range urls {
		opt.URL = link
		req.Tasks = append(req.Tasks, opt)
	}
	return command{"/api/tasks", req, &protocol.Created{}}, nil
}

func parse(args []string, in io.Reader) (command, error) {
	if len(args) == 0 {
		return command{}, invalid
	}
	if args[0] == "list" && len(args) == 1 {
		return command{"/api/tasks", nil, &protocol.State{}}, nil
	}
	if args[0] == "add" || args[0] == "batch" {
		return create(args, in)
	}
	if len(args) < 2 || !protocol.ValidID(args[1]) {
		return command{}, invalid
	}
	p := protocol.Action{Action: args[0], ID: args[1]}
	switch p.Action {
	case "get", "pause", "resume", "retry", "cancel", "remove", "recheck", "update-url":
		if len(args) != 2 {
			return command{}, invalid
		}
		if p.Action == "get" {
			return command{"/api/tasks/" + p.ID, nil, &protocol.Task{}}, nil
		}
		if p.Action == "update-url" {
			urls, err := links(in, false)
			if err != nil {
				return command{}, err
			}
			p.URL = urls[0]
		}
	case "connections":
		if len(args) != 3 {
			return command{}, invalid
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 0 || n > task.MaxHTTPConnections {
			return command{}, invalid
		}
		p.MaxConnections = &n
	case "limit", "global-limit":
		expected := 3
		if p.Action == "global-limit" {
			expected = 2
			p.ID = ""
		}
		if len(args) != expected {
			return command{}, invalid
		}
		n, err := strconv.ParseInt(args[expected-1], 10, 64)
		if err != nil || n < 0 {
			return command{}, invalid
		}
		p.SpeedLimit = &n
	case "policy":
		if len(args) != 3 {
			return command{}, invalid
		}
		p.Policy = args[2]
	case "priority":
		if len(args) != 3 {
			return command{}, invalid
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < -1 || n > 1 {
			return command{}, invalid
		}
		p.Priority = &n
	default:
		return command{}, invalid
	}
	return command{"/api/actions", p, nil}, nil
}

func request(ctx context.Context, server, token string, c command) error {
	var body []byte
	method := http.MethodGet
	if c.body != nil {
		method = http.MethodPost
		var err error
		body, err = json.Marshal(c.body)
		if err != nil || len(body) > protocol.MaxBody {
			return invalid
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, server+c.path, bytes.NewReader(body))
	if err != nil {
		return invalid
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10}, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接服务，请检查地址、证书和网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent && c.response == nil {
		return nil
	}
	if (resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated) || c.response == nil {
		return fmt.Errorf("请求未成功：HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(c.response) != nil {
		return errors.New("服务响应无效")
	}
	return nil
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("downplus-cli", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	server := flags.String("server", protocol.DefaultServer, "")
	file := flags.String("token-file", "", "")
	raw := flags.Bool("json", false, "")
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) || len(args) == 0 {
		_, err = io.WriteString(out, usage)
		return err
	}
	if err != nil {
		return invalid
	}
	if _, err := protocol.Origin(*server); err != nil {
		return err
	}
	if *file == "" {
		if *server != protocol.DefaultServer {
			return errors.New("请显式指定该服务的 -token-file")
		}
		data, err := protocol.DefaultDataDir()
		if err != nil {
			return errors.New("请指定 -token-file")
		}
		*file = filepath.Join(data, protocol.TokenName)
	}
	cmd, err := parse(flags.Args(), in)
	if err != nil {
		return err
	}
	token, err := protocol.LoadToken(*file, false)
	if err != nil {
		return err
	}
	if err := request(ctx, *server, token, cmd); err != nil {
		return err
	}
	if *raw {
		return json.NewEncoder(out).Encode(cmd.response)
	}
	switch v := cmd.response.(type) {
	case *protocol.State:
		if _, err := fmt.Fprintf(out, "全局限速: %d B/s (0=不限)\n", v.GlobalSpeedLimit); err != nil {
			return err
		}
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\t状态\t已下载/总字节\t速度(B/s)\t限速(B/s)\t文件")
		for _, t := range v.Tasks {
			fmt.Fprintf(w, "%s\t%s\t%d/%d\t%d\t%d\t%q\n", t.ID, t.Status, t.Downloaded, t.Total, t.Speed, t.SpeedLimit, t.Name)
		}
		return w.Flush()
	case *protocol.Task:
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(v)
	case *protocol.Created:
		_, err = fmt.Fprintln(out, strings.Join(v.IDs, "\n"))
	default:
		_, err = fmt.Fprintln(out, "OK")
	}
	return err
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
