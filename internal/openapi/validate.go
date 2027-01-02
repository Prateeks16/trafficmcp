package openapi

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A direction is which half of an exchange a schema is for. A field can be
// only for one of them, such as an ID that the server makes up.
type direction string

const (
	request  direction = "request"
	response direction = "response"
)

const (
	maxFindings = 100       // for one value
	maxSteps    = 1_000_000 // for one exchange
	maxTime     = 3 * time.Second
)

// A validator compares values with schemas. Both can come from somebody who
// means harm, so it stops after a number of steps.
//
// Where it cannot tell, it says so, and the caller does not report a problem:
// for an expression that Go cannot read, a masked value, or a schema that goes
// in circles.
type validator struct {
	spec   *Spec
	half   direction
	hidden func(string) bool // see Exchange

	steps   int
	ends    time.Time
	stopped bool // out of steps or time
	bad     bool // a schema is not valid
	masked  bool // a masked value does not fit
	cut     bool // there are more findings

	known  map[memoKey]verdict
	active map[activeKey]bool
	refs   map[string]any
}

// A verdict has no findings if the value fits, or if that is not certain.
type verdict struct {
	findings []finding
	unsure   bool
}

func (v verdict) fits() bool { return len(v.findings) == 0 && !v.unsure }

// memoKey stands for a schema and an object or a list, by their addresses.
type memoKey struct {
	schema, value uintptr
	length        int
}

// activeKey is a schema that is being compared with the value at this depth.
type activeKey struct {
	schema uintptr
	depth  int
}

// A path is the way to a value inside of another one.
type path struct {
	up    *path
	name  string
	index int // of an entry in a list, or -1
	depth int
}

func (p *path) down(name string, index int) *path {
	next := &path{up: p, name: name, index: index, depth: 1}
	if p != nil {
		next.depth = p.depth + 1
	}
	return next
}

func (p *path) level() int {
	if p == nil {
		return 0
	}
	return p.depth
}

// A scope is all schemas that describe the same value together.
type scope struct {
	schema map[string]any
	up     *scope
	other  map[string]bool // the fields that belong to the other half
}

func newValidator(spec *Spec, hidden func(string) bool) *validator {
	return &validator{spec: spec, hidden: hidden, steps: maxSteps, ends: time.Now().Add(maxTime), refs: make(map[string]any)}
}

// run compares one value with one schema.
func (v *validator) run(half direction, schema, value any) verdict {
	v.half = half
	// The addresses of an older value can have been used again.
	v.known, v.active = make(map[memoKey]verdict), make(map[activeKey]bool)
	return v.check(schema, value, nil, nil)
}

func (v *validator) step(n int) bool {
	before := v.steps
	v.steps -= n
	if v.steps < 0 || before>>10 != v.steps>>10 && time.Now().After(v.ends) {
		v.stopped = true
	}
	return !v.stopped
}

func (v *validator) ref(ref string) any {
	value, ok := v.refs[ref]
	if !ok {
		value = v.spec.find(ref).value
		v.refs[ref] = value
	}
	return value
}

// add joins what two schemas say about a value.
func (v *validator) add(all *verdict, more verdict) {
	all.unsure = all.unsure || more.unsure
	if len(all.findings) == 0 {
		all.findings = slices.Clip(more.findings) // no copy, as objects can be nested deeply
		return
	}
	if room := maxFindings - len(all.findings); len(more.findings) > room {
		more.findings, v.cut = more.findings[:max(room, 0)], true
	}
	all.findings = append(all.findings, more.findings...)
}

func (v *validator) check(schema, value any, at *path, in *scope) verdict {
	if !v.step(1) {
		return verdict{unsure: true}
	}
	switch known := schema.(type) {
	case bool:
		if known {
			return verdict{}
		}
		return verdict{findings: []finding{{at: at, text: "is not allowed"}}}
	case map[string]any:
		if _, ok := value.(unclear); ok {
			return verdict{unsure: true}
		}
		if text, ok := value.(string); ok && v.hidden != nil && v.hidden(text) {
			if len(v.compare(known, value, at, in).findings) > 0 {
				v.masked = true
			}
			return verdict{unsure: true}
		}
		key, keep := memoKey{}, false
		if in == nil {
			key, keep = remember(known, value)
		}
		if keep {
			if old, ok := v.known[key]; ok {
				return old
			}
		}
		result := v.compare(known, value, at, in)
		if keep {
			v.known[key] = result
		}
		return result
	}
	v.bad = true
	return verdict{unsure: true}
}

