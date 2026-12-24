package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/filter"
)

const defaultListLimit = 50

// changesPerCall keeps the answer small when an agent starts from cursor 0.
const changesPerCall = 100

type listArgs struct {
	Filter string `json:"filter,omitempty" jsonschema:"for example: host:example.com status:>=400"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of lines, 50 by default"`
	Before uint64 `json:"before,omitempty" jsonschema:"list only requests with a lower ID than this, to see older ones"`
}

func (t *tools) listRequests(ctx context.Context, args listArgs) (string, error) {
	f, err := filter.Parse(args.Filter)
	if err != nil {
		return "", err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}

	var out strings.Builder
	shown, oldest := 0, uint64(0)
	sessions := t.source.Since(0)
	for i := len(sessions) - 1; i >= 0; i-- { // newest first
		// The secrets of each request are searched once, which can take a while.
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if args.Before != 0 && sessions[i].ID >= args.Before {
			continue
		}
		s, ok := t.match(f, sessions[i])
		if !ok {
			continue
		}
		if shown == limit {
			fmt.Fprintf(&out, "There are older ones: call list_requests again with before=%d.\n", oldest)
			return out.String(), nil
		}
		fmt.Fprintln(&out, t.line(s))
		shown, oldest = shown+1, s.ID
	}
	if shown == 0 {
		return t.nothingFound(len(sessions)), nil
	}
	out.WriteString("There are no older ones.\n")
	return out.String(), nil
}

// nothingFound explains an empty list. An agent that has not set up its program
// for the proxy yet needs to hear that, and not just "no results".
func (t *tools) nothingFound(captured int) string {
	if captured == 0 {
		return "Nothing has been captured yet. " + t.setup + "\n"
	}
	return fmt.Sprintf("None of the %d captured requests match.\n", captured)
}

type changesArgs struct {
	Cursor uint64 `json:"cursor,omitempty" jsonschema:"the number after \"next\" in the previous answer, or 0 for everything"`
	Filter string `json:"filter,omitempty" jsonschema:"for example: method:POST -host:google.com"`
}

func (t *tools) changesSince(ctx context.Context, args changesArgs) (string, error) {
	f, err := filter.Parse(args.Filter)
	if err != nil {
		return "", err
	}

	var out strings.Builder
	next := t.checkCursor(args.Cursor)
	shown := 0
	for _, session := range t.source.Since(next) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if shown == changesPerCall {
			out.WriteString("There are more: call changes_since again with this cursor.\n")
			break
		}
		// Move on even if it does not match. The next call should not look at
		// this session again.
		next = session.ID
		if s, ok := t.match(f, session); ok {
			fmt.Fprintln(&out, t.line(s))
			shown++
		}
	}
	if shown == 0 {
		out.WriteString("Nothing new.\n")
	}
	fmt.Fprintln(&out, "next", next)
	return out.String(), nil
}

// checkCursor returns the cursor to use. IDs start again at 1 when the proxy
// restarts, so a cursor that is ahead of the store is from an earlier run, and
// everything is new to the agent.
func (t *tools) checkCursor(cursor uint64) uint64 {
	if cursor > t.source.LastID() {
		return 0
	}
	return cursor
}
