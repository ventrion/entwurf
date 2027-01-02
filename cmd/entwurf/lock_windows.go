package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func lockWorkspace(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	const exclusiveImmediate = 0x02 | 0x01
	var offset syscall.Overlapped
	ok, _, lockErr := lockFileEx.Call(f.Fd(), exclusiveImmediate, 0, 1, 0, uintptr(unsafe.Pointer(&offset)))
	runtime.KeepAlive(f)
	if ok == 0 {
		f.Close()
		return nil, fmt.Errorf("Entwurf cannot open workspace %s: %w", dir, lockErr)
	}
	return func() { f.Close() }, nil
}
