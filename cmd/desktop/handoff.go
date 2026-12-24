package main

import (
	"errors"
	"sync"

	"downplus/internal/handoff"
)

type handoffState struct {
	mu           sync.Mutex
	closed       bool
	file, folder *handoff.Selection
	session      *handoff.Session
}

var errHandoff = errors.New("handoff: unavailable")

func (s *TaskService) HandoffNetworks() ([]handoff.Network, error) {
	return handoff.Networks()
}

// The native chooser is the only source of paths. The WebView gets a label
// and a one-use ID; starting a session with stale or fabricated IDs fails.
func (s *TaskService) HandoffPick(directory bool) (*handoff.Selection, error) {
	var path string
	var err error
	if directory {
		path, err = s.PickDirectory()
	} else {
		path, err = s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseDirectories(false).CanChooseFiles(true).PromptForSingleSelection()
	}
	if err != nil {
		return nil, errHandoff
	}
	if path == "" {
		return nil, nil
	}
	choice, err := handoff.Select(path, directory)
	if err != nil {
		return nil, err
	}
	h := &s.handoff
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.status().Active {
		return nil, errHandoff
	}
	if directory {
		h.folder = choice
	} else {
		h.file = choice
	}
	return choice, nil
}

func (h *handoffState) status() handoff.Status {
	if h.session != nil {
		if st := h.session.Status(); st.Active {
			return st
		}
		h.session.Close()
		h.session = nil
	}
	return handoff.Status{}
}

func (s *TaskService) HandoffStatus() handoff.Status {
	h := &s.handoff
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status()
}

func (s *TaskService) HandoffStart(networkID, fileID, folderID string) (handoff.Status, error) {
	h := &s.handoff
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.status().Active || (fileID == "" && folderID == "") {
		return handoff.Status{}, errHandoff
	}
	var file, folder *handoff.Selection
	if fileID != "" {
		if h.file == nil || h.file.ID != fileID {
			return handoff.Status{}, errHandoff
		}
		file = h.file
	}
	if folderID != "" {
		if h.folder == nil || h.folder.ID != folderID {
			return handoff.Status{}, errHandoff
		}
		folder = h.folder
	}
	session, err := handoff.Start(networkID, file, folder)
	if err != nil {
		return handoff.Status{}, err
	}
	h.session, h.file, h.folder = session, nil, nil
	return session.Status(), nil
}

func (h *handoffState) stop(exiting bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = h.closed || exiting
	h.file, h.folder = nil, nil
	if h.session != nil {
		h.session.Close()
		h.session = nil
	}
}

func (s *TaskService) HandoffStop()  { s.handoff.stop(false) }
func (s *TaskService) closeHandoff() { s.handoff.stop(true) }
