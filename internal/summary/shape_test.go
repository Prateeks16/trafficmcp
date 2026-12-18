package summary

import (
	"fmt"
	"strings"
	"testing"
)

// object returns JSON like {"0.1.0":value,"0.1.1":value}, with n keys.
func object(n int, value string) string {
	var fields []string
	for i := range n {
		fields = append(fields, fmt.Sprintf(`"0.1.%d":%s`, i, value))
	}
	return "{" + strings.Join(fields, ",") + "}"
}

// names returns JSON like {"field0":"x","field1":"x"}, with n keys.
func names(n int) string {
	var fields []string
	for i := range n {
		fields = append(fields, fmt.Sprintf(`"field%d":"x"`, i))
	}
	return "{" + strings.Join(fields, ",") + "}"
}

func TestShapeOfManyFields(t *testing.T) {
	if got, _ := Shape(names(30)); !strings.Contains(got, `"field29": string`) {
		t.Errorf("30 fields: %s", got)
	}
	if got, _ := Shape(names(31)); got != `{<31 keys like "field0">: string}` {
		t.Errorf("31 fields: %s", got)
	}
}

func TestAllData(t *testing.T) {
	tests := []struct {
		name string
		keys []string
		want bool
	}{
		{"numbers", []string{"1", "285858315", "-4", "2.5"}, true},
		{"versions", []string{"0.1.0", "v2.3", "1.0.0-beta.2", "3.0.0+build5"}, true},
		{"UUIDs", []string{"6F9619FF-8B86-D011-B42D-00C04FC964FF"}, true},
		{"hashes", []string{"3c420f0bf387518a", "da39a3ee5e6b4b0d3255bfef95601890afd80709"}, true},
		{"other IDs", []string{"-NxPq3T7fLmWz0aBcDeF", "cus_9s6XKzkNRiz8i3", "dGhpcyBpcyAxIHRlc3Q="}, true},
		{"dates and times", []string{"2026-12-19", "2026-12", "2026-12-19T10:20:30Z", "2026-12-19 10:20", "09:30"}, true},
		{"emails and hosts", []string{"ada@example.com", "api.example.com", "localhost:3000", "example.com:443"}, true},
		{"mixed data", []string{"1", "0.1.0", "2026-12-19"}, true},
		{"one name", []string{"0.1.0", "created", "0.1.1"}, false},
		{"names", []string{"id"}, false},
		{"names with digits", []string{"address2"}, false},
		{"long names", []string{"preferredContactMethod"}, false},
		{"name of hex letters", []string{"facade"}, false},
	}
	for _, tt := range tests {
		if got := allData(tt.keys); got != tt.want {
			t.Errorf("%s: allData = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// An object of objects without a common field is a record, and no list.
func TestShapeOfDifferentObjects(t *testing.T) {
	var fields []string
	for i := range 9 {
		fields = append(fields, fmt.Sprintf(`"part%d":{"field%d":1}`, i, i))
	}
	got, ok := Shape("{" + strings.Join(fields, ",") + "}")
	if !ok || !strings.Contains(got, `"part8": {"field8": number}`) {
		t.Errorf("Shape = %s, %v", got, ok)
	}
}

func TestShape(t *testing.T) {
	users := strings.Repeat(`,{"id":2}`, 119)
	tests := []struct {
		name, text, want string
		wantOK           bool
	}{
		{
			"keeps the order of the text",
			`{"users":[{"id":1,"email":"a@b.example","tags":["x","y"]}` + users + `],"next":"abc"}`,
			`{"users": [{"id": number, "email": string, "tags": [string]}] (120 items), "next": string}`, true,
		},
		{"array at the top", `[1, 2, 3]`, `[number] (3 items)`, true},
		{"one item", `[{"a":null}]`, `[{"a": null}] (1 item)`, true},
		{"empty ones", `{"a":[],"b":{}}`, `{"a": [], "b": {}}`, true},
		{"single value", ` true `, `boolean`, true},
		{"key with quotes", `{"a\"b":1}`, `{"a\"b": number}`, true},
		{
			"object that is a list",
			`{"versions":` + object(9, `{"name":"a","tags":[1,2]}`) + `,"n":1}`,
			`{"versions": {<9 keys like "0.1.0">: {"name": string, "tags": [number]}}, "n": number}`, true,
		},
		{
			"optional fields",
			`{"0.0.9":{"name":"a","main":"b"},` + object(8, `{"name":"a","main":"b","bugs":{},"gitHead":"c","files":[]}`)[1:],
			`{<9 keys like "0.0.9">: {"name": string, "main": string}}`, true,
		},
		{
			"record with many fields of one kind",
			`{"id":"","name":"","email":"","phone":"","street":"","city":"","zip":"","country":"","company":"","title":"","locale":"","timezone":""}`,
			`{"id": string, "name": string, "email": string, "phone": string, "street": string, "city": string, "zip": string, "country": string, "company": string, "title": string, "locale": string, "timezone": string}`, true,
		},
		{"list of plain values", object(24, `"x"`), `{<24 keys like "0.1.0">: string}`, true},
		{
			"few keys", object(8, `1`),
			`{"0.1.0": number, "0.1.1": number, "0.1.2": number, "0.1.3": number, "0.1.4": number, "0.1.5": number, "0.1.6": number, "0.1.7": number}`, true,
		},
		{
			"one value of another kind", object(8, `1`)[:len(object(8, `1`))-1] + `,"last":[1]}`,
			`{"0.1.0": number, "0.1.1": number, "0.1.2": number, "0.1.3": number, "0.1.4": number, "0.1.5": number, "0.1.6": number, "0.1.7": number, "last": [number] (1 item)}`, true,
		},
		{"too many levels", strings.Repeat("[", 20_000) + strings.Repeat("]", 20_000), ``, false},
		{"cut off", `{"a":[1,2`, ``, false},
		{"JSON lines", "{\"a\":1}\n{\"a\":2}", ``, false},
		{"not JSON", `<html>`, ``, false},
		{"empty", ``, ``, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Shape(tt.text)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Shape = %s, %v\nwant    %s, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestShapeIsCapped(t *testing.T) {
	var fields []string
	for i := range 1000 {
		// Different kinds of values, or it would become one short entry.
		fields = append(fields, fmt.Sprintf(`"number%d":1,"text%d":""`, i, i))
	}
	got, ok := Shape("{" + strings.Join(fields, ",") + "}")
	if !ok || len(got) != maxShape || !strings.HasSuffix(got, "...") {
		t.Errorf("got %d characters, %v; want %d that end in ...", len(got), ok, maxShape)
	}
}
