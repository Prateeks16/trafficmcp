package mcp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
)

const (
	defaultWaitSeconds = 30
	maxWaitSeconds     = 120
)

type waitArgs struct {
	Filter string `json:"filter,omitempty" jsonschema:"what to wait for, for example: method:POST host:example.com"`
	// Since is a pointer to tell "not given" (nil) from 0.
	Since          *uint64 `json:"since,omitempty" jsonschema:"also accept requests captured after this ID; by default only those that finish after this call"`
	TimeoutSeconds int     `json:"timeout_seconds,omitempty" jsonschema:"how long to wait; 30 by default, at most 120"`
}

func (t *tools) waitForRequest(ctx context.Context, args waitArgs) (string, error) {
	f, err := filter.Parse(args.Filter)
	if err != nil {
		return "", err
	}
	cursor := t.source.LastID()
	if args.Since != nil {
		cursor = t.checkCursor(*args.Since)
	}
	seconds := args.TimeoutSeconds
	if seconds <= 0 {
		seconds = defaultWaitSeconds
	}
	seconds = min(seconds, maxWaitSeconds)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()

	for {
		last := t.source.LastID()
		for _, session := range t.source.Since(cursor) {
			cursor = session.ID
			if s, ok := t.match(f, session); ok {
				return t.detail(s) + fmt.Sprintf("To wait for the one after it, pass since=%d.\n", s.ID), nil
			}
		}
		cursor = max(last, cursor)
		err := t.source.Wait(ctx, cursor)
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Sprintf("Timed out: no matching request finished within %d seconds. To go on from here, pass since=%d.\n", seconds, cursor), nil
		}
		if err != nil {
			return "", err // the agent has cancelled the call
		}
	}
}
