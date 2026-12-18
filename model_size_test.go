package main

import (
	"testing"
	"unsafe"
)

// model must stay copyable on the stack (Go moves implicit copies over 64 KB to the heap).
func TestModelSize(t *testing.T) {
	if n := unsafe.Sizeof(model{}); n > 64<<10 {
		t.Fatalf("model is %d bytes; keep it under 64 KiB (make big fields pointers)", n)
	} else {
		t.Logf("model is %d bytes", n)
	}
}
