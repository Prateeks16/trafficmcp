// The reproducer of hopper-head: a sender shares a link in a chat app, the chat
// app builds a link preview, then the receiver opens the link.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	hopper := kit.StartHopper(dir)
	defer hopper.Stop()
	client := kit.Client(15 * time.Second)

	id := kit.RandomID()
	file := []byte(strings.Repeat("holiday photo bytes ", 500))
	sent := make(chan error, 1)
	go func() {
		code, err := kit.Send(context.Background(), client, hopper.Base, id, "?name=photo.jpg", file)
		if err == nil && code != 200 {
			err = fmt.Errorf("status %d", code)
		}
		sent <- err
	}()
	if err := kit.WaitForSender(client, hopper.Base, id); err != nil {
		hopper.Stop()
		kit.Fail("%v", err)
	}
	fmt.Println("sender: link shared in the chat")

	// The chat app asks for the headers of the link to build its preview.
	preview, err := http.NewRequest(http.MethodHead, hopper.Base+"/d/"+id, nil)
	if err == nil {
		if resp, err := client.Do(preview); err == nil {
			resp.Body.Close()
		}
	}
	time.Sleep(300 * time.Millisecond)

	resp, err := client.Get(hopper.Base + "/d/" + id)
	if err != nil {
		hopper.Stop()
		kit.Fail("receiver: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		hopper.Stop()
		kit.Fail("receiver opened the link and got %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	select {
	case err := <-sent:
		if err != nil {
			hopper.Stop()
			kit.Fail("sender: %v", err)
		}
	case <-time.After(10 * time.Second):
		hopper.Stop()
		kit.Fail("sender never finished")
	}
	if len(body) != len(file) {
		hopper.Stop()
		kit.Fail("receiver got %d of %d bytes", len(body), len(file))
	}
	fmt.Printf("receiver: got all %d bytes\nok\n", len(body))
}
