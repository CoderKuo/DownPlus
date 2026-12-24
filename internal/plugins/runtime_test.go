package plugins

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAsyncSDKAndAuthorization(t *testing.T) {
	f := publisher(t)
	f.manifest.Entry = "index.ts"
	f.manifest.Permissions.UI = true
	f.manifest.Permissions.Task = true
	f.manifest.Permissions.Settings = true
	f.manifest.Permissions.Refresh = true
	f.files["locales/zh-CN.json"] = []byte(`{"heading":"文章"}`)
	f.files["locales/en.json"] = []byte(`{"heading":"Article"}`)
	m := openTest(t, f.dir)
	f.enable(m, `import {definePlugin} from '@downplus/sdk'
	const parse = async (ctx, url) => {
		if (typeof process !== 'undefined' || typeof document !== 'undefined' || typeof window !== 'undefined' || typeof wails !== 'undefined') throw new Error('host API exposed')
		const req: string = url.searchParams.get('id')
		const pending = setTimeout(() => { throw new Error('cancel failed') }, 0)
		clearTimeout(pending)
		await new Promise<void>(done => setTimeout(done, 4))
		const links = ctx.html.links('<a href="/doc.pdf">test</a>')
		const quality = ctx.html.text('<script>hidden</script><b>Original</b>')
		const title = ctx.xml.values('<doc><title>sample</title></doc>', 'title')[0]
		const item = {url: String(new URL(links[0], 'https://cdn.example.org/base')), quality, extension: 'pdf', size: 42}
		ctx.log.info('parsed')
		ctx.task.submit(item)
		ctx.ui.message(ctx.i18n.t('heading'))
		return {title: [title, req, ctx.settings.get('label')].join('-'), formats: [item]}
	}
	export default definePlugin({resolve: parse, refresh: parse})`)
	requireErr(t, m.SetSettings(id, map[string]string{"label": "test"}), nil)
	requireErr(t, m.SetSettings(arxiv, map[string]string{}), ErrDenied)
	r, err := m.Resolve(t.Context(), sample)
	if err != nil || r.Title != "sample-123-test" || !slices.Equal(r.Messages, []string{"文章"}) || !slices.Equal(r.Formats, r.Tasks) || r.Formats[0].Quality != "Original" || r.Formats[0].URL != "https://cdn.example.org/doc.pdf" {
		t.Fatalf("SDK response: %+v, %v", r, err)
	}
	requireErr(t, m.SetLocale("en-US"), nil)
	r, err = m.Refresh(t.Context(), id, sample)
	if err != nil || !slices.Equal(r.Messages, []string{"Article"}) {
		t.Fatalf("locale fallback: %+v, %v", r, err)
	}
	requireErr(t, m.Enable(id, false), nil)
	_, err = m.Refresh(t.Context(), id, sample)
	requireErr(t, err, ErrDenied)
}

func TestStorageNamespaceAndRollback(t *testing.T) {
	f := publisher(t)
	const second = "org.example.second"
	f.pin(second)
	f.manifest.Permissions.Storage = true
	m := openTest(t, f.dir)
	counter := `export default {resolve(ctx,u){
		const count = Number(ctx.storage.get('count') || '0') + 1
		ctx.storage.set('count', String(count))
		if (u.searchParams.has('fail')) throw new Error('rejected')
		if (u.searchParams.has('invalid')) return {title:'invalid',formats:[]}
		if (u.searchParams.has('overflow')) ctx.storage.set('key','A'.repeat(8193))
		return {title:String(count),formats:[{url:'https://cdn.example.org/x',extension:'pdf',size:10}]}
	}}`
	f.enable(m, counter)
	check := func(raw, want string) {
		t.Helper()
		r, err := m.Resolve(t.Context(), raw)
		if err != nil || r.Title != want {
			t.Fatalf("storage = %+v %v, want %s", r, err, want)
		}
	}
	check(sample, "1")
	for _, tc := range []struct {
		name string
		err  error
	}{{"fail", ErrRuntime}, {"invalid", ErrRuntime}, {"overflow", ErrLimit}} {
		_, err := m.Resolve(t.Context(), sample+"&"+tc.name+"=1")
		requireErr(t, err, tc.err)
	}
	check(sample, "2")
	f.manifest.ID = second
	f.manifest.Matches = []string{"https://www.example.org/other"}
	const other = "https://www.example.org/other"
	f.enable(m, counter)
	check(other, "1")
	requireErr(t, m.Close(), nil)
	m = openTest(t, f.dir)
	check(sample, "3")
	check(other, "2")
	requireErr(t, m.Uninstall(second), nil)
	f.enable(m, counter)
	check(other, "1")
}

