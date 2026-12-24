package plugins

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
)

type request struct {
	Source       string            `json:"source"`
	Entry        string            `json:"entry"`
	Operation    string            `json:"operation"`
	URL          string            `json:"url,omitempty"`
	File         *File             `json:"file,omitempty"`
	Event        *Event            `json:"event,omitempty"`
	Permissions  Permissions       `json:"permissions"`
	Storage      map[string]string `json:"storage,omitempty"`
	Settings     map[string]string `json:"settings,omitempty"`
	Locale       string            `json:"locale,omitempty"`
	Translations map[string]string `json:"translations,omitempty"`
}
type response struct {
	Value    json.RawMessage   `json:"value"`
	Storage  map[string]string `json:"storage,omitempty"`
	Effects  Effects           `json:"effects"`
	Info     int               `json:"info"`
	Warnings int               `json:"warnings"`
}

// The global limit covers compilation and execution. Storage writers are also
// serialized per ID to avoid lost updates to their isolated snapshots.
func (m *Manager) acquire(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.ctx.Err() != nil {
		return ErrClosed
	}
	if m.writing[id] {
		return ErrBusy
	}
	select {
	case m.slots <- struct{}{}:
		m.active.Add(1)
		if id != "" {
			m.writing[id] = true
		}
		return nil
	default:
		return ErrBusy
	}
}
func (m *Manager) release(id string) {
	m.mu.Lock()
	delete(m.writing, id)
	<-m.slots
	m.mu.Unlock()
	m.active.Done()
}

func (m *Manager) selectPlugin(id string, req request) (binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return binding{}, ErrClosed
	}
	if req.Operation == "resolve" {
		var best binding
		for _, p := range m.installed {
			if !p.Enabled || p.Type != "resolver" || !p.matches(req.URL) {
				continue
			}
			if best.module == nil || p.Builtin && !best.Builtin || p.Builtin == best.Builtin && p.ID < best.ID {
				best = p
			}
		}
		if best.module == nil {
			return binding{}, ErrNoMatch
		}
		return best, nil
	}
	p, ok := m.installed[id]
	if !ok || !p.Enabled {
		return binding{}, ErrDenied
	}
	switch req.Operation {
	case "refresh":
		if p.Type != "resolver" || !p.Permissions.Refresh || !p.matches(req.URL) {
			return binding{}, ErrDenied
		}
	case "process":
		if p.Type != "processor" || req.File == nil || !validFile(*req.File) {
			return binding{}, ErrDenied
		}
	case "event":
		e := req.Event
		if p.Type == "resolver" || p.Type == "processor" || e == nil || !keyPattern.MatchString(e.Kind) || !optionalText(e.Title, 512) || e.Source != "" && !p.Permissions.allows(e.Source) || e.File != nil && !validFile(*e.File) {
			return binding{}, ErrDenied
		}
	default:
		return binding{}, ErrDenied
	}
	return p, nil
}

func (m *Manager) prepare(ctx context.Context, p binding, req *request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.grant.Err() != nil {
		return ErrDenied
	}
	req.Source, req.Entry, req.Permissions = p.source, p.Entry, p.Permissions
	if req.Operation == "event" {
		req.Operation = p.Type
	}
	req.Locale = m.locale
	for _, lang := range []string{m.locale, strings.SplitN(m.locale, "-", 2)[0], "en-US", "en"} {
		if req.Translations = p.translations[lang]; req.Translations != nil {
			break
		}
	}
	if !p.Permissions.Storage && !p.Permissions.Settings {
		return nil
	}
	var settings, storage []byte
	if err := m.db.QueryRowContext(ctx, `SELECT settings,storage FROM plugins WHERE id=?`, p.ID).Scan(&settings, &storage); err != nil {
		return err
	}
	if p.Permissions.Settings && (len(settings) > maxKV || strictJSON(settings, &req.Settings) != nil || !validKV(req.Settings)) {
		return ErrLimit
	}
	if p.Permissions.Storage && (len(storage) > maxKV || strictJSON(storage, &req.Storage) != nil || !validKV(req.Storage)) {
		return ErrLimit
	}
	return nil
}

func (m *Manager) invoke(ctx context.Context, id string, req request, accept func(binding, response) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := m.selectPlugin(id, req)
	if err != nil {
		return err
	}
	writer := ""
	if p.Permissions.Storage {
		writer = p.ID
	}
	if err = m.acquire(ctx, writer); err != nil {
		return err
	}
	defer m.release(writer)
	if err = m.prepare(ctx, p, &req); err != nil {
		return err
	}
	r, err := runChild(ctx, p.grant, req, newNetworkBroker(p.Permissions))
	if err != nil {
		return err
	}
	if !p.validEffects(r.Effects) || !p.Permissions.Storage && r.Storage != nil || !validKV(r.Storage) {
		return ErrDenied
	}
	if err = accept(p, r); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	if p.grant.Err() != nil {
		return ErrDenied
	}
	if p.Permissions.Storage {
		data, err := json.Marshal(r.Storage)
		if err != nil {
			return err
		}
		if _, err = m.db.ExecContext(ctx, `UPDATE plugins SET storage=? WHERE id=?`, string(data), p.ID); err != nil {
			return err
		}
	}
	// Never forward raw plugin strings or signed URLs to application logs.
	if r.Info > 0 || r.Warnings > 0 {
		slog.Info("插件运行日志", "id", p.ID, "info", r.Info, "warnings", r.Warnings)
	}
	return nil
}

func (m *Manager) resolve(ctx context.Context, id, op, raw string) (Result, error) {
	var result Result
	err := m.invoke(ctx, id, request{Operation: op, URL: raw}, func(p binding, r response) error {
		if strictJSON(r.Value, &result) != nil || !p.Permissions.validResult(result) {
			return ErrRuntime
		}
		result.PluginID, result.Effects = p.ID, r.Effects
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}
func (m *Manager) Resolve(ctx context.Context, raw string) (Result, error) {
	return m.resolve(ctx, "", "resolve", raw)
}

// Refresh proposes replacement URLs only. The host must independently check
// identity, validators and prior checkpoints before changing a download.
func (m *Manager) Refresh(ctx context.Context, id, source string) (Result, error) {
	return m.resolve(ctx, id, "refresh", source)
}

func (m *Manager) Process(ctx context.Context, id string, file File) (Action, error) {
	var a Action
	err := m.invoke(ctx, id, request{Operation: "process", File: &file}, func(_ binding, r response) error {
		if strictJSON(r.Value, &a) != nil || !validAction(file, a) {
			return ErrRuntime
		}
		a.Effects = r.Effects
		return nil
	})
	if err != nil {
		return Action{}, err
	}
	return a, nil
}

// Dispatch runs one explicitly selected subscription, automation, notification,
// storage adapter or theme. Effects must be reviewed by the invoking service.
func (m *Manager) Dispatch(ctx context.Context, id string, event Event) (Effects, error) {
	var effects Effects
	err := m.invoke(ctx, id, request{Operation: "event", Event: &event}, func(p binding, r response) error {
		effects = r.Effects
		if p.Type == "theme" {
			var theme struct {
				Colors map[string]string `json:"colors"`
			}
			if strictJSON(r.Value, &theme) != nil || len(theme.Colors) == 0 {
				return ErrRuntime
			}
			effects.Colors = theme.Colors
			if !p.validEffects(effects) {
				return ErrDenied
			}
		}
		return nil
	})
	if err != nil {
		return Effects{}, err
	}
	return effects, nil
}
