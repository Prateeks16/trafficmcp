package mcp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Prateeks16/sentreq/internal/body"
	"github.com/Prateeks16/sentreq/internal/openapi"
	"github.com/Prateeks16/sentreq/internal/store"
)

type checkArgs struct {
	ID   uint64 `json:"id" jsonschema:"the number at the start of a line in a list"`
	File string `json:"file,omitempty" jsonschema:"the absolute path of the OpenAPI description, in YAML or JSON; without it, the one that the user chose with the -openapi flag"`
}

// checkRequest compares a request with a description that the agent or the user
// has chosen.
func (t *tools) checkRequest(_ context.Context, args checkArgs) (string, error) {
	s, err := t.find(args.ID)
	if err != nil {
		return "", err
	}
	describe := t.describe
	if args.File != "" {
		if err := localFile(args.File); err != nil {
			return "", err
		}
		// The agent says that this request belongs to it, so the host does not matter.
		describe = &openapi.Description{Files: &t.files, Path: args.File, Hosts: openapi.Hosts{Any: true}}
	}
	if describe == nil {
		return "", errors.New("pass the absolute path of the OpenAPI description as file, as the user has chosen none with the -openapi flag")
	}
	result, err := describe.Check(t.exchange(s))
	switch {
	case err != nil:
		return "", err
	case result == nil && args.File == "":
		return fmt.Sprintf("The description %s is not for the address of request %d. If it is, pass the path of the file.\n", describe.Name(), s.ID), nil
	case result == nil:
		return fmt.Sprintf("Request %d is not one that a description is about.\n", s.ID), nil
	}
	return fmt.Sprintf("Request %d: %s\n%s", s.ID, outcome(s), captured(strings.Join(t.checkLines(s, describe, result), "\n"))), nil
}

// localFile keeps an agent from making this machine contact another one, which
// a path such as \\server\share does.
func localFile(path string) error {
	// On Windows, there are many more ways to write this, such as \??\UNC\. So only
	// a path that starts with a drive is fine there.
	volume := filepath.VolumeName(path)
	onDrive := len(volume) == 2 && volume[1] == ':'
	if strings.HasPrefix(path, "//") || strings.HasPrefix(path, `\`) || runtime.GOOS == "windows" && filepath.IsAbs(path) && !onDrive {
		return errors.New("file must be on a drive of this machine")
	}
	if !filepath.IsAbs(path) {
		return errors.New("file must be an absolute path, because sentreq runs in another folder")
	}
	return nil
}

// describeProblems adds what the description of the user says to a request.
func (t *tools) describeProblems(s store.Session) []string {
	if t.describe == nil || s.TunnelReason != "" {
		return nil
	}
	result, err := t.describe.Check(t.exchange(s))
	if err != nil {
		return []string{"", "The API description could not be read: " + err.Error()}
	}
	if result == nil {
		return nil
	}
	return append([]string{""}, t.checkLines(s, t.describe, result)...)
}

// exchange has only what the agent may see. The agent can write a description,
// and could otherwise find out a secret by asking which patterns fit it.
func (t *tools) exchange(s store.Session) openapi.Exchange {
	x := openapi.ExchangeOf(s, func(request bool) (body.Body, bool) {
		part := partResponse
		if request {
			part = partRequest
		}
		view := t.readBody(s, part)
		return view.Body, view.missing == ""
	})
	mask := t.mask(s)
	x.RequestHeader, x.ResponseHeader = x.RequestHeader.Clone(), x.ResponseHeader.Clone()
	for name, values := range x.RequestHeader {
		for i := range values {
			values[i] = mask.Header(name, values[i])
		}
	}
	for name, values := range x.ResponseHeader {
		for i := range values {
			values[i] = mask.Header(name, values[i])
		}
	}
	x.Hidden = hasMask
	return x
}

func (t *tools) checkLines(s store.Session, describe *openapi.Description, result *openapi.Result) []string {
	title := "the API description " + describe.Name()
	if result.Operation != "" {
		title += " (" + result.Operation + ")"
	}
	lines := []string{"Breaks " + title + ":"}
	if len(result.Problems) == 0 {
		lines[0] = "Fits " + title + "."
	}
	for _, problem := range result.Problems {
		lines = append(lines, "- "+problem.String())
	}
	if result.More > 0 {
		lines = append(lines, fmt.Sprintf("- and %d more", result.More))
	}
	lines = append(lines, result.Notes...)
	return strings.Split(t.mask(s).Text(strings.Join(lines, "\n")), "\n")
}
