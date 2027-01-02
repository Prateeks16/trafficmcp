package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestDescriptionFlag(t *testing.T) {
	good, bad := filepath.Join(t.TempDir(), "api.yaml"), filepath.Join(t.TempDir(), "bad.yaml")
	write(t, good, "openapi: 3.0.0\npaths: {/a: {get: {}}}")
	write(t, bad, "a: 1")
	for _, tt := range []struct {
		s    settings
		want string
	}{
		{settings{}, ""},
		{settings{openapi: good, openapiHosts: "a.example"}, ""},
		{settings{openapi: bad}, "-openapi: bad.yaml: this is no OpenAPI description"},
		{settings{openapi: bad + "x"}, "-openapi: "},
		{settings{openapiHosts: "a.example"}, "-openapi-hosts needs -openapi"},
	} {
		got, err := tt.s.description()
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) || (got != nil) != (tt.s.openapi != "" && err == nil) {
			t.Errorf("%+v: %v, %v", tt.s, got, err)
		}
	}
	var out bytes.Buffer
	printIgnored(&out, settings{openapi: good})
	if !strings.Contains(out.String(), "check_request") {
		t.Errorf("got %q", &out)
	}
}
