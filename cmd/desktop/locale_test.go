package main

import (
	"fmt"
	"testing"
)

func TestDesktopLocaleRoundTrip(t *testing.T) {
	sh := isolatedShell(t)
	defaults := sh.current()
	for _, tc := range []struct{ locale, complete string }{
		{"zh-TW", "3 個任務下載完成"}, {"ja-JP", "3 件のダウンロードが完了しました"},
		{"ko-KR", "다운로드 3개 완료"}, {"en-US", "3 downloads complete"}, {"zh-CN", "3 个任务下载完成"},
	} {
		v := defaults
		v.Locale = tc.locale
		if err := sh.save(v); err != nil || sh.current() != v {
			t.Fatalf("save %s: %v", tc.locale, err)
		}
		loaded, err := loadShellSettings(sh.path, defaults)
		if err != nil || loaded != v {
			t.Fatalf("reload %s: %+v, %v", tc.locale, loaded, err)
		}
		if got := fmt.Sprintf(loaded.text("%d 个任务下载完成", "%d downloads complete"), 3); got != tc.complete {
			t.Errorf("%s: %q", tc.locale, got)
		}
		v.Locale = "ja"
		if sh.save(v) == nil || sh.current() != loaded {
			t.Fatal("invalid locale replaced a valid selection")
		}
	}
}
