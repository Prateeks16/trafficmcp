package openapi

import (
	"cmp"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// An Exchange is what was captured.
type Exchange struct {
	Method, URL    string
	RequestHeader  http.Header
	RequestBody    Body
	Status         int // 0 leaves the response out
	ResponseHeader http.Header
	ResponseBody   Body

	// Hidden finds values that have been masked. The real ones could be right, so
	// they cause no problems. Nil means that nothing is masked.
	Hidden func(text string) bool
}

// A Body is the text of a body, without compression.
type Body struct {
	Text    string
	Size    int64
	Missing string // why Text is not all of it, such as "it was captured only in part"
}

// A Result is what the description says about an exchange.
type Result struct {
	Operation string // such as "POST /orders/{id}", or empty if there is none for it
	Problems  []Problem
	More      int      // problems that are left out
	Notes     []string // what was not checked
}

// A Problem is one thing that breaks the description.
type Problem struct {
	Half  string // "request" or "response"
	Where string // such as "body items[0].quantity" or "query limit"
	Text  string // such as "must be a whole number, but is text"
}

func (p Problem) String() string { return p.Half + " " + p.Where + ": " + p.Text }

const (
	maxProblems = 25
	maxBody     = 8 << 20 // bytes
)

// Check compares an exchange with the description. It returns nil if the
// description is not about this address.
func (s *Spec) Check(x Exchange, wanted Hosts) (result *Result) {
	defer func() {
		// Nothing that comes from a server may end sentreq.
		if recover() != nil {
			result = &Result{Notes: []string{"This could not be checked, which is a mistake in sentreq."}}
		}
	}()
	address, err := url.Parse(x.URL)
	if err != nil || address.Host == "" || x.Method == http.MethodConnect {
		return nil
	}
	found := s.match(address, strings.ToLower(x.Method), wanted)
	c := &checker{
		spec: s, exchange: x, address: address, query: parsePairs(address.RawQuery), result: &Result{},
		validator: newValidator(s, x.Hidden), seen: make(map[Problem]bool),
	}
	switch {
	case found.route == nil && (found.named || wanted.Any):
		if x.Method == http.MethodOptions {
			return nil // a browser asks before the real request
		}
		text := "is not in the description"
		if found.slashOff != "" {
			text += fmt.Sprintf(", but %s is. Only the slash at the end differs", found.slashOff)
		}
		c.add(request, "path", text)
		return c.result
	case found.route == nil:
		return nil
	}

	op := operation{route: found.route, values: found.values, method: strings.ToLower(x.Method)}
	op.place = s.in(found.route.item, op.method)
	if op.place.value == nil && op.method == "head" {
		op.place = s.in(found.route.item, "get")
	}
	if op.place.value == nil {
		if op.method == "options" {
			return nil
		}
		var known []string
		for _, method := range methods {
			if object(found.route.item.value)[method] != nil {
				known = append(known, strings.ToUpper(method))
			}
		}
		c.add(request, "method", fmt.Sprintf("is not described for %s, which has %s", found.route.template, cmp.Or(strings.Join(known, ", "), "none")))
		return c.result
	}
	c.result.Operation = strings.ToUpper(x.Method) + " " + found.route.template
	c.security(op)
	c.parameters(op)
	c.requestBody(op)
	if x.Status != 0 {
		c.response(op)
	}
	if c.masks || c.validator.masked {
		c.note("What is masked was not checked.")
	}
	if c.validator.stopped {
		c.note("It is too large to check all of it.")
	}
	if c.validator.cut {
		c.note(fmt.Sprintf("Only the first %d problems of a part were counted.", maxFindings))
	}
	if len(c.result.Problems) > maxProblems {
		c.result.More = len(c.result.Problems) - maxProblems
		c.result.Problems = c.result.Problems[:maxProblems]
	}
	return c.result
}

// An operation is a method on a path, as the description has it.
type operation struct {
	route  *route
	method string
	place  place
	values map[string]string // of the parts of the path in braces
}

// checker collects the result for one exchange.
type checker struct {
	spec      *Spec
	exchange  Exchange
	address   *url.URL
	query     []pair
	validator *validator
	result    *Result
	seen      map[Problem]bool
	masks     bool // something masked could be a problem
}

func (c *checker) add(half direction, where, text string) {
	problem := Problem{string(half), where, text}
	if !c.seen[problem] {
		c.seen[problem] = true
		c.result.Problems = append(c.result.Problems, problem)
	}
}

func (c *checker) note(text string) {
	if !slices.Contains(c.result.Notes, text) {
		c.result.Notes = append(c.result.Notes, text)
	}
}

func (c *checker) masked(text string) bool {
	return c.exchange.Hidden != nil && c.exchange.Hidden(text)
}

// validate reports what is wrong with one of the readings of a value, if none
// of them fits.
func (c *checker) validate(half direction, where string, schema any, readings ...any) {
	var first []finding
	for i, value := range readings {
		c.validator.bad = false
		result := c.validator.run(half, schema, value)
		if c.validator.bad {
			c.note(fmt.Sprintf("A part of the %s %s was not checked, because its schema in the description is not valid.", half, where))
		}
		if len(result.findings) == 0 {
			return
		}
		if i == 0 {
			first = slices.Clone(result.findings)
		}
	}
	slices.SortStableFunc(first, byPlace)
	for _, found := range first {
		c.add(half, strings.TrimSpace(where+" "+found.where()), found.text)
	}
}

// A parameter of the description.
type parameter struct {
	place    place
	in, name string
}

func (p parameter) get(name string) any { return object(p.place.value)[name] }

// list returns the parameters of the path and those of the method, which
// replace others with the same name.
func (c *checker) list(op operation) []parameter {
	var all []parameter
	for _, owner := range []place{op.route.item, op.place} {
		these := c.spec.in(owner, "parameters")
		for i := range list(these.value) {
			p := parameter{place: c.spec.in(these, strconv.Itoa(i))}
			p.in, _ = p.get("in").(string)
			p.name, _ = p.get("name").(string)
			all = slices.DeleteFunc(all, func(other parameter) bool { return other.in == p.in && other.name == p.name })
			all = append(all, p)
		}
	}
	return all
}

func (c *checker) parameters(op operation) {
	known := c.credentialsInQuery()
	open := false // some parameters have names that are not in the description
	for _, p := range c.list(op) {
		where := p.in + " " + p.name
		schema := c.spec.in(p.place, "schema")
		form := c.spec.shape(schema.value)
		var values, raw []string
		switch p.in {
		case "query":
			known = append(known, p.name)
			values, raw = valuesOf(c.query, p.name)
			if object(p.get("content")) != nil {
				break
			}
			if form.says("object") && !form.says("array", "string", "number", "integer", "boolean") || p.get("style") == "deepObject" {
				open = true // an object becomes many parameters
				continue
			}
			if form.says("array") {
				more, moreRaw := valuesOf(c.query, p.name+"[]")
				values, raw = append(values, more...), append(raw, moreRaw...)
				known = append(known, p.name+"[]")
			}
		case "querystring":
			open = true
			continue
		case "path":
			if value, ok := op.values[p.name]; ok {
				values = []string{value}
			}
		case "header":
			if slices.Contains([]string{"Accept", "Content-Type", "Authorization"}, http.CanonicalHeaderKey(p.name)) {
				continue // the description has other places for these
			}
			values = c.exchange.RequestHeader.Values(p.name)
		case "cookie":
			var all bool
			if values, all = c.cookies(p.name); !all {
				c.masks = true
				continue
			}
		default:
			continue
		}
		if len(values) == 0 {
			if p.get("required") == true {
				c.add(request, where, "is missing")
			}
			continue
		}
		c.value(request, where, p, schema.value, form, values, raw)
	}
	if open {
		return
	}
	names := make(map[string]bool)
	for _, p := range c.query {
		names[p.name] = true
	}
	for _, name := range sortedKeys(names) {
		if !slices.Contains(known, name) && !c.masked(name) {
			c.add(request, "query "+nameText(name), "is not in the description")
		}
		if len(c.result.Problems) > maxFindings {
			break
		}
	}
}

// cookies returns the values of one cookie. All is false if some of the others
// cannot be seen, so this one could be among them.
func (c *checker) cookies(name string) (values []string, all bool) {
	all = true
	for _, line := range c.exchange.RequestHeader.Values("Cookie") {
		for part := range strings.SplitSeq(line, ";") {
			key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
			if ok && key == name {
				values = append(values, strings.Trim(value, `"`))
			}
			if !ok && c.masked(part) || c.masked(key) {
				all = false
			}
		}
	}
	return values, all || len(values) > 0
}

// value checks a parameter or a header of the response. raw has the values of a
// query as they were sent.
func (c *checker) value(half direction, where string, p parameter, schema any, form shape, values, raw []string) {
	if object(p.get("content")) != nil {
		content := c.spec.in(p.place, "content")
		for name := range object(content.value) {
			if isJSON(name) {
				c.json(half, where, c.spec.in(c.spec.in(content, name), "schema").value, values[0])
			}
		}
		return
	}
	if schema == nil {
		return
	}
	if !form.says("array") {
		if form.says("object") && !form.says("string") {
			return // written in one of many ways
		}
		c.validate(half, where, schema, form.readings(values[0])...)
		return
	}
	// A mask has a comma itself.
	if slices.ContainsFunc(values, c.masked) {
		c.masks = true
		return
	}
	separator := ","
	switch p.get("style") {
	case "spaceDelimited":
		separator = " "
	case "pipeDelimited":
		separator = "|"
	case "label", "matrix":
		return
	}
	if p.in != "query" || p.get("explode") == false || separator != "," {
		values = split(values, raw, separator)
	}
	lists := []any{c.spec.listOf(form, values)}
	if form.says("string") { // either a list or a text
		lists = append(lists, values[0])
	}
	c.validate(half, where, schema, lists...)
}

// split reads a list in one value. A comma inside of an entry is sent as %2C, but
// some clients write all commas like this.
func split(values, raw []string, separator string) []string {
	var out []string
	for i, value := range values {
		if i < len(raw) && strings.Contains(raw[i], separator) {
			for part := range strings.SplitSeq(raw[i], separator) {
				if text, err := url.QueryUnescape(part); err == nil {
					part = text
				}
				out = append(out, part)
			}
			continue
		}
		if value == "" {
			continue
		}
		for part := range strings.SplitSeq(value, separator) {
			out = append(out, strings.TrimSpace(part))
		}
	}
	return out
}

// scheme returns one of the ways to log in that the description has.
func (c *checker) scheme(name string) map[string]any {
	schemes := c.spec.in(c.spec.in(place{c.spec.doc}, "components"), "securitySchemes")
	return object(c.spec.in(schemes, name).value)
}

func (c *checker) credentialsInQuery() []string {
	var names []string
	for id := range object(object(c.spec.doc["components"])["securitySchemes"]) {
		scheme := c.scheme(id)
		if name, ok := scheme["name"].(string); ok && scheme["in"] == "query" {
			names = append(names, name)
		}
	}
	return names
}

// security checks that there are credentials, and not whether they are right.
func (c *checker) security(op operation) {
	wanted, own := object(op.place.value)["security"]
	if !own {
		wanted = c.spec.doc["security"]
	}
	var ways []string
	for _, each := range list(wanted) {
		var missing []string
		for id := range object(each) {
			if text := c.credential(c.scheme(id)); text != "" {
				missing = append(missing, text)
			}
		}
		if len(missing) == 0 {
			return
		}
		slices.Sort(missing)
		if way := strings.Join(missing, " and "); !slices.Contains(ways, way) {
			ways = append(ways, way)
		}
	}
	if len(ways) > 0 {
		c.add(request, "credentials", "are missing. It needs "+strings.Join(ways, ", or "))
	}
}

// credential returns what is missing for one scheme, or nothing.
func (c *checker) credential(scheme map[string]any) string {
	header := c.exchange.RequestHeader
	name, _ := scheme["name"].(string)
	switch scheme["type"] {
	case "http":
		kind, _ := scheme["scheme"].(string)
		sent := header.Get("Authorization")
		if got, _, _ := strings.Cut(sent, " "); strings.EqualFold(got, kind) {
			return ""
		}
		if c.masked(sent) && sent[0] == '[' {
			c.masks = true // the kind is masked too
			return ""
		}
		return "the header Authorization with " + cmp.Or(map[string]string{"bearer": "Bearer", "basic": "Basic", "digest": "Digest"}[strings.ToLower(kind)], shorten(kind))
	case "oauth2", "openIdConnect":
		if header.Get("Authorization") == "" {
			return "the header Authorization with a token"
		}
	case "apiKey":
		switch scheme["in"] {
		case "header":
			if header.Get(name) == "" {
				return "the header " + name
			}
		case "query":
			if values, _ := valuesOf(c.query, name); len(values) == 0 {
				return "the query parameter " + name
			}
		case "cookie":
			if values, all := c.cookies(name); len(values) == 0 && all {
				return "the cookie " + name
			}
		}
	}
	return ""
}

func (c *checker) requestBody(op operation) {
	body := c.exchange.RequestBody
	described := c.spec.in(op.place, "requestBody")
	switch {
	case described.value == nil && body.Size > 0:
		c.add(request, "body", "is not in the description, which has none for this method")
	case described.value == nil:
	case body.Size == 0:
		if object(described.value)["required"] == true {
			c.add(request, "body", "is missing")
		}
	default:
		c.body(request, c.spec.in(described, "content"), c.exchange.RequestHeader, body)
	}
}

func (c *checker) response(op operation) {
	status := strconv.Itoa(c.exchange.Status)
	responses := c.spec.in(op.place, "responses")
	var described place
	for _, name := range []string{status, status[:1] + "XX", status[:1] + "xx", "default"} {
		if described = c.spec.in(responses, name); described.value != nil {
			break
		}
	}
	if described.value == nil {
		if len(object(responses.value)) == 0 {
			return
		}
		// Few descriptions say that a server can fail, or that nothing has changed.
		if c.exchange.Status < 500 && c.exchange.Status != http.StatusNotModified && c.exchange.Status >= 200 {
			c.add(response, "status "+status, "is not in the description")
		}
		return
	}
	headers := c.spec.in(described, "headers")
	var names []string
	for name := range object(headers.value) {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if strings.EqualFold(name, "Content-Type") {
			continue
		}
		p := parameter{place: c.spec.in(headers, name), in: "header", name: name}
		values := c.exchange.ResponseHeader.Values(name)
		if len(values) > 0 {
			schema := c.spec.in(p.place, "schema").value
			c.value(response, "header "+name, p, schema, c.spec.shape(schema), values, nil)
		} else if p.get("required") == true {
			c.add(response, "header "+name, "is missing")
		}
	}
	content := c.spec.in(described, "content")
	switch {
	case c.exchange.Method == http.MethodHead || c.exchange.Status == http.StatusNoContent || c.exchange.Status == http.StatusNotModified:
	case c.exchange.ResponseBody.Size > 0:
		if len(object(content.value)) > 0 {
			c.body(response, content, c.exchange.ResponseHeader, c.exchange.ResponseBody)
		}
	case slices.ContainsFunc(contentTypes(content), isJSON):
		c.add(response, "body", "is missing")
	}
}

func contentTypes(content place) []string {
	var names []string
	for name := range object(content.value) {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (c *checker) body(half direction, content place, header http.Header, body Body) {
	known := contentTypes(content)
	if len(known) == 0 {
		return
	}
	sent, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	name, ok := bestType(known, sent)
	if !ok {
		is := "is missing"
		if sent != "" {
			is = "is not one that the description has"
		}
		c.add(half, "header Content-Type", fmt.Sprintf("%s. It has %s", is, strings.Join(cut(known, 5), ", ")))
		// A client that forgets the type usually means the only one that there is.
		if len(known) != 1 || !isJSON(known[0]) || sent != "" {
			return
		}
		name, sent = known[0], known[0]
	}
	media := c.spec.in(content, name)
	schema := c.spec.in(media, "schema").value
	if schema == nil {
		return
	}
	checkable := isJSON(sent) || sent == "application/x-www-form-urlencoded"
	switch {
	case body.Missing != "":
		c.note(fmt.Sprintf("The body of the %s was not checked, because %s.", half, body.Missing))
	case len(body.Text) > maxBody:
		c.note(fmt.Sprintf("The body of the %s was not checked, because it is larger than %d MB.", half, maxBody>>20))
	case !checkable:
		c.note(fmt.Sprintf("The body of the %s was not checked, as only JSON and simple forms can be.", half))
	case isJSON(sent):
		c.json(half, "body", schema, body.Text)
	default:
		c.validate(half, "body", schema, c.spec.formValue(body.Text, schema))
	}
}

func (c *checker) json(half direction, where string, schema any, text string) {
	value, err := decodeJSON([]byte(text))
	switch {
	case err != nil && c.masked(text):
		c.masks = true
	case err != nil:
		c.add(half, where, "is not valid JSON")
	case schema != nil:
		c.validate(half, where, schema, value)
	}
}

func isJSON(mediaType string) bool {
	mediaType, _, _ = strings.Cut(mediaType, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	return mediaType == "application/json" || mediaType == "text/json" || strings.HasSuffix(mediaType, "+json")
}

// bestType finds the entry for a media type: itself, then "text/*", then "*/*".
func bestType(known []string, sent string) (string, bool) {
	main, _, _ := strings.Cut(sent, "/")
	for _, wanted := range []string{sent, main + "/*", "*/*"} {
		for _, name := range known {
			plain, _, _ := strings.Cut(name, ";")
			if sent != "" && strings.EqualFold(strings.TrimSpace(plain), wanted) {
				return name, true
			}
		}
	}
	return "", false
}
