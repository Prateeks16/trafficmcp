package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
)

func harCommand(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("use trafficmcp har export or trafficmcp har import")
	}
	switch args[0] {
	case "export":
		return exportHAR(ctx, args[1:])
	case "import":
		return importHAR(ctx, args[1:])
	default:
		return fmt.Errorf("unknown HAR command %q", args[0])
	}
}

func exportHAR(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("har export", flag.ExitOnError)
	path := flags.String("o", "", "write the HAR to this `file` (default stdout)")
	api := flags.String("api", defaultAPI, "`address` of the API")
	unmask := flags.Bool("unmask", false, "export raw values, including secrets")
	flags.Parse(args)
	f := strings.Join(flags.Args(), " ")
	query := url.Values{"filter": {f}}
	if *unmask {
		query.Set("unmask", "1")
		fmt.Fprintln(os.Stderr, "HAR export is unmasked and may include secrets.")
	} else {
		fmt.Fprintln(os.Stderr, "HAR export masks secrets using the running proxy's settings.")
	}
	response, err := requestHAR(ctx, *api, http.MethodGet, query, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if *path == "" {
		_, err := io.Copy(os.Stdout, response.Body)
		return err
	}
	return saveHAR(*path, func(file io.Writer) error {
		_, err := io.Copy(file, response.Body)
		return err
	})
}

// saveHAR writes to another file first and renames it at the end, so that a
// problem halfway never leaves half a HAR behind. If only the new name does not
// work, such as on Windows while another program has that file open, the HAR
// stays where it is, and the error says where.
func saveHAR(path string, write func(io.Writer) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".trafficmcp-*.har")
	if err != nil {
		return err
	}
	if err := errors.Join(write(file), file.Close()); err != nil {
		os.Remove(file.Name())
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("%w; the requests are in %s instead", err, file.Name())
	}
	return nil
}

func importHAR(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("har import", flag.ExitOnError)
	api := flags.String("api", defaultAPI, "`address` of the API")
	flags.Parse(args)
	if flags.NArg() != 1 {
		return errors.New("use trafficmcp har import [-api address] file")
	}
	file, err := os.Open(flags.Arg(0))
	if err != nil {
		return err
	}
	defer file.Close()
	response, err := requestHAR(ctx, *api, http.MethodPost, nil, file)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var result har.ImportResult
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return err
	}
	fmt.Println(result)
	return nil
}

func requestHAR(ctx context.Context, address, method string, query url.Values, in io.Reader) (*http.Response, error) {
	if !loopback.IsLoopback(address) {
		return nil, errors.New("-api must be localhost or a loopback address")
	}
	endpoint := url.URL{Scheme: "http", Host: address, Path: "/api/har", RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), in)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := &http.Transport{ResponseHeaderTimeout: 2 * time.Minute, DisableKeepAlives: true}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the HAR API at %s. Run trafficmcp start first: %w", address, err)
	}
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		defer res.Body.Close()
		message, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return nil, fmt.Errorf("the HAR API answered %s: %s", res.Status, strings.TrimSpace(string(message)))
	}
	return res, nil
}
