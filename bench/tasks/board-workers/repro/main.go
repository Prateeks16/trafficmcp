// The reproducer of this task: starts the team's API (the API Pulse mock API),
// then runs the board from the task folder against it, the way the team's
// staging setup does.
package main

import (
	"fmt"
	"os"
	"os/exec"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	api := kit.StartMockAPI(dir)
	defer api.Stop()
	exe := kit.Build(dir, "board")

	cmd := exec.Command(exe)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "BOARD_API="+api.Base, "BOARD_WORKERS=8", "HTTP_PROXY="+os.Getenv(kit.ProxyVar))
	err := cmd.Run()
	if err != nil {
		api.Stop()
		kit.Fail("board did not finish cleanly (%v)", err)
	}
	fmt.Println("ok")
}
