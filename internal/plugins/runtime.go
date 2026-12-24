package plugins

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/evanw/esbuild/pkg/api"
)

//go:embed host.js
var host string

// Transform, unlike a filesystem-backed build, never resolves user-controlled
// paths. The only module loader available at runtime is the in-memory SDK.
func compile(req request) (*goja.Program, error) {
	loader := api.LoaderJS
	if strings.HasSuffix(req.Entry, ".ts") {
		loader = api.LoaderTS
	}
	built := api.Transform(req.Source, api.TransformOptions{Loader: loader, Format: api.FormatCommonJS,
		Platform: api.PlatformNeutral, Target: api.ES2017, Supported: map[string]bool{"dynamic-import": false},
		Sourcefile: req.Entry, LogLevel: api.LogLevelSilent, LogLimit: 2})
	if len(built.Errors) != 0 || len(built.Code) > maxSource*2 {
		return nil, ErrPackage
	}
	source := "(function(require,module,exports){\n\"use strict\";\n" + string(built.Code) + "\n})"
	ast, err := goja.Parse(req.Entry, source, parser.WithDisableSourceMaps)
	if err != nil {
		return nil, ErrPackage
	}
	return goja.CompileAST(ast, true)
}

type timer struct {
	id   int64
	due  time.Time
	call goja.Callable
}
type eventLoop struct {
	vm     *goja.Runtime
	timers []timer
	count  int64
}

func (l *eventLoop) set(call goja.FunctionCall) goja.Value {
	callback, ok := goja.AssertFunction(call.Argument(0))
	if !ok || l.count >= 64 || len(l.timers) >= 32 {
		panic(l.vm.NewTypeError("Invalid timer or timer limit reached"))
	}
	delay := min(max(call.Argument(1).ToInteger(), 0), 2000)
	l.count++
	l.timers = append(l.timers, timer{l.count, time.Now().Add(time.Duration(delay) * time.Millisecond), callback})
	return l.vm.ToValue(l.count)
}
func (l *eventLoop) clear(call goja.FunctionCall) goja.Value {
	id := call.Argument(0).ToInteger()
	l.timers = slices.DeleteFunc(l.timers, func(t timer) bool { return t.id == id })
	return goja.Undefined()
}
func (l *eventLoop) settle(p *goja.Promise) (json.RawMessage, error) {
	for p.State() == goja.PromiseStatePending {
		if len(l.timers) == 0 {
			return nil, ErrRuntime
		}
		next := slices.MinFunc(l.timers, func(a, b timer) int { return a.due.Compare(b.due) })
		l.timers = slices.DeleteFunc(l.timers, func(t timer) bool { return t.id == next.id })
		if pause := time.Until(next.due); pause > 0 {
			time.Sleep(pause)
		}
		if _, err := next.call(goja.Undefined()); err != nil {
			return nil, ErrRuntime
		}
	}
	if p.State() != goja.PromiseStateFulfilled {
		return nil, ErrRuntime
	}
	value, ok := p.Result().Export().(string)
	if !ok || len(value) > maxOutput || !json.Valid([]byte(value)) {
		return nil, ErrRuntime
	}
	return json.RawMessage(value), nil
}

// execute is worker-only. No Go objects, error values, maps or slices cross
// into goja: the SDK bridge takes and returns primitive JSON strings.
func execute(req request, fetch func(string) (string, error)) (response, error) {
	code, err := compile(req)
	if err != nil || req.Operation == "check" {
		return response{}, err
	}
	vm := goja.New()
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetMaxCallStackSize(256)
	loop := eventLoop{vm: vm}
	api := bridge{req: req, fetch: fetch}
	if req.Permissions.Storage {
		api.out.Storage = req.Storage
		if api.out.Storage == nil {
			api.out.Storage = make(map[string]string)
		}
	}
	setupValue, err := vm.RunString(host)
	if err != nil {
		return response{}, ErrRuntime
	}
	setup, ok := goja.AssertFunction(setupValue)
	if !ok {
		return response{}, ErrRuntime
	}
	payload, err := json.Marshal(request{Operation: req.Operation, URL: req.URL, File: req.File, Event: req.Event, Locale: req.Locale})
	if err != nil {
		return response{}, ErrRuntime
	}
	start, err := setup(goja.Undefined(), vm.ToValue(api.call), vm.ToValue(loop.set), vm.ToValue(loop.clear), vm.ToValue(string(payload)))
	if err != nil {
		return response{}, ErrRuntime
	}
	invoke, ok := goja.AssertFunction(start)
	if !ok {
		return response{}, ErrRuntime
	}
	load, err := vm.RunProgram(code)
	if err != nil {
		return response{}, ErrRuntime
	}
	v, err := invoke(goja.Undefined(), load)
	if err != nil {
		return response{}, ErrRuntime
	}
	promise, ok := v.Export().(*goja.Promise)
	if !ok {
		return response{}, ErrRuntime
	}
	api.out.Value, err = loop.settle(promise)
	if api.fatal != nil {
		return response{}, api.fatal
	}
	if err != nil {
		return response{}, ErrRuntime
	}
	return api.out, nil
}
