package main

import (
	"fmt"
	"strconv"
)

type ThrottleInfo struct {
	Available        bool
	PackageCount     string
	PackageSession   int64
	PackageTotalTime string
	PackageMaxTime   string
	CoreCount        string
	CoreSession      int64
	CoreTotalTime    string
	CoreMaxTime      string
}

type throttleState struct {
	dirs []string
	base map[string]int64 // event counts at startup, by path
}

func discoverThrottle(fr FileReader, coreMap map[int]int) throttleState {
	state := throttleState{base: make(map[string]int64)}
	for cpu := range coreMap {
		dir := fmt.Sprintf(cpuThrottleDir, cpu)
		found := false
		for _, name := range []string{pkgThrottleCount, coreThrottleCount} {
			if v, ok := readInt(fr, dir+name); ok {
				state.base[dir+name] = v
				found = true
			}
		}
		if found {
			state.dirs = append(state.dirs, dir)
		}
	}
	return state
}

// The kernel counts one event on every CPU that receives the interrupt, so summing would double count.
func (s throttleState) worst(fr FileReader, name string) (value, session int64) {
	value = -1
	for _, dir := range s.dirs {
		v, ok := readInt(fr, dir+name)
		if !ok {
			continue
		}
		value = max(value, v)
		if base, ok := s.base[dir+name]; ok {
			session = max(session, v-base)
		}
	}
	return value, session
}

// timed returns the CPUs whose throttle times need reading. Without events all times are zero,
// so one CPU is enough to tell whether the kernel provides them.
func (s throttleState) timed(events int64) throttleState {
	if events == 0 {
		s.dirs = s.dirs[:1]
	}
	return s
}

func readThrottleInfo(fr FileReader, state throttleState) ThrottleInfo {
	if len(state.dirs) == 0 {
		return ThrottleInfo{}
	}

	pkgCount, pkgSession := state.worst(fr, pkgThrottleCount)
	pkgTimes := state.timed(pkgCount)
	pkgTotal, _ := pkgTimes.worst(fr, pkgThrottleTotal)
	pkgMax, _ := pkgTimes.worst(fr, pkgThrottleMax)
	coreCount, coreSession := state.worst(fr, coreThrottleCount)
	coreTimes := state.timed(coreCount)
	coreTotal, _ := coreTimes.worst(fr, coreThrottleTotal)
	coreMax, _ := coreTimes.worst(fr, coreThrottleMax)

	return ThrottleInfo{
		Available:        true,
		PackageCount:     formatThrottle(pkgCount, formatCount),
		PackageSession:   pkgSession,
		PackageTotalTime: formatThrottle(pkgTotal, formatDuration),
		PackageMaxTime:   formatThrottle(pkgMax, formatMs),
		CoreCount:        formatThrottle(coreCount, formatCount),
		CoreSession:      coreSession,
		CoreTotalTime:    formatThrottle(coreTotal, formatDuration),
		CoreMaxTime:      formatThrottle(coreMax, formatMs),
	}
}

func formatThrottle(v int64, format func(int64) string) string {
	if v < 0 {
		return "N/A"
	}
	return format(v)
}

func formatCount(v int64) string {
	return strconv.FormatInt(v, 10)
}

func formatMs(ms int64) string {
	return fmt.Sprintf("%d ms", ms)
}

func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	sec := ms / 1000
	if sec < 60 {
		return fmt.Sprintf("%d seconds", sec)
	}
	min := sec / 60
	remSec := sec % 60
	if min < 60 {
		return fmt.Sprintf("%d min %d sec", min, remSec)
	}
	hr := min / 60
	remMin := min % 60
	return fmt.Sprintf("%d hr %d min", hr, remMin)
}
