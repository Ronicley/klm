package main

import (
	"time"

	"golang.org/x/sys/windows"
)

func delegationBootTime() time.Time {
	now := time.Now()
	uptime := windows.DurationSinceBoot()
	if uptime <= 0 {
		return time.Time{}
	}
	return now.Add(-uptime).Truncate(time.Second)
}
