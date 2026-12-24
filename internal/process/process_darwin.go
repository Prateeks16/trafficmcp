package process

import (
	"context"
	"net/netip"
	"os/exec"
	"time"
)

const patience = 50 * time.Millisecond // lsof is a program that has to start first

// lsofLimit is how long lsof can take. Usually it needs a fraction of a second.
const lsofLimit = 2 * time.Second

func find(client, server netip.AddrPort, _ time.Time) Program {
	ctx, cancel := context.WithTimeout(context.Background(), lsofLimit)
	defer cancel()
	// -n and -P keep names of hosts and ports out, +c0 does not cut the name of the
	// program, and -F makes output for other programs: p is the PID, c the name,
	// and n the connection. lsof reads all of that at once.
	output, _ := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "+c0", "-a", "-iTCP@"+client.String(), "-sTCP:ESTABLISHED", "-Fpcn").Output()
	return fromLsof(string(output), client, server)
}