func remember(schema map[string]any, value any) (memoKey, bool) {
	switch value := value.(type) {
	case map[string]any:
		return memoKey{address(schema), address(value), -1}, true
	case []any:
		return memoKey{address(schema), address(value), len(value)}, len(value) > 0
	}
	return memoKey{}, false
}

func address(value any) uintptr { return reflect.ValueOf(value).Pointer() }

// compare looks at each rule of a schema. A problem with the type hides all
// others, which would follow from it.
func (v *validator) compare(schema map[string]any, value any, at *path, in *scope) verdict {
	// Version 3.1 has no such word any more, but files still have it.
	if value == nil && schema["nullable"] == true {
		return verdict{}
	}
	here := activeKey{address(schema), at.level()}
	if v.active[here] {
		return verdict{unsure: true} // it contains itself
	}
	v.active[here] = true
	defer delete(v.active, here)
	if in == nil {
		in = &scope{schema: schema}
	}

	var all verdict
	one := func(format string, args ...any) {
		v.add(&all, verdict{findings: []finding{{at: at, text: fmt.Sprintf(format, args...)}}})
	}
	if ref, ok := schema["$ref"].(string); ok {
		target := v.ref(ref)
		if target == nil {
			v.bad = true
			return verdict{unsure: true}
		}
		all = v.check(target, value, at, in)
		if v.spec.old {
			return all // version 3.0 ignores everything beside it
		}
	}
	if schema["$dynamicRef"] != nil || schema["unevaluatedProperties"] != nil || schema["unevaluatedItems"] != nil {
		all.unsure = true
	}

	if wrong, unsure := v.wrongType(schema["type"], value); wrong != nil {
		found := typeFinding(at, wrong, value)
		return verdict{findings: []finding{found}}
	} else if unsure {
		all.unsure = true
	}
	if values, ok := schema["enum"].([]any); ok && !v.among(values, value) && !v.stopped {
		return verdict{findings: []finding{{at: at, text: "must be " + choices(values), fixed: true}}}
	}
	if wanted, ok := schema["const"]; ok && !v.among([]any{wanted}, value) && !v.stopped {
		return verdict{findings: []finding{{at: at, text: "must be " + choices([]any{wanted}), fixed: true}}}
	}

	switch value := value.(type) {
	case json.Number:
		v.numbers(&all, schema, value, one)
	case string:
		v.text(&all, schema, value, one)
	case []any:
		v.entries(&all, schema, value, at, one)
	case map[string]any:
		v.fields(&all, schema, value, at, in, one)
	}
	v.combinations(&all, schema, value, at, in, one)
	return all
}

var knownTypes = []string{"null", "boolean", "integer", "number", "string", "array", "object"}

func (v *validator) wrongType(rule, value any) (wanted []string, unsure bool) {
	if rule == nil {
		return nil, false
	}
	wanted = typeList(rule)
	if len(wanted) == 0 || slices.ContainsFunc(wanted, func(name string) bool { return !slices.Contains(knownTypes, name) }) {
		v.bad = true
		return nil, true
	}
	is := typeOf(value)
	if slices.Contains(wanted, is) {
		return nil, false
	}
	if n, ok := value.(json.Number); ok && slices.Contains(wanted, "integer") {
		if !strings.ContainsAny(string(n), ".eE") {
			return nil, false
		}
		exact := rational(n)
		if exact == nil || exact.IsInt() {
			return nil, exact == nil
		}
	}
	return wanted, false
}

func typeList(rule any) []string {
	if name, ok := rule.(string); ok {
		return []string{name}
	}
	var names []string
	for _, each := range list(rule) {
		name, _ := each.(string)
		names = append(names, name)
	}
	return names
}

