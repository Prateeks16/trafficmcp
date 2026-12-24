package main

import (
	"context"
	"encoding/base64"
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

	"github.com/Prateeks16/trafficmcp/internal/archive"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
)

// sazPasswordVariable has the password for a SAZ to import. It is no flag, because other
// users of the computer may see the command line.
const sazPasswordVariable = "TRAFFICMCP_SAZ_PASSWORD"

// archiveCommand is "trafficmcp har" and "trafficmcp saz". The name of a file can
// also ask for the other format, so "trafficmcp har import traffic.saz" works.
func archiveCommand(ctx context.Context, format archive.Format, args []string) error {
	name := strings.ToLower(format.Name)
	if len(args) == 0 {
		return fmt.Errorf("use trafficmcp %[1]s export or trafficmcp %[1]s import", name)
	}
	switch args[0] {
	case "export":
		return exportArchive(ctx, format, args[1:])
	case "import":
		return importArchive(ctx, format, args[1:])
	default:
		return fmt.Errorf("unknown %s command %q", format.Name, args[0])
	}
}

func exportArchive(ctx context.Context, format archive.Format, args []string) error {
	flags := flag.NewFlagSet(strings.ToLower(format.Name)+" export", flag.ExitOnError)
	path := flags.String("o", "", "write the "+format.Name+" to this `file` (default stdout)")
	api := flags.String("api", defaultAPI, "`address` of the API")
	unmask := flags.Bool("unmask", false, "export raw values, including secrets")
	flags.Parse(args)
	format = archive.ForFile(*path, format)
	f := strings.Join(flags.Args(), " ")
	query := url.Values{"filter": {f}}
	if *unmask {
		query.Set("unmask", "1")
		fmt.Fprintf(os.Stderr, "%s export is unmasked and may include secrets.\n", format.Name)
	} else {
		fmt.Fprintf(os.Stderr, "%s export masks secrets using the running proxy's settings.\n", format.Name)
	}
	response, err := requestArchive(ctx, *api, http.MethodGet, format, query, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if *path == "" {
		_, err := io.Copy(os.Stdout, response.Body)
		return err
	}
	return saveArchive(*path, func(file io.Writer) error {
		_, err := io.Copy(file, response.Body)
		return err
	})
}

// saveArchive writes to another file first and renames it at the end, so that a
// problem halfway never leaves half a file behind. If only the new name does not
// work, such as on Windows while another program has that file open, the new one
// stays where it is, and the error says where.
func saveArchive(path string, write func(io.Writer) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".trafficmcp-*"+filepath.Ext(path))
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

func importArchive(ctx context.Context, format archive.Format, args []string) error {
	flags := flag.NewFlagSet(strings.ToLower(format.Name)+" import", flag.ExitOnError)
	api := flags.String("api", defaultAPI, "`address` of the API")
	flags.Parse(args)
	if flags.NArg() != 1 {
		return fmt.Errorf("use trafficmcp %s import [-api address] file", strings.ToLower(format.Name))
	}
	file, err := os.Open(flags.Arg(0))
	if err != nil {
		return err
	}
	defer file.Close()
	response, err := requestArchive(ctx, *api, http.MethodPost, archive.ForFile(flags.Arg(0), format), nil, file)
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

func requestArchive(ctx context.Context, address, method string, format archive.Format, query url.Values, in io.Reader) (*http.Response, error) {
	if !loopback.IsLoopback(address) {
		return nil, errors.New("-api must be localhost or a loopback address")
	}
	endpoint := url.URL{Scheme: "http", Host: address, Path: format.Path(), RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), in)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", format.MediaType)
		if password := os.Getenv(sazPasswordVariable); password != "" {
			req.Header.Set(archive.PasswordHeader, base64.StdEncoding.EncodeToString([]byte(password)))
		}
	}
	transport := &http.Transport{ResponseHeaderTimeout: 2 * time.Minute, DisableKeepAlives: true}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the API at %s. Run trafficmcp start first: %w", address, err)
	}
	wanted := archive.HAR.MediaType // of the result of an import too
	if method == http.MethodGet {
		wanted = format.MediaType
	}
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), wanted) {
		defer res.Body.Close()
		message, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return nil, fmt.Errorf("the API answered %s: %s", res.Status, strings.TrimSpace(string(message)))
	}
	return res, nil
}
