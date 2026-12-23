// The reproducer of hopper-filename: a sender and a receiver, like two browsers.
package main

import (
	"context"
	"fmt"
	"io"
	"mime"
	"time"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	hopper := kit.StartHopper(dir)
	defer hopper.Stop()
	client := kit.Client(15 * time.Second)

	id := kit.RandomID()
	file := []byte("region,total\nnorth,120\nsouth,98\n")
	sent := make(chan error, 1)
	go func() {
		code, err := kit.Send(context.Background(), client, hopper.Base, id, "?name=quarterly-report.csv", file)
		if err == nil && code != 200 {
			err = fmt.Errorf("status %d", code)
		}
		sent <- err
	}()
	if err := kit.WaitForSender(client, hopper.Base, id); err != nil {
		hopper.Stop()
		kit.Fail("%v", err)
	}
	fmt.Println("sender: uploading quarterly-report.csv")

	resp, err := client.Get(hopper.Base + "/d/" + id)
	if err != nil {
		hopper.Stop()
		kit.Fail("receiver: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err := <-sent; err != nil {
		hopper.Stop()
		kit.Fail("sender: %v", err)
	}
	name := "(none)"
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		name = params["filename"]
	}
	fmt.Printf("receiver: saved %d bytes as %q\n", len(body), name)
	if string(body) != string(file) {
		hopper.Stop()
		kit.Fail("the file changed on the way")
	}
	if name != "quarterly-report.csv" {
		hopper.Stop()
		kit.Fail("the receiver's browser saved the file under the wrong name")
	}
	fmt.Println("ok")
}
