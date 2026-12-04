package main

import (
	"runtime"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestConsoleTextKeepsUTF8(t *testing.T) {
	if got := consoleText([]byte("找不到文件 ok")); got != "找不到文件 ok" {
		t.Fatalf("utf-8 changed: %q", got)
	}
}

func TestConsoleTextDecodesGBKOnWindows(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("找不到文件"))
	got := consoleText(gbk)
	if runtime.GOOS == "windows" && got != "找不到文件" {
		t.Fatalf("gbk not decoded: %q", got)
	}
	if runtime.GOOS != "windows" && got != string(gbk) {
		t.Fatalf("non-windows output should be untouched")
	}
}
