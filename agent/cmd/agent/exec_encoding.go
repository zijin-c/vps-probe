package main

import (
	"runtime"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// consoleText 把命令输出转成 UTF-8。中文 Windows 的控制台程序按 GBK（代码页 936）输出，
// 直接当 UTF-8 显示会乱码；已经是合法 UTF-8 的输出原样返回。
func consoleText(b []byte) string {
	if runtime.GOOS != "windows" || utf8.Valid(b) {
		return string(b)
	}
	if s, err := simplifiedchinese.GBK.NewDecoder().Bytes(b); err == nil {
		return string(s)
	}
	return string(b)
}
