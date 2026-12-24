package main

import (
	"errors"
	"os"

	"downplus/internal/core"
	"downplus/internal/task"
)

// Like Create, including site rules and automatic categories, but never make
// a directory, register a download or send a request while checking names.
func (s *TaskService) CheckDuplicates(inputs []task.Input) ([]core.Duplicate, error) {
	batch, err := s.planInputs(inputs)
	if err != nil {
		return nil, err
	}
	return s.manager.CheckDuplicates(batch)
}

// The webview cannot pass an arbitrary result path to an "open file" command.
// Resolve the target again and only open its containing directory.
func (s *TaskService) LocateDuplicate(input task.Input) error {
	batch, err := s.planInputs([]task.Input{input})
	if err != nil {
		return err
	}
	t, err := task.New(batch[0])
	if err != nil {
		return err
	}
	if _, err := os.Lstat(t.Path()); err != nil {
		return errors.New(s.shell.current().text("目标文件已移动或不可访问", "The file has moved or is inaccessible."))
	}
	return openTaskDirectory(t.Directory)
}

func (s *TaskService) PreviewRename(ids []string, rule core.RenameRule) ([]core.RenameRow, error) {
	rows, err := s.manager.PreviewRename(ids, rule)
	return rows, s.renameError(err)
}

func (s *TaskService) RenameBatch(rule core.RenameRule, preview []core.RenameRow) (core.RenameResult, error) {
	result, err := s.manager.RenameBatch(rule, preview)
	return result, s.renameError(err)
}

func (s *TaskService) renameError(err error) error {
	if err == nil || s.shell.current().Locale != "en-US" {
		return err
	}
	switch err {
	case core.ErrRenameCount:
		return errors.New("Choose between 1 and 100 distinct tasks.")
	case core.ErrRenamePattern:
		return errors.New("Invalid regular expression or replacement too long.")
	case core.ErrRenameTemplate:
		return errors.New("Check the template, sequence and date. Only {name}, {ext}, {n} and {date} are supported.")
	}
	return err
}
