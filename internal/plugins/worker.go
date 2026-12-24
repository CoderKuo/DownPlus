package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"time"
)

const (
	workerArg     = "--downplus-plugin-worker-v1"
	workerTimeout = 6 * time.Second
	maxFrame      = 4 << 20
	maxRequests   = 8
)

// The worker can ask the parent only for a GET. A worker never supplies the
// policy, executable, command line, environment, working directory or database.
type packet struct {
	Fetch   string    `json:"fetch,omitempty"`
	Reply   *string   `json:"reply,omitempty"`
	Result  *response `json:"result,omitempty"`
	Failure string    `json:"failure,omitempty"`
}

type channel struct {
	in  *bufio.Scanner
	out io.Writer
}

func newChannel(in io.Reader, out io.Writer, limit int) channel {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 16<<10), limit)
	return channel{scanner, out}
}
func (c channel) send(v any, limit int) error {
	b, err := json.Marshal(v)
	if err != nil || len(b) >= limit {
		return ErrLimit
	}
	_, err = c.out.Write(append(b, '\n'))
	return err
}
func (c channel) receive(v any) error {
	if !c.in.Scan() || strictJSON(c.in.Bytes(), v) != nil {
		return ErrRuntime
	}
	return nil
}

func broker(ctx context.Context, c channel, req request, network networkBroker) (response, error) {
	if err := c.send(req, maxFrame); err != nil {
		return response{}, err
	}
	for count := 0; count <= maxRequests; count++ {
		var msg packet
		if err := c.receive(&msg); err != nil {
			return response{}, err
		}
		switch {
		case msg.Result != nil:
			return *msg.Result, nil
		case msg.Failure == "denied":
			return response{}, ErrDenied
		case msg.Failure == "limit":
			return response{}, ErrLimit
		case msg.Fetch != "" && count < maxRequests:
			if !network.grant.allows(msg.Fetch) {
				return response{}, ErrDenied
			}
			body, err := network.get(ctx, msg.Fetch)
			reply := packet{Reply: &body}
			if err != nil {
				reply = packet{Failure: "get"}
			}
			if err = c.send(reply, maxFrame); err != nil {
				return response{}, err
			}
		default:
			return response{}, ErrRuntime
		}
	}
	return response{}, ErrLimit
}

func runChild(parent, grant context.Context, req request, network networkBroker) (response, error) {
	ctx, cancel := context.WithTimeout(parent, workerTimeout)
	defer cancel()
	stop := context.AfterFunc(grant, cancel)
	defer stop()
	if grant.Err() != nil {
		return response{}, ErrDenied
	}
	exe, err := os.Executable()
	if err != nil {
		return response{}, err
	}
	cmd := exec.CommandContext(ctx, exe, workerArg)
	cmd.Env = []string{"DOWNPLUS_PLUGIN_WORKER=1", "GOMAXPROCS=2", "GOMEMLIMIT=64MiB", "GOTRACEBACK=none", "GORACE=atexit_sleep_ms=0"}
	configureCommand(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return response{}, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return response{}, err
	}
	defer stdout.Close()
	if err = cmd.Start(); err != nil {
		if grant.Err() != nil {
			return response{}, ErrDenied
		}
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		return response{}, err
	}
	result, err := broker(ctx, newChannel(stdout, stdin, maxOutput), req, network)
	// A failed exchange must not leave a child blocked waiting for the next frame.
	stdin.Close()
	stdout.Close()
	if err != nil && ctx.Err() == nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if grant.Err() != nil {
		return response{}, ErrDenied
	}
	if ctx.Err() != nil {
		return response{}, ctx.Err()
	}
	if err != nil {
		return response{}, err
	}
	if waitErr != nil {
		return response{}, ErrRuntime
	}
	return result, nil
}

// RunWorker must run at the very beginning of main, before CLI flags, Wails,
// databases, single-instance checks or services. A true return ends main.
func RunWorker() bool {
	if len(os.Args) != 2 || os.Args[1] != workerArg {
		return false
	}
	if os.Getenv("DOWNPLUS_PLUGIN_WORKER") != "1" {
		return true
	}
	runtime.GOMAXPROCS(2)
	debug.SetMemoryLimit(64 << 20)
	debug.SetMaxStack(4 << 20)
	debug.SetMaxThreads(32)
	// The parent enforces the deadline. Also exit if the parent disappeared.
	// SetMemoryLimit is a soft GC target. Check retained Go memory separately
	// on all platforms, including macOS where RLIMIT_AS is not a heap limit.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		deadline := time.NewTimer(workerTimeout + time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-deadline.C:
				os.Exit(1)
			case <-tick.C:
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				if stats.Sys-stats.HeapReleased > 128<<20 {
					os.Exit(1)
				}
			}
		}
	}()
	c := newChannel(os.Stdin, os.Stdout, maxFrame)
	out := worker(c)
	if err := c.send(out, maxOutput); err != nil {
		_ = c.send(packet{Failure: "limit"}, maxOutput)
	}
	return true
}

func worker(c channel) (out packet) {
	defer func() {
		if recover() != nil {
			out = packet{Failure: "exception"}
		}
	}()
	if err := workerLimits(); err != nil {
		return packet{Failure: "denied"}
	}
	var req request
	if c.receive(&req) != nil || len(req.Source) > maxSource || !entryPattern.MatchString(req.Entry) {
		return packet{Failure: "exception"}
	}
	fetch := func(raw string) (string, error) {
		if err := c.send(packet{Fetch: raw}, maxOutput); err != nil {
			return "", err
		}
		var reply packet
		if c.receive(&reply) != nil || reply.Reply == nil {
			return "", ErrRuntime
		}
		return *reply.Reply, nil
	}
	result, err := execute(req, fetch)
	switch {
	case errors.Is(err, ErrDenied):
		return packet{Failure: "denied"}
	case errors.Is(err, ErrLimit):
		return packet{Failure: "limit"}
	case err != nil:
		return packet{Failure: "exception"}
	default:
		return packet{Result: &result}
	}
}
