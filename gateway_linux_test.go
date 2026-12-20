//go:build linux

package gateway

import (
	"errors"
	"io/fs"
	"testing"
)

func TestCombineFallbackError(t *testing.T) {
	procErr := fs.ErrPermission
	noGW := &ErrNoGateway{}
	if got := combineFallbackError(noGW, procErr); got != noGW {
		t.Fatalf("got %v, want %v", got, noGW)
	}
	if got := combineFallbackError(procErr, noGW); got != noGW {
		t.Fatalf("got %v, want %v", got, noGW)
	}

	cantParse := &ErrCantParse{}
	joined := combineFallbackError(procErr, cantParse)
	if !errors.Is(joined, fs.ErrPermission) {
		t.Fatalf("expected joined error %v to match ErrPermission", joined)
	}
	var cp *ErrCantParse
	if !errors.As(joined, &cp) {
		t.Fatalf("expected joined error %v to match *ErrCantParse", joined)
	}
}
