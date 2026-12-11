//go:build !windows && !(darwin && arm64)

package main

import "os"

// systemLang — язык из окружения («ru_RU.UTF-8») для core.SetLang: Linux. На Android окружения
// нет — язык присылает страница (X-Lang).
func systemLang() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
