//go:build dragonfly || freebsd || netbsd || openbsd

package gateway

func isScopedRoute(int) bool {
	return false
}
