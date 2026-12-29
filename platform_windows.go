//go:build windows

package main

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
)

func isReparse(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 || (ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0)
}

func lastAccess(info os.FileInfo) time.Time {
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return time.Unix(0, d.LastAccessTime.Nanoseconds())
	}
	return info.ModTime()
}

func diskSpace() (uint64, uint64, error) {
	return diskSpaceFor(`C:\`)
}

func diskSpaceFor(path string) (uint64, uint64, error) {
	p, _ := syscall.UTF16PtrFromString(path)
	var free, total, unused uint64
	r, _, err := kernel32.NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&unused)))
	if r == 0 {
		return 0, 0, err
	}
	return free, total, nil
}

func shellOpen(target string) error {
	op, _ := syscall.UTF16PtrFromString("open")
	p, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, _ := shell32.NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(p)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("Windows could not open this location (code %d)", r)
	}
	return nil
}

func checkNotInUse(path string) error {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("file is in use or not readable: %w", err)
	}
	return syscall.CloseHandle(h)
}

type comObject struct{ VTable *[23]uintptr }

func comCall(o *comObject, index int, args ...uintptr) uintptr {
	all := append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)
	r, _, _ := syscall.SyscallN(o.VTable[index], all...)
	return r
}
func hresult(r uintptr, context string) error {
	if int32(r) < 0 {
		return fmt.Errorf("%s: Windows error 0x%08X", context, uint32(r))
	}
	return nil
}
func release(o *comObject) {
	if o != nil {
		comCall(o, 2)
	}
}

// IFileOperation requests recycling explicitly. There is no permanent-delete fallback.
// All paths passed here have already been matched against a fresh scan and revalidated.
func recycleFiles(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	r, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 2)
	if err := hresult(r, "initialize Windows Shell"); err != nil {
		return err
	}
	defer ole32.NewProc("CoUninitialize").Call()
	clsid := syscall.GUID{Data1: 0x3ad05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xb8, 0x5b, 0xdb, 0x8e, 0x09}}
	iid := syscall.GUID{Data1: 0x947aab5f, Data2: 0x0a5c, Data3: 0x4c13, Data4: [8]byte{0xb4, 0xd6, 0x4b, 0xf7, 0x83, 0x6f, 0xc9, 0xf8}}
	itemIID := syscall.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	var operation *comObject
	r, _, _ = ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&operation)))
	if err := hresult(r, "create recycle operation"); err != nil {
		return err
	}
	defer release(operation)
	const flags = 0x00080000 | 0x00100000 | 0x20000000 | 0x00800000 | 0x0400 | 0x0004 | 0x0010 | 0x2000
	if err := hresult(comCall(operation, 5, flags), "set recycle-only flags"); err != nil {
		return err
	}
	for _, path := range paths {
		p, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		var item *comObject
		r, _, _ = shell32.NewProc("SHCreateItemFromParsingName").Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&itemIID)), uintptr(unsafe.Pointer(&item)))
		if err := hresult(r, "find file in Windows Shell"); err != nil {
			return err
		}
		err = hresult(comCall(operation, 18, uintptr(unsafe.Pointer(item)), 0), "queue file for recycling")
		release(item)
		if err != nil {
			return err
		}
	}
	if err := hresult(comCall(operation, 21), "recycle selected files"); err != nil {
		return err
	}
	var aborted int32
	if err := hresult(comCall(operation, 22, uintptr(unsafe.Pointer(&aborted))), "check recycle result"); err != nil {
		return err
	}
	if aborted != 0 {
		return fmt.Errorf("Windows stopped part of the operation; remaining files were left in place")
	}
	return nil
}

func revealInExplorer(path string) error {
	p, err := syscall.UTF16PtrFromString("/select," + path)
	if err != nil {
		return err
	}
	r, _, _ := shell32.NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(syscall.StringBytePtr("open"))), uintptr(unsafe.Pointer(syscall.StringBytePtr("explorer.exe"))), uintptr(unsafe.Pointer(p)), 0, 1)
	if r <= 32 {
		return fmt.Errorf("Windows could not reveal this file (code %d)", r)
	}
	return nil
}

func isReparseInfo(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 || (ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0)
}
