package i18n

import "syscall"

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	getUserDefaultUILanguage = kernel32.NewProc("GetUserDefaultUILanguage")
)

// systemLanguage maps the Windows UI language: Chinese → zh-CN,
// anything else → en.
func systemLanguage() string {
	ret, _, _ := getUserDefaultUILanguage.Call()
	langID := uint16(ret)
	if langID&0x3FF == 0x04 { // LANG_CHINESE
		return LangZH
	}
	return LangEN
}
