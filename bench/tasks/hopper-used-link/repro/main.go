// The reproducer of hopper-used-link: a file is sent on a public server, the
// server restarts (a deploy), and someone tries to use the old link again.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	state := filepath.Join(dir, ".data", "used-links.txt")
	os.RemoveAll(filepath.Dir(state))
	os.MkdirAll(filepath.Dir(state), 0o755)
	client := kit.Client(15 * time.Second)
	id := kit.RandomID()

	hopper := kit.StartHopper(dir, "-internet", "-state-file", state)
	sent := make(chan error, 1)
	go func() {
		code, err := kit.Send(context.Background(), client, hopper.Base, id, "?name=contract.pdf", []byte("%PDF-1.7 contract"))
		if err == nil && code != 200 {
			err = fmt.Errorf("status %d", code)
		}
		sent <- err
	}()
	if err := kit.WaitForSender(client, hopper.Base, id); err != nil {
		hopper.Stop()
		kit.Fail("%v", err)
	}
	resp, err := client.Get(hopper.Base + "/d/" + id)
	if err != nil {
		hopper.Stop()
		kit.Fail("receiver: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err := <-sent; err != nil {
		hopper.Stop()
		kit.Fail("sender: %v", err)
	}
	fmt.Println("first transfer: delivered")
	hopper.Stop()

	hopper = kit.StartHopper(dir, "-internet", "-state-file", state)
	defer hopper.Stop()
	fmt.Println("server restarted")

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	code, err := kit.Send(ctx, client, hopper.Base, id, "?name=other.pdf", []byte("someone else's file"))
	switch {
	case err == nil && code == 409:
		fmt.Println("second upload to the old link: refused\nok")
	case err != nil:
		hopper.Stop()
		kit.Fail("second upload to the old link was not refused (no answer within 4 s)")
	default:
		hopper.Stop()
		kit.Fail("second upload to the old link was not refused (status %d)", code)
	}
}
