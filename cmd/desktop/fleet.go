package main

import (
	"context"
	"path/filepath"
	"sync"

	"downplus/internal/fleet"
)

type fleetState struct {
	mu     sync.Mutex
	store  *fleet.Fleet
	closed bool
}

// Lazy so that a missing or damaged optional node list cannot prevent startup.
func (s *TaskService) openFleet() (*fleet.Fleet, error) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.closed || s.shell == nil || s.shell.path == "" {
		return nil, fleet.ErrClosed
	}
	if s.fleet.store == nil {
		store, err := fleet.Open(filepath.Dir(s.shell.path))
		if err != nil {
			return nil, err
		}
		s.fleet.store = store
	}
	return s.fleet.store, nil
}

func (s *TaskService) closeFleet() {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	s.fleet.closed = true
	if s.fleet.store != nil {
		s.fleet.store.Close()
		s.fleet.store = nil
	}
}

func (s *TaskService) FleetNodes() ([]fleet.Entry, error) {
	f, err := s.openFleet()
	if err != nil {
		return nil, err
	}
	return f.List()
}

func (s *TaskService) FleetAdd(name, kind, origin, token string) (fleet.Entry, error) {
	f, err := s.openFleet()
	if err != nil {
		return fleet.Entry{}, err
	}
	return f.Add(name, kind, origin, token)
}

func (s *TaskService) FleetToken(id, token string) (fleet.Entry, error) {
	f, err := s.openFleet()
	if err != nil {
		return fleet.Entry{}, err
	}
	return f.SetToken(id, token)
}

func (s *TaskService) FleetRemove(id string) error {
	f, err := s.openFleet()
	if err != nil {
		return err
	}
	return f.Remove(id)
}

func (s *TaskService) FleetTasks(ctx context.Context, id string) ([]fleet.Task, error) {
	f, err := s.openFleet()
	if err != nil {
		return nil, err
	}
	return f.Tasks(ctx, id)
}

func (s *TaskService) FleetAction(ctx context.Context, id, taskID, action string) error {
	f, err := s.openFleet()
	if err != nil {
		return err
	}
	return f.Action(ctx, id, taskID, action)
}

func (s *TaskService) FleetCreate(ctx context.Context, id, raw string, paused bool) error {
	f, err := s.openFleet()
	if err != nil {
		return err
	}
	return f.Create(ctx, id, raw, paused)
}

func (s *TaskService) FleetSearch(ctx context.Context, ids []string, query, kind string) ([]fleet.SearchGroup, error) {
	f, err := s.openFleet()
	if err != nil {
		return nil, err
	}
	return f.Search(ctx, ids, query, kind)
}

func (s *TaskService) FleetRelaySources() ([]fleet.RelaySource, error) {
	if s.manager == nil {
		return nil, fleet.ErrClosed
	}
	f, err := s.openFleet()
	if err != nil {
		return nil, err
	}
	nodes, err := f.List()
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if n.HasToken {
			return fleet.RelaySources(s.manager.List().Tasks), nil
		}
	}
	return []fleet.RelaySource{}, nil
}

func (s *TaskService) FleetRelayPreview(id string, in fleet.RelayRequest) (fleet.RelayPreview, error) {
	f, err := s.openFleet()
	if err != nil {
		return fleet.RelayPreview{}, err
	}
	if s.manager == nil && in.TaskID != "" {
		return fleet.RelayPreview{}, fleet.ErrClosed
	}
	return f.PreviewRelay(id, in, s.manager.Get)
}

func (s *TaskService) FleetRelayResolve(ctx context.Context, id, reviewID string, accept bool) error {
	f, err := s.openFleet()
	if err != nil {
		return err
	}
	return f.ResolveRelay(ctx, id, reviewID, accept, s.manager.Get)
}