func typeOf(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case json.Number:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	}
	return "object"
}

// rational returns the exact number, or nil if that would take much memory,
// such as 1e1000000.
func rational(n json.Number) *big.Rat {
	text := string(n)
	if len(text) > 400 {
		return nil
	}
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		if exponent, err := strconv.Atoi(text[i+1:]); err != nil || exponent > 400 || exponent < -400 {
			return nil
		}
	}
	exact, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil
	}
	return exact
}

func (v *validator) numbers(all *verdict, schema map[string]any, value json.Number, one func(string, ...any)) {
	is := rational(value)
	for _, rule := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf"} {
		limit := schema[rule]
		exclusive := strings.HasPrefix(rule, "exclusive")
		switch limit := limit.(type) {
		case nil:
			continue
		case bool: // version 3.0
			continue
		case json.Number:
			if !v.step(1) {
				return
			}
			wanted := rational(limit)
			if wanted == nil || is == nil {
				all.unsure = true
				continue
			}
			if !exclusive && rule != "multipleOf" && schema["exclusive"+strings.ToUpper(rule[:1])+rule[1:]] == true {
				exclusive = true
			}
			order := is.Cmp(wanted)
			low := strings.HasSuffix(strings.ToLower(rule), "minimum")
			switch {
			case rule == "multipleOf":
				if wanted.Sign() > 0 && !new(big.Rat).Quo(is, wanted).IsInt() {
					one("must be a multiple of %s", limit)
				}
			case low && exclusive && order <= 0:
				one("must be more than %s", limit)
			case low && order < 0:
				one("must be at least %s", limit)
			case !low && exclusive && order >= 0:
				one("must be less than %s", limit)
			case !low && order > 0:
				one("must be at most %s", limit)
			}
		default:
			v.bad, all.unsure = true, true
		}
	}
}

// size returns a limit of a schema, such as maxLength.
func (v *validator) size(schema map[string]any, rule string) (int, bool) {
	limit, ok := schema[rule].(json.Number)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(string(limit))
	return n, err == nil
}

// sizes checks the two limits for how much there is of something.
func (v *validator) sizes(schema map[string]any, suffix, what string, has int, one func(string, ...any)) {
	if least, ok := v.size(schema, "min"+suffix); ok && has < least {
		one("must have at least %s, but has %d", count(least, what), has)
	}
	if most, ok := v.size(schema, "max"+suffix); ok && has > most {
		one("must have at most %s, but has %d", count(most, what), has)
	}
}

func (v *validator) text(all *verdict, schema map[string]any, value string, one func(string, ...any)) {
	if !v.step(len(value) >> 6) {
		all.unsure = true
		return
	}
	if schema["minLength"] != nil || schema["maxLength"] != nil {
		v.sizes(schema, "Length", "character", utf8.RuneCountInString(value), one)
	}
	if pattern, ok := schema["pattern"].(string); ok {
		switch expression := v.spec.expression(pattern); {
		case expression == nil || !v.step(len(value)>>4):
			all.unsure = true
		case !expression.MatchString(value):
			one("must match the pattern %s", shorten(pattern))
		}
	}
	if name, ok := schema["format"].(string); ok {
		if format, ok := formats[name]; ok && !format.fits(value) {
			one("must be %s", format.name)
		}
	}
}

// expression returns nil for one that Go cannot read, as JavaScript allows more.
func (s *Spec) expression(pattern string) *regexp.Regexp {
	s.mu.Lock()
	defer s.mu.Unlock()
	known, ok := s.expressions[pattern]
	if !ok {
		if len(pattern) < 10_000 {
			known, _ = regexp.Compile(pattern)
		}
		s.expressions[pattern] = known
	}
	return known
}

