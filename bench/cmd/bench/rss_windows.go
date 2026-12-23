package main

import (
	"syscall"
	"time"
	"unsafe"
)

type processMemoryCounters struct {
	size, pageFaults               uint32
	peakWorkingSet, workingSet     uintptr
	peakPagedPool, pagedPool       uintptr
	peakNonPagedPool, nonPagedPool uintptr
	pagefile, peakPagefile         uintptr
}

var getMemory = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// rss returns the working set of a process in bytes.
func rss(pid int) (int64, error) {
	const queryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(queryLimitedInformation|0x0010, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(h)
	var usage processMemoryCounters
	usage.size = uint32(unsafe.Sizeof(usage))
	ok, _, err := getMemory.Call(uintptr(h), uintptr(unsafe.Pointer(&usage)), uintptr(usage.size))
	if ok == 0 {
		return 0, err
	}
	return int64(usage.workingSet), nil
}

var (
	qpc     = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryPerformanceCounter")
	qpf     = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryPerformanceFrequency")
	qpcFreq = func() int64 {
		var f int64
		qpf.Call(uintptr(unsafe.Pointer(&f)))
		return f
	}()
)

// ticks reads the high-resolution counter. Go's clock on Windows can move in
// steps of about half a millisecond, too coarse for requests on one machine.
func ticks() int64 {
	var t int64
	qpc.Call(uintptr(unsafe.Pointer(&t)))
	return t
}

func since(start int64) time.Duration {
	return time.Duration((ticks() - start) * int64(time.Second) / qpcFreq)
}
