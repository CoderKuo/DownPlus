package main

import "testing"

func TestProfileChannels(t *testing.T) {
	dev, devID := desktopProfile("2.0.0-dev.0")
	stable, stableID := desktopProfile("2.0.0")
	if dev == stable || devID == stableID || stable != "DownPlus" || stableID != "com.downplus.desktop" {
		t.Fatal("the development channel must not open the stable profile or forward launch arguments to it")
	}
	if f, id := desktopProfile("2.0.0-dev.1"); f != dev || id != devID {
		t.Fatal("development upgrade changed profile")
	}
}
