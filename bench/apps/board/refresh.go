package main

import (
	"context"
	"sync"
)

// refreshAll runs fetch for every widget, at most workers at a time, and
// returns one error (or nil) per widget, in order.
func refreshAll(ctx context.Context, widgets []string, workers int, fetch func(context.Context, string) error) []error {
	errs := make([]error, len(widgets))
	free := make(chan struct{}, workers) // one slot per worker
	var wg sync.WaitGroup
	for i, widget := range widgets {
		free <- struct{}{} // wait for a free slot
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-free }()
			errs[i] = fetch(ctx, widget)
		}()
	}
	wg.Wait()
	return errs
}
