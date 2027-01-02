package openapi

import (
	"cmp"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Prateeks16/sentreq/internal/hosts"
)

// A place is a value of the description.
type place struct{ value any }

// in returns a member of an object or a list, and follows a reference that is
// there instead of a value.
func (s *Spec) in(p place, name string) place {
	return s.follow(place{member(p.value, name)})
}

func member(value any, name string) any {
	switch value := value.(type) {
	case map[string]any:
		return value[name]
	case []any:
		if i, err := strconv.Atoi(name); err == nil && i >= 0 && i < len(value) {
			return value[i]
		}
	}
	return nil
}

func (s *Spec) follow(p place) place {
	for range 20 { // references can go in circles
		ref, ok := object(p.value)["$ref"].(string)
		if !ok {
			return p
		}
		p = s.find(ref)
	}
	return place{}
}

// find returns what a reference names, such as "#/components/x".
func (s *Spec) find(ref string) place {
	pointer, err := url.PathUnescape(strings.TrimPrefix(ref, "#"))
	if err != nil || (pointer != "" && pointer[0] != '/') {
		return place{}
	}
	if pointer == "" {
		return place{s.doc}
	}
	var value any = s.doc
	for name := range strings.SplitSeq(pointer[1:], "/") {
		value = member(value, strings.NewReplacer("~1", "/", "~0", "~").Replace(name))
	}
	return place{value}
}

// A route is one path of the description.
type route struct {
	template string
	segments []segment
	order    string // a path that is more exact comes first
	item     place
	servers  []server
}

// A segment is what stands between two slashes of a path.
type segment struct {
	literal string         // without the %xx of a URL
	names   []string       // of the parts in braces
	pattern *regexp.Regexp // nil if all of it is literal, or one name
}

