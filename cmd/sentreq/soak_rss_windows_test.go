package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

type processMemoryCounters struct {
	size, pageFaults               uint32
	peakWorkingSet, workingSet     uintptr
	peakPagedPool, pagedPool       uintptr
	peakNonPagedPool, nonPagedPool uintptr
	pagefile, peakPagefile         uintptr
}

func processRSS() (int64, error) {
	getMemory := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	var usage processMemoryCounters
	usage.size = uint32(unsafe.Sizeof(usage))
	ok, _, err := getMemory.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&usage)), uintptr(usage.size))
	if ok == 0 {
		return 0, err
	}
	return int64(usage.workingSet), nil
}
