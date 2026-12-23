// Board is a small status board. It signs in to the team's API, then refreshes
// every widget on the board, a few at a time.
//
//	BOARD_API=http://127.0.0.1:4000 board
//
// Settings come from the environment:
//
//	BOARD_API       where the API is (required)
//	BOARD_USER      who signs in (default "demo")
//	BOARD_WORKERS   widgets refreshed at once (default 4)
//	HTTP_PROXY      send every request through this proxy, for debugging
package main

import (
	"context"
	"fmt"
	"os"
	"time"
)

func main() {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "board:", err)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "board:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config) error {
	api := newClient(cfg.API)
	if err := api.Login(ctx, cfg.User); err != nil {
		return err
	}
	user, err := api.Me(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("signed in as %s\n", user)

	widgets := boardWidgets()
	errs := refreshAll(ctx, widgets, cfg.Workers, api.Widget)
	failed := 0
	for i, err := range errs {
		if err != nil {
			failed++
			if failed <= 3 {
				fmt.Printf("widget %d: %v\n", i+1, err)
			}
		}
	}
	fmt.Printf("%d widgets: %d ok, %d failed\n", len(widgets), len(widgets)-failed, failed)
	if failed > 0 {
		return fmt.Errorf("%d widgets failed to refresh", failed)
	}
	return nil
}

// boardWidgets lists what the board shows. Each widget is one API call that
// takes a moment, and the API serves at most 10 calls at once per client.
func boardWidgets() []string {
	widgets := make([]string, 40)
	for i := range widgets {
		widgets[i] = "/capacity?max=10&ms=60"
	}
	return widgets
}