// A server is an address at which the API is.
type server struct {
	host *regexp.Regexp // nil if the description does not name one
	base []segment      // the start of its paths
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace", "query"}

func (s *Spec) readRoutes() []route {
	paths := s.in(place{s.doc}, "paths")
	general := s.readServers(s.doc["servers"])
	var routes []route
	for template := range object(paths.value) {
		if !strings.HasPrefix(template, "/") {
			continue // an extension, x-...
		}
		r := route{template: template, item: s.in(paths, template), servers: general}
		if own := list(object(r.item.value)["servers"]); len(own) > 0 {
			r.servers = s.readServers(own)
		}
		for _, method := range methods {
			if own := list(object(object(r.item.value)[method])["servers"]); len(own) > 0 {
				r.servers = append(slices.Clip(r.servers), s.readServers(own)...)
			}
		}
		r.segments = readSegments(template)
		for _, each := range r.segments {
			switch {
			case len(each.names) == 0:
				r.order += "a"
			case each.pattern != nil:
				r.order += "b" // such as {name}.json
			default:
				r.order += "c"
			}
		}
		routes = append(routes, r)
	}
	slices.SortFunc(routes, func(a, b route) int {
		return cmp.Or(cmp.Compare(a.order, b.order), cmp.Compare(a.template, b.template))
	})
	return routes
}

var inBraces = regexp.MustCompile(`\{([^{}]*)\}`)

// readSegments reads a path that begins with a slash.
func readSegments(template string) []segment {
	var out []segment
	// A name can have a slash in it.
	template = inBraces.ReplaceAllStringFunc(template, func(name string) string { return strings.ReplaceAll(name, "/", "\x00") })
	for text := range strings.SplitSeq(strings.TrimPrefix(template, "/"), "/") {
		found := inBraces.FindAllStringSubmatchIndex(text, 10)
		one := segment{literal: unescape(text)}
		for _, at := range found {
			one.names = append(one.names, strings.ReplaceAll(text[at[2]:at[3]], "\x00", "/"))
		}
		if len(found) > 1 || len(found) == 1 && (found[0][0] > 0 || found[0][1] < len(text)) {
			one.pattern = withBraces(text, `(.+)`)
		}
		out = append(out, one)
	}
	return out
}

func unescape(text string) string {
	if plain, err := url.PathUnescape(text); err == nil {
		return plain
	}
	return text
}

// withBraces makes an expression for a text, in which each name in braces
// stands for something else.
func withBraces(text, each string) *regexp.Regexp {
	var pattern strings.Builder
	rest := 0
	for _, at := range inBraces.FindAllStringIndex(text, 10) {
		pattern.WriteString(regexp.QuoteMeta(unescape(text[rest:at[0]])) + each)
		rest = at[1]
	}
	pattern.WriteString(regexp.QuoteMeta(unescape(text[rest:])))
	compiled, err := regexp.Compile("^" + pattern.String() + "$")
	if err != nil {
		return regexp.MustCompile(`$^`) // invalid characters, which nothing matches
	}
	return compiled
}

// match compares the start of a path, and adds the values of its names.
func matchSegments(segments []segment, parts []string, values map[string]string) bool {
	if len(parts) < len(segments) {
		return false
	}
	for i, each := range segments {
		switch {
		case len(each.names) == 0:
			if parts[i] != each.literal {
				return false
			}
		case each.pattern == nil:
			if parts[i] == "" {
				return false
			}
			values[each.names[0]] = parts[i]
		default:
			found := each.pattern.FindStringSubmatch(parts[i])
			if found == nil {
				return false
			}
			for n, name := range each.names {
				values[name] = found[n+1]
			}
		}
	}
	return true
}

func (s *Spec) readServers(value any) []server {
	var servers []server
	for _, each := range list(value)[:min(len(list(value)), 50)] {
		address, _ := object(each)["url"].(string)
		var host *regexp.Regexp
		if _, rest, absolute := strings.Cut(address, "://"); absolute {
			authority, path, _ := strings.Cut(rest, "/")
			host, address = withBraces(strings.ToLower(authority), `[^/]*`), "/"+path
		}
		address, _, _ = strings.Cut(address, "?")
		address = strings.Trim(strings.TrimPrefix(address, "."), "/")
		// With the values that the description gives its variables, and with any.
		bases := []string{address}
		for name, variable := range object(object(each)["variables"]) {
			options := slices.Concat([]any{object(variable)["default"]}, list(object(variable)["enum"]))
			for _, base := range bases {
				for _, option := range options {
					text, ok := option.(string)
					if ok && strings.Contains(base, "{"+name+"}") && len(bases) < 50 {
						bases = append(bases, strings.Trim(strings.ReplaceAll(base, "{"+name+"}", text), "/"))
					}
				}
			}
		}
		slices.Sort(bases)
		for _, base := range slices.Compact(bases) {
			one := server{host: host}
			if base != "" {
				one.base = readSegments("/" + base)
			}
			servers = append(servers, one)
		}
	}
	if len(servers) == 0 {
		servers = []server{{}}
	}
	return servers
}

// Hosts says which addresses the description is for, besides its own servers
// and this machine.
type Hosts struct {
	Patterns []string // as package hosts reads them
	Any      bool
}

// A match is what the description has for a URL.
type match struct {
	route    *route
	values   map[string]string // of the names in its path
	named    bool              // the description names this address
	slashOff string            // the path that it would be with another slash at the end

	hasMethod bool
	base      int // how long the start of the server is
}

func (s *Spec) match(u *url.URL, method string, wanted Hosts) match {
	// Some descriptions have the port of HTTP or HTTPS, and some do not.
	authorities := []string{strings.ToLower(u.Host)}
	if port := map[string]string{"http": "80", "https": "443"}[u.Scheme]; u.Port() == "" {
		authorities = append(authorities, authorities[0]+":"+port)
	} else if u.Port() == port {
		authorities = append(authorities, strings.TrimSuffix(authorities[0], ":"+port))
	}
	name := hosts.Name(u.Host)
	near := wanted.Any || thisMachine(name) ||
		slices.ContainsFunc(wanted.Patterns, func(pattern string) bool { return hosts.Match(name, pattern) })

	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	for i := range parts {
		parts[i] = unescape(parts[i]) // a slash in here stays in its part
	}
	var best match
	for i := range s.routes {
		r := &s.routes[i]
		item := object(r.item.value)
		has := item[method] != nil || method == "head" && item["get"] != nil
		for _, server := range r.servers {
			named := server.host != nil && slices.ContainsFunc(authorities, server.host.MatchString)
			if !named && !near {
				continue
			}
			tries := []int{}
			if matchSegments(server.base, parts, map[string]string{}) {
				tries = append(tries, len(server.base))
				best.named = best.named || named
			}
			// A copy of the server on this machine often has no such start.
			if near && len(server.base) > 0 {
				tries = append(tries, 0)
			}
			for _, base := range tries {
				rest := parts[base:]
				if len(rest) == 0 {
					rest = []string{""}
				}
				if len(rest) != len(r.segments) {
					if best.slashOff == "" && slices.Equal(trimEnd(rest), trimEnd(literals(r.segments))) {
						best.slashOff = r.template
					}
					continue
				}
				// Of two paths that fit, the one with this method is meant, then the one
				// after the longer start, and then the one that is more exact.
				better := best.route == nil || has && !best.hasMethod || has == best.hasMethod && base > best.base
				values := make(map[string]string)
				if better && matchSegments(r.segments, rest, values) {
					best.route, best.values, best.hasMethod, best.base = r, values, has, base
				}
			}
		}
	}
	return best
}

func literals(segments []segment) []string {
	var out []string
	for _, each := range segments {
		if len(each.names) > 0 {
			return []string{"\x00"} // nothing is equal to this
		}
		out = append(out, each.literal)
	}
	return out
}

func trimEnd(parts []string) []string {
	if n := len(parts) - 1; n >= 0 && parts[n] == "" {
		return parts[:n]
	}
	return parts
}

func thisMachine(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
