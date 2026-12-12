//go:build unix

package boxproto

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func diskUsage(path string) (totalBytes, freeBytes uint64) {
	if path == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		if path != "/" {
			if err2 := syscall.Statfs("/", &st); err2 != nil {
				return 0, 0
			}
		} else {
			return 0, 0
		}
	}
	bsize := uint64(st.Bsize)
	return st.Blocks * bsize, st.Bavail * bsize
}

func memUsage() (totalBytes, usedBytes uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	var memTotalKB, memAvailKB, memFreeKB uint64
	var hasAvail bool
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			memTotalKB = val
		case "MemAvailable:":
			memAvailKB = val
			hasAvail = true
		case "MemFree:":
			memFreeKB = val
		}
	}
	if memTotalKB == 0 {
		return 0, 0
	}
	availKB := memFreeKB
	if hasAvail {
		availKB = memAvailKB
	}
	totalBytes = memTotalKB * 1024
	if availKB <= memTotalKB {
		usedBytes = (memTotalKB - availKB) * 1024
	}
	return totalBytes, usedBytes
}
