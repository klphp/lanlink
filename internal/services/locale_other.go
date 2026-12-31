//go:build !darwin && !windows

package services

import "os"

// detectSystemLocale 其它平台用 LANG / LC_ALL。
func detectSystemLocale() string {
	for _, k := range []string{"LC_ALL", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