// formats are those with one clear meaning.
var formats = map[string]struct {
	name string
	fits func(string) bool
}{
	"date":      {"a date such as 2027-01-31", isDate},
	"date-time": {"a time such as 2027-01-31T10:00:00Z", isTime},
	"email":     {"an email address", regexp.MustCompile(`^[^@\s]+@[^@\s]+$`).MatchString},
	"uuid":      {"a UUID", regexp.MustCompile(`^(?i)[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`).MatchString},
	"ipv4":      {"an IPv4 address", func(text string) bool { ip, err := netip.ParseAddr(text); return err == nil && ip.Is4() }},
	"ipv6":      {"an IPv6 address", func(text string) bool { ip, err := netip.ParseAddr(text); return err == nil && ip.Is6() }},
}

func isDate(text string) bool {
	_, err := time.Parse(time.DateOnly, text)
	return err == nil
}

// The zone should be there, but many servers in Java and Python leave it out,
// and their clients expect that.
var timeOfDay = regexp.MustCompile(`^[Tt ]([01][0-9]|2[0-3]):[0-5][0-9](:[0-6][0-9]([.,][0-9]+)?)?([Zz]|[+-][0-9]{2}(:?[0-9]{2})?)?$`)

func isTime(text string) bool {
	const date = len(time.DateOnly)
	return len(text) > date && isDate(text[:date]) && timeOfDay.MatchString(text[date:])
}

func (v *validator) entries(all *verdict, schema map[string]any, values []any, at *path, one func(string, ...any)) {
	v.sizes(schema, "Items", "entry", len(values), one)
	if schema["uniqueItems"] == true {
		seen := make(map[string]int, len(values))
		for i, value := range values {
			text := v.canonical(value)
			if v.stopped {
				all.unsure = true
				return
			}
			if v.hides(value) {
				continue
			}
			if first, twice := seen[text]; twice {
				one("has the same entry twice, at %d and %d", first, i)
				break
			}
			seen[text] = i
		}
	}
	first := list(schema["prefixItems"])
	rest, restricted := schema["items"]
	for i, value := range values {
		if v.stopped || len(all.findings) >= maxFindings {
			all.unsure, v.cut = true, v.cut || len(all.findings) >= maxFindings
			return
		}
		switch {
		case i < len(first):
			v.add(all, v.check(first[i], value, at.down("", i), nil))
		case restricted:
			v.add(all, v.check(rest, value, at.down("", i), nil))
		}
	}
	if wanted, ok := schema["contains"]; ok {
		least, given := v.size(schema, "minContains")
		if !given {
			least = 1
		}
		has, maybe := 0, 0
		for i, value := range values {
			switch result := v.check(wanted, value, at.down("", i), nil); {
			case result.fits():
				has++
			case len(result.findings) == 0:
				maybe++
			}
		}
		if has+maybe < least {
			one("must have at least %s of the form that the description wants, but has %d", count(least, "entry"), has)
		}
		if most, ok := v.size(schema, "maxContains"); ok && has > most {
			one("must have at most %s of a form that the description names, but has %d", count(most, "entry"), has)
		}
		all.unsure = all.unsure || maybe > 0
	}
}

// hides says that a value is a masked text, or has one.
func (v *validator) hides(value any) bool {
	if v.hidden == nil {
		return false
	}
	switch value := value.(type) {
	case string:
		return v.hidden(value)
	case []any:
		return slices.ContainsFunc(value, v.hides)
	case map[string]any:
		for _, each := range value {
			if v.hides(each) {
				return true
			}
		}
	}
	return false
}

