package main

import "downplus/internal/storage"

func (s *TaskService) QueueGroups() ([]storage.QueueGroup, error) { return s.manager.QueueGroups() }
func (s *TaskService) CreateQueueGroup(name string) (storage.QueueGroup, error) {
	return s.manager.CreateQueueGroup(name)
}
func (s *TaskService) RenameQueueGroup(id, name string) error {
	return s.manager.RenameQueueGroup(id, name)
}
func (s *TaskService) DeleteQueueGroup(id string) error { return s.manager.DeleteQueueGroup(id) }
func (s *TaskService) SetQueueGroupMembers(groupID string, add, remove []string) error {
	return s.manager.SetQueueGroupMembers(groupID, add, remove)
}
func (s *TaskService) MoveQueueGroupMember(groupID, id, before string) error {
	return s.manager.MoveQueueGroupMember(groupID, id, before)
}
