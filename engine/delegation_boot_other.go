//go:build !windows

package main

import "time"

func delegationBootTime() time.Time { return time.Time{} }
