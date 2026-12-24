package main

import (
	"strings"
	"testing"
)

func TestDesktopShellLoginPlist(t *testing.T) {
	s := string(loginPlist("/mock dir/<binary>&"))
	if !strings.Contains(s, "<array><string>/mock dir/&lt;binary&gt;&amp;</string></array>") {
		t.Fatal(s)
	}
}