func (v *validator) fields(all *verdict, schema, value map[string]any, at *path, in *scope, one func(string, ...any)) {
	v.sizes(schema, "Properties", "field", len(value), one)
	missing := func(name, text string) {
		v.add(all, verdict{findings: []finding{{at: at, name: name, text: text}}})
	}
	for _, each := range list(schema["required"]) {
		if name, ok := each.(string); ok {
			if _, there := value[name]; !there && !v.forOtherHalf(in, name) {
				missing(name, "is missing")
			}
		}
		if !v.step(1) {
			all.unsure = true
			return
		}
	}
	for _, name := range sortedKeys(object(schema["dependentRequired"])) {
		if _, there := value[name]; there {
			for _, each := range list(object(schema["dependentRequired"])[name]) {
				if other, ok := each.(string); ok {
					if _, there := value[other]; !there {
						missing(other, "is missing. It belongs to "+quote(name))
					}
				}
			}
		}
	}
	for _, name := range sortedKeys(object(schema["dependentSchemas"])) {
		if _, there := value[name]; there {
			v.add(all, v.check(object(schema["dependentSchemas"])[name], value, at, in))
		}
	}

	properties := object(schema["properties"])
	patterns := object(schema["patternProperties"])
	patternNames := sortedKeys(patterns)
	rest, restricted := schema["additionalProperties"]
	for _, name := range sortedKeys(value) {
		if !v.step(1+len(patternNames)) || len(all.findings) >= maxFindings {
			all.unsure, v.cut = true, v.cut || len(all.findings) >= maxFindings
			return
		}
		below := at.down(name, -1)
		own, known := properties[name]
		if known {
			v.add(all, v.check(own, value[name], below, nil))
		}
		for _, pattern := range patternNames {
			expression := v.spec.expression(pattern)
			if expression == nil {
				known, all.unsure = true, true // maybe
			} else if expression.MatchString(name) {
				known = true
				v.add(all, v.check(patterns[pattern], value[name], below, nil))
			}
		}
		if schema["propertyNames"] != nil {
			if result := v.check(schema["propertyNames"], name, below, nil); len(result.findings) > 0 {
				missing(name, "is a name that the description does not allow")
			} else {
				all.unsure = all.unsure || result.unsure
			}
		}
		switch {
		case known || !restricted:
		case v.hidden != nil && v.hidden(name):
			all.unsure = true
		case rest == false:
			missing(name, "is not in the description, which allows no other fields")
		default:
			v.add(all, v.check(rest, value[name], below, nil))
		}
	}
}

// forOtherHalf says that a field belongs only to the other half, so it cannot be
// required in this one. The mark can be in another part of an allOf.
func (v *validator) forOtherHalf(in *scope, field string) bool {
	mark := "readOnly"
	if v.half == response {
		mark = "writeOnly"
	}
	for ; in != nil; in = in.up {
		if in.other == nil {
			in.other = make(map[string]bool)
			v.collect(in, in.schema, mark, make(map[uintptr]bool))
		}
		if in.other[field] {
			return true
		}
	}
	return false
}

func (v *validator) collect(in *scope, schema map[string]any, mark string, seen map[uintptr]bool) {
	if schema == nil || seen[address(schema)] || !v.step(1) {
		return
	}
	seen[address(schema)] = true
	for name, each := range object(schema["properties"]) {
		field := object(each)
		for range 20 {
			if field[mark] == true {
				in.other[name] = true
			}
			ref, ok := field["$ref"].(string)
			if !ok || !v.step(1) {
				break
			}
			field = object(v.ref(ref))
		}
	}
	if ref, ok := schema["$ref"].(string); ok {
		v.collect(in, object(v.ref(ref)), mark, seen)
	}
	for _, part := range list(schema["allOf"]) {
		v.collect(in, object(part), mark, seen)
	}
}

func (v *validator) combinations(all *verdict, schema map[string]any, value any, at *path, in *scope, one func(string, ...any)) {
	for _, part := range list(schema["allOf"]) {
		v.add(all, v.check(part, value, at, in))
	}
	inside := func(part any) verdict {
		return v.check(part, value, at, &scope{schema: object(part), up: in})
	}
	for _, rule := range []string{"anyOf", "oneOf"} {
		choices := list(schema[rule])
		if len(choices) == 0 {
			continue
		}
		if chosen, found := v.discriminate(schema, choices, value, at); found != nil {
			v.add(all, *found)
			continue
		} else if chosen != nil {
			v.add(all, inside(chosen))
			continue
		}
		var results []verdict
		fits, unsure := 0, 0
		for _, choice := range choices {
			result := inside(choice)
			results = append(results, result)
			if result.fits() {
				fits++
			} else if len(result.findings) == 0 {
				unsure++
			}
			if rule == "anyOf" && fits > 0 {
				break
			}
		}
		switch {
		case rule == "oneOf" && fits > 1:
			one("fits more than one of the forms that the description allows, and must fit only one")
		case fits > 0:
			all.unsure = all.unsure || rule == "oneOf" && unsure > 0
		case unsure > 0:
			all.unsure = true
		default:
			v.add(all, verdict{findings: explainChoice(results, value, at)})
		}
	}
	if excluded, ok := schema["not"]; ok {
		if result := inside(excluded); result.fits() {
			one("has a form that the description excludes")
		} else if result.unsure {
			all.unsure = true
		}
	}
	if condition, ok := schema["if"]; ok {
		next := "then"
		result := inside(condition)
		if len(result.findings) > 0 {
			next = "else"
		} else if result.unsure {
			all.unsure = true
			return
		}
		if part, ok := schema[next]; ok {
			v.add(all, v.check(part, value, at, in))
		}
	}
}

