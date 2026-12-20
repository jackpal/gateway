//go:build darwin

package gateway

import "syscall"

func isScopedRoute(flags int) bool {
	return flags&syscall.RTF_IFSCOPE != 0
}