func TestWorkerErrorsAndBudgets(t *testing.T) {
	f := publisher(t)
	m := openTest(t, f.dir)
	for n, c := range []struct {
		op  string
		err error
	}{
		{`ctx.storage.set('x','1')`, ErrDenied},
		{`ctx.settings.get('x')`, ErrDenied},
		{`ctx.ui.message('hello')`, ErrDenied},
		{`ctx.task.submit({url:'https://cdn.example.org/data',extension:'pdf',size:1})`, ErrDenied},
		{`await fetch('https://not-approved.example.org/file')`, ErrDenied},
		{`await ctx.http.getJSON('http://cdn.example.org/not-https')`, ErrDenied},
		{`ctx.xml.values('<!DOCTYPE message><message/>','message')`, ErrDenied},
		{`throw new Error('test failure')`, ErrRuntime},
		{`return Promise.reject('rejected')`, ErrRuntime},
		{`await new Promise(() => {})`, ErrRuntime},
		{`require('unavailable/module')`, ErrRuntime},
		{`for(let i=0;i<33;i++)setTimeout(()=>{},1)`, ErrRuntime},
		{`for(let i=0;i<513;i++)ctx.media.inspect('a.pdf')`, ErrLimit},
		{`return {title:'bad',formats:[{url:'https://other.example.org/x',extension:'pdf',size:1}]}`, ErrRuntime},
		{`return {title:'bad',formats:[{url:'https://cdn.example.org/x',extension:'pdf',size:-1}]}`, ErrRuntime},
		{`return {title:'bad',formats:[],script:'no'}`, ErrRuntime},
	} {
		f.manifest.Version = fmt.Sprintf("1.0.%d", n)
		f.enable(m, `export default {async resolve(ctx,u){`+c.op+`}}`)
		if r, err := m.Resolve(t.Context(), sample); !errors.Is(err, c.err) || len(r.Formats) != 0 {
			t.Fatalf("case %d: %+v %v, want %v", n, r, err, c.err)
		}
	}
	f.manifest.Version = "2.0.0"
	f.enable(m, `export default {resolve(){ for (;;) {} }}`)
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, err := m.Resolve(ctx, sample)
	requireErr(t, err, context.DeadlineExceeded)
	if _, err = m.Resolve(t.Context(), source); err != nil {
		t.Fatalf("manager did not recover after timeout: %v", err)
	}
}

func TestDispatchAndProcessorRestrictions(t *testing.T) {
	f := publisher(t)
	f.manifest.Matches = nil
	f.manifest.Permissions = Permissions{UI: true}
	m := openTest(t, f.dir)
	for n, kind := range []string{"subscription", "notification", "automation", "storage"} {
		f.manifest.Type = kind
		f.manifest.Version = fmt.Sprintf("1.0.%d", n)
		f.enable(m, fmt.Sprintf(`export default {%s(ctx,event){ctx.ui.message(event.kind)}}`, kind))
		e, err := m.Dispatch(t.Context(), id, Event{Kind: "completed"})
		if err != nil || !slices.Equal(e.Messages, []string{"completed"}) {
			t.Fatalf("%s: %+v %v", kind, e, err)
		}
		_, err = m.Dispatch(t.Context(), id, Event{Kind: "completed", Source: sample})
		requireErr(t, err, ErrDenied)
	}
	f.manifest.Type = "theme"
	f.manifest.Version = "2.0.0"
	f.enable(m, `export default {theme(ctx,event){return {colors:{accent:event.title}}}}`)
	e, err := m.Dispatch(t.Context(), id, Event{Kind: "palette", Title: "#002244"})
	if err != nil || e.Colors["accent"] != "#002244" {
		t.Fatalf("palette: %+v %v", e, err)
	}
	_, err = m.Dispatch(t.Context(), id, Event{Kind: "palette", Title: "invalid-color"})
	requireErr(t, err, ErrDenied)
	f.manifest.Type = "processor"
	f.manifest.Version = "3.0.0"
	f.enable(m, `export default {process(){return {name:'../book.pdf',category:'../Outside'}}}`)
	_, err = m.Process(t.Context(), id, File{Name: "book.pdf"})
	requireErr(t, err, ErrRuntime)
	if validAction(File{Name: "book.pdf"}, Action{Name: "book.exe"}) {
		t.Fatal("processor changed file type")
	}
}

func TestHotUpdateAndRevoke(t *testing.T) {
	f := publisher(t)
	m := openTest(t, f.dir)
	delayed := strings.Replace(basicJS, "resolve(ctx,u){", "async resolve(ctx,u){await new Promise(done=>setTimeout(done,500));", 1)
	f.enable(m, delayed)
	type completion struct {
		result Result
		err    error
	}
	start := func() <-chan completion {
		t.Helper()
		done := make(chan completion, 1)
		go func() { r, e := m.Resolve(t.Context(), sample); done <- completion{r, e} }()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for len(m.slots) == 0 {
			select {
			case <-tick.C:
			case <-deadline.C:
				t.Fatal("worker not started")
			case c := <-done:
				t.Fatalf("worker already completed: %+v", c)
			}
		}
		return done
	}
	running := start()
	f.manifest.Version = "1.1.0"
	f.enable(m, strings.Replace(delayed, `"ok"`, `"new"`, 1))
	if c := <-running; c.err != nil || c.result.Title != "ok" {
		t.Fatalf("original was replaced while executing: %+v", c)
	}
	r, err := m.Resolve(t.Context(), sample)
	if err != nil || r.Title != "new" {
		t.Fatalf("new module not loaded: %+v %v", r, err)
	}
	running = start()
	requireErr(t, m.Enable(id, false), nil)
	requireErr(t, (<-running).err, ErrDenied)
	requireErr(t, m.Enable(id, true), nil)
	running = start()
	requireErr(t, m.Uninstall(id), nil)
	requireErr(t, (<-running).err, ErrDenied)
}

func TestConcurrencyLimits(t *testing.T) {
	m := openTest(t, t.TempDir())
	requireErr(t, m.acquire(t.Context(), id), nil)
	defer m.release(id)
	requireErr(t, m.acquire(t.Context(), id), ErrBusy)
	for i := 1; i < cap(m.slots); i++ {
		requireErr(t, m.acquire(t.Context(), ""), nil)
		defer m.release("")
	}
	_, err := m.Resolve(t.Context(), source)
	requireErr(t, err, ErrBusy)
}