// discriminate picks the form that a field of the value names. It returns
// neither a form nor a verdict if the description has no such field.
func (v *validator) discriminate(schema map[string]any, forms []any, value any, at *path) (any, *verdict) {
	rule := object(schema["discriminator"])
	name, ok := rule["propertyName"].(string)
	fields, isObject := value.(map[string]any)
	if !ok || !isObject {
		return nil, nil
	}
	given, there := fields[name]
	if !there {
		return nil, &verdict{findings: []finding{{at: at, name: name, text: "is missing"}}}
	}
	kind, ok := given.(string)
	if !ok {
		return nil, nil
	}
	if v.hidden != nil && v.hidden(kind) {
		v.masked = true
		return nil, &verdict{unsure: true}
	}
	mapping := object(rule["mapping"])
	target, mapped := mapping[kind].(string)
	if !mapped {
		target = kind
	}
	names := sortedKeys(mapping)
	for _, form := range forms {
		ref, ok := object(form)["$ref"].(string)
		if !ok {
			return nil, nil // it has no name
		}
		short := ref[strings.LastIndex(ref, "/")+1:]
		if ref == target || short == target {
			return form, nil
		}
		if len(mapping) == 0 {
			names = append(names, short)
		}
	}
	if mapped {
		if strings.HasPrefix(target, "#") && v.ref(target) != nil {
			return map[string]any{"$ref": target}, nil
		}
		return nil, nil
	}
	var values []any
	for _, each := range names {
		values = append(values, each)
	}
	return nil, &verdict{findings: []finding{{at: at.down(name, -1), text: "must be " + choices(values), fixed: true}}}
}

// among says that a list has a value. Numbers count as equal if only their
// digits differ, such as 1 and 1.0.
func (v *validator) among(values []any, value any) bool {
	text := ""
	for _, each := range values {
		if typeOf(each) != typeOf(value) {
			continue
		}
		if text == "" {
			text = v.canonical(value)
		}
		if v.canonical(each) == text {
			return true
		}
	}
	return false
}

func (v *validator) canonical(value any) string {
	var out strings.Builder
	v.writeCanonical(&out, value)
	return out.String()
}

func (v *validator) writeCanonical(out *strings.Builder, value any) {
	if !v.step(1) {
		return
	}
	switch value := value.(type) {
	case json.Number:
		if exact := rational(value); exact != nil {
			out.WriteString(exact.RatString())
		} else {
			out.WriteString(string(value))
		}
	case string:
		v.step(len(value) >> 6)
		out.WriteString(strconv.Quote(value))
	case []any:
		out.WriteByte('[')
		for _, each := range value {
			v.writeCanonical(out, each)
			out.WriteByte(',')
		}
		out.WriteByte(']')
	case map[string]any:
		out.WriteByte('{')
		for _, name := range sortedKeys(value) {
			out.WriteString(strconv.Quote(name) + ":")
			v.writeCanonical(out, value[name])
			out.WriteByte(',')
		}
		out.WriteByte('}')
	default:
		fmt.Fprint(out, value)
	}
}

func sortedKeys[V any](values map[string]V) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
