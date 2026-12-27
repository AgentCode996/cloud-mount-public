//go:build windows

package main

import (
	"errors"
	"syscall"
	"time"
	"unsafe"
)

var moveFileExW = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

func atomicReplaceFile(from, to string) error {
	src, e := syscall.UTF16PtrFromString(from)
	if e != nil {
		return e
	}
	dst, e := syscall.UTF16PtrFromString(to)
	if e != nil {
		return e
	}
	// REPLACE_EXISTING | WRITE_THROUGH, without COPY_ALLOWED: same-volume
	// replacement only. Never remove the original destination as a fallback.
	var last error
	for attempt := 0; attempt < 6; attempt++ {
		result, _, callErr := moveFileExW.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), uintptr(0x1|0x8))
		if result != 0 {
			return nil
		}
		last = callErr
		// Antivirus/indexers/readers may briefly deny sharing. Keep retries
		// bounded; permission denial cannot be worked around.
		if !errors.Is(callErr, syscall.Errno(32)) && !errors.Is(callErr, syscall.Errno(33)) && !errors.Is(callErr, syscall.Errno(5)) {
			return callErr
		}
		if attempt < 5 {
			time.Sleep(time.Duration(25*(1<<attempt)) * time.Millisecond)
		}
	}
	return last
}
