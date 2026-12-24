//go:build !windows && !linux && !darwin

package process

import (
	"net/netip"
	"time"
)

const patience = 0

func find(_, _ netip.AddrPort, _ time.Time) Program { return Program{} }
