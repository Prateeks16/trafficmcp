package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

func printCustomers(ctx context.Context, c *client, out io.Writer) error {
	res, err := c.do(ctx, request{method: http.MethodGet, path: "/customers.csv"})
	if err != nil {
		return err
	}
	if res.status != http.StatusOK {
		return fmt.Errorf("customers: %s", http.StatusText(res.status))
	}
	text, err := decodeText(res.body, res.header.Get("Content-Type"))
	if err != nil {
		return fmt.Errorf("customers: %w", err)
	}
	rows, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil {
		return fmt.Errorf("customers: %w", err)
	}
	for _, row := range rows[1:] { // the first row names the columns: id,name,city
		if len(row) >= 2 {
			fmt.Fprintln(out, row[1])
		}
	}
	return nil
}

// decodeText turns a response body into text, in the character set that its
// Content-Type names.
func decodeText(body []byte, contentType string) (string, error) {
	_, params, _ := mime.ParseMediaType(contentType)
	switch strings.ToLower(params["charset"]) {
	case "", "utf-8", "utf8", "us-ascii":
		return string(body), nil
	case "iso-8859-1", "latin1", "latin-1":
		// Each byte is the character with the same number.
		runes := make([]rune, len(body))
		for i, b := range body {
			runes[i] = rune(b)
		}
		return string(runes), nil
	default:
		return "", fmt.Errorf("unknown character set %q", params["charset"])
	}
}
