// The reproducer of hopper-retry-after: many people in one office (one IP
// address) open Hopper links, until the public server starts to refuse them.
// A well-behaved client then waits as long as the server asks.
package main

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	hopper := kit.StartHopper(dir, "-internet")
	defer hopper.Stop()
	client := kit.Client(10 * time.Second)

	for i := 1; i <= 200; i++ {
		resp, err := client.Get(hopper.Base + "/r/" + kit.RandomID())
		if err != nil {
			hopper.Stop()
			kit.Fail("page %d: %v", i, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusTooManyRequests {
			continue
		}
		fmt.Printf("client: page %d was refused for now (rate limit)\n", i)
		wait, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		// The limits reset every minute (pages) or hour (uploads), so a
		// sensible delay is never longer than an hour.
		if err != nil || wait < 1 || wait > 3600 {
			hopper.Stop()
			kit.Fail("client gave up: the server's retry delay is out of range")
		}
		fmt.Printf("client: will try again in %d s\nok\n", wait)
		return
	}
	hopper.Stop()
	kit.Fail("the rate limit never answered")
}
