package main

import (
	"context"
	"testing"
)

func TestOldLinkCheckCannotUnregisterReplacement(t *testing.T) {
	first, cancelFirst := context.WithCancel(context.Background())
	second, cancelSecond := context.WithCancel(context.Background())
	defer cancelFirst()
	defer cancelSecond()
	old := registerLinkCheck("replace-test", cancelFirst)
	current := registerLinkCheck("replace-test", cancelSecond)
	if first.Err() == nil {
		t.Fatal("replacement did not cancel the prior request")
	}
	unregisterLinkCheck("replace-test", old)
	(&TaskService{}).CancelLinkCheck("replace-test")
	if second.Err() == nil {
		t.Fatal("prior completion removed the replacement cancellation handle")
	}
	unregisterLinkCheck("replace-test", current)
}

func TestCancelLinkCheckCancelsOnlyNamedRequest(t *testing.T) {
	first, cancelFirst := context.WithCancel(context.Background())
	second, cancelSecond := context.WithCancel(context.Background())
	defer cancelFirst()
	defer cancelSecond()
	firstOp := registerLinkCheck("first-test", cancelFirst)
	secondOp := registerLinkCheck("second-test", cancelSecond)
	defer unregisterLinkCheck("first-test", firstOp)
	defer unregisterLinkCheck("second-test", secondOp)
	(&TaskService{}).CancelLinkCheck("first-test")
	if first.Err() == nil || second.Err() != nil {
		t.Fatal("cancellation crossed request boundary")
	}
}
