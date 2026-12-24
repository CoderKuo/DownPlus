package main

import (
	"downplus/internal/lan"
	"downplus/internal/lan/batch"
)

// Picker, journal and migration errors can contain private local paths.
func lanExchangeError(err error) error {
	if err != nil {
		return errLANUnavailable
	}
	return nil
}

// Called with lan.mu held. Journal recovery needs neither the keyring nor a listener.
func (s *TaskService) lanExchangeLocked() (*lan.Exchange, error) {
	l := &s.lan
	if err := l.ensureStore(); err != nil {
		return nil, errLANUnavailable
	}
	if l.exchange == nil {
		var migration lan.Migration
		if s.manager != nil {
			migration = s.manager
		}
		e, err := lan.NewExchange(l.store, l.dir, migration)
		if err != nil {
			return nil, errLANUnavailable
		}
		l.exchange = e
	}
	return l.exchange, nil
}

func (s *TaskService) lanExchange() (*lan.Exchange, error) {
	s.lan.mu.Lock()
	defer s.lan.mu.Unlock()
	return s.lanExchangeLocked()
}

// Capture this capability before opening any picker. Never re-resolve it after
// the user chooses a path: the new session might belong to another device.
func (s *TaskService) lanConnection() (*lan.Connection, error) {
	e, err := s.lanExchange()
	if err != nil {
		return nil, err
	}
	c, err := e.Active()
	return c, lanExchangeError(err)
}

func (s *TaskService) LANExchangeStart(networkID, fingerprint, address string, quotaMiB int64) error {
	l := &s.lan
	l.mu.Lock()
	e, err := s.lanExchangeLocked()
	if err == nil {
		err = l.ensurePairing()
	}
	identity := l.identity
	l.mu.Unlock()
	if err != nil {
		return errLANUnavailable
	}
	return lanExchangeError(e.Start(identity, networkID, fingerprint, address, quotaMiB))
}

func (s *TaskService) LANExchangeStatus() (lan.ExchangeStatus, error) {
	e, err := s.lanExchange()
	if err != nil {
		return lan.ExchangeStatus{}, err
	}
	status, err := e.Status()
	if err != nil {
		return lan.ExchangeStatus{}, errLANUnavailable
	}
	return status, nil
}

func (s *TaskService) LANExchangeStop() error {
	e, err := s.lanExchange()
	if err != nil {
		return err
	}
	e.Stop()
	return nil
}

func (s *TaskService) LANSendText(text string) error {
	c, err := s.lanConnection()
	if err != nil {
		return err
	}
	return lanExchangeError(c.SendText(text))
}

func (s *TaskService) LANDecideText(id string, copyText bool) error {
	e, err := s.lanExchange()
	if err != nil {
		return err
	}
	var write func(string) bool
	if copyText && s.app != nil {
		write = s.app.Clipboard.SetText
	}
	return lanExchangeError(e.DecideText(id, copyText, write))
}

func (s *TaskService) LANSendFiles(directory bool) error {
	c, err := s.lanConnection()
	if err != nil || s.app == nil {
		return errLANUnavailable
	}
	paths, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).
		CanChooseDirectories(directory).CanChooseFiles(!directory).PromptForMultipleSelection()
	if err != nil || len(paths) == 0 {
		return lanExchangeError(err)
	}
	return lanExchangeError(c.SendFiles(paths))
}

func (s *TaskService) LANSendTask(taskID string) error {
	c, err := s.lanConnection()
	if err != nil {
		return err
	}
	return lanExchangeError(c.SendTask(taskID))
}

func (s *TaskService) pickLANDirectory() (string, error) {
	if s.app == nil {
		return "", errLANUnavailable
	}
	dir, err := s.PickDirectory()
	return dir, lanExchangeError(err)
}

func (s *TaskService) LANSendSync(bidirectional bool) error {
	c, err := s.lanConnection()
	if err != nil {
		return err
	}
	dir, err := s.pickLANDirectory()
	if err != nil || dir == "" {
		return err
	}
	return lanExchangeError(c.SendSync(dir, bidirectional))
}

func (s *TaskService) LANPreview(id string) (*lan.Preview, error) {
	c, err := s.lanConnection()
	if err != nil {
		return nil, err
	}
	dir, err := s.pickLANDirectory()
	if err != nil || dir == "" {
		return nil, err
	}
	preview, err := c.Preview(id, dir)
	if err != nil {
		return nil, errLANUnavailable
	}
	return &preview, nil
}

func (s *TaskService) LANAccept(id string, choices []batch.Choice, reply bool) error {
	c, err := s.lanConnection()
	if err != nil {
		return err
	}
	var replyDir string
	if reply {
		// A destination chosen for preview is not consent to send its contents.
		replyDir, err = s.pickLANDirectory()
		if err != nil || replyDir == "" {
			return err
		}
	}
	return lanExchangeError(c.Accept(id, choices, replyDir))
}

func (s *TaskService) LANAction(id, action string) error {
	e, err := s.lanExchange()
	if err != nil {
		return err
	}
	return lanExchangeError(e.Action(id, action))
}

func (s *TaskService) LANImportTask(id string) error {
	e, err := s.lanExchange()
	if err != nil {
		return err
	}
	return lanExchangeError(e.ImportTask(id))
}

func (s *TaskService) LANShareLibrary(enable bool) error {
	c, err := s.lanConnection()
	if err != nil {
		return err
	}
	var dir string
	if enable {
		dir, err = s.pickLANDirectory()
		if err != nil || dir == "" {
			return err
		}
	}
	return lanExchangeError(c.ShareLibrary(dir))
}

func (s *TaskService) LANBrowseLibrary(page int) (lan.LibraryPage, error) {
	c, err := s.lanConnection()
	if err != nil {
		return lan.LibraryPage{}, err
	}
	listing, err := c.Browse(page)
	if err != nil {
		return lan.LibraryPage{}, errLANUnavailable
	}
	return listing, nil
}

func (s *TaskService) LANPull(id string) error {
	c, err := s.lanConnection()
	if err != nil {
		return err
	}
	return lanExchangeError(c.Pull(id))
}
