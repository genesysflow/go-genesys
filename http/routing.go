package http

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Laravel-style route registration.
//
// The methods in this file are the spelling the framework's docs, the
// scaffold and the example use, so route files read the way they do in a
// Laravel application:
//
//	r.Get("/posts/{post}", posts.Show).Name("posts.show")
//
//	r.Prefix("/admin").Name("admin.").Middleware(auth).Group(func(r *http.Router) {
//	    r.Get("/", admin.Dashboard).Name("dashboard") // admin.dashboard
//	})
//
// The upper-case GET, POST, ... and Group(prefix, fn, middleware...) remain,
// and behave exactly as before; the two spellings register the same routes.

// Get registers a GET route - Laravel's Route::get.
func (r *Router) Get(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("GET", path, handler, middleware...)
}

// Post registers a POST route.
func (r *Router) Post(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("POST", path, handler, middleware...)
}

// Put registers a PUT route.
func (r *Router) Put(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("PUT", path, handler, middleware...)
}

// Patch registers a PATCH route.
func (r *Router) Patch(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("PATCH", path, handler, middleware...)
}

// Delete registers a DELETE route.
func (r *Router) Delete(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("DELETE", path, handler, middleware...)
}

// Options registers an OPTIONS route.
func (r *Router) Options(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("OPTIONS", path, handler, middleware...)
}

// Head registers a HEAD route.
func (r *Router) Head(path string, handler HandlerFunc, middleware ...MiddlewareFunc) *Route {
	return r.addRoute("HEAD", path, handler, middleware...)
}

// Prefix starts a route group under a URI prefix:
//
//	r.Prefix("/admin").Group(func(r *http.Router) { ... })
func (r *Router) Prefix(prefix string) *RouteRegistrar {
	return (&RouteRegistrar{router: r}).Prefix(prefix)
}

// Middleware starts a route group whose routes all run the middleware:
//
//	r.Middleware(auth).Group(func(r *http.Router) { ... })
func (r *Router) Middleware(middleware ...MiddlewareFunc) *RouteRegistrar {
	return (&RouteRegistrar{router: r}).Middleware(middleware...)
}

// Name starts a route group whose route names all carry the prefix:
//
//	r.Name("admin.").Group(func(r *http.Router) {
//	    r.Get("/users", users.Index).Name("users.index") // admin.users.index
//	})
func (r *Router) Name(prefix string) *RouteRegistrar {
	return (&RouteRegistrar{router: r}).Name(prefix)
}

// RouteRegistrar collects a group's shared attributes - URI prefix, name
// prefix and middleware - until Group registers the routes under them.
// It is what Laravel's Route::prefix(...)->name(...)->middleware(...)
// chain builds.
type RouteRegistrar struct {
	router     *Router
	prefix     string
	namePrefix string
	middleware []MiddlewareFunc
}

// Prefix adds to the group's URI prefix.
func (g *RouteRegistrar) Prefix(prefix string) *RouteRegistrar {
	g.prefix += normalizePath(prefix)
	return g
}

// Name adds to the group's route-name prefix.
func (g *RouteRegistrar) Name(prefix string) *RouteRegistrar {
	g.namePrefix += prefix
	return g
}

// Middleware adds middleware every route in the group runs.
func (g *RouteRegistrar) Middleware(middleware ...MiddlewareFunc) *RouteRegistrar {
	g.middleware = append(g.middleware, middleware...)
	return g
}

// Group registers the routes fn defines under the collected attributes.
func (g *RouteRegistrar) Group(fn func(*Router)) {
	parent := g.router
	group := &Router{
		app:         parent.app,
		fiber:       parent.fiber,
		prefix:      parent.prefix + g.prefix,
		namePrefix:  parent.namePrefix + g.namePrefix,
		middleware:  slices.Clone(g.middleware),
		routes:      make([]*Route, 0),
		namedRoutes: parent.namedRoutes,
		groups:      make([]*Router, 0),
		parent:      parent,
		shared:      parent.shared,
	}

	parent.groups = append(parent.groups, group)
	fn(group)
}

// normalizePath turns Laravel's {param} placeholders into the :param form
// the underlying router matches on, so either can be written:
//
//	/posts/{post}           -> /posts/:post
//	/posts/{post}/{page?}   -> /posts/:post/:page?
//
// Anything else in braces is left as written, as is everything inside a
// :param<constraint>, where braces are a regex quantifier.
func normalizePath(path string) string {
	if !strings.Contains(path, "{") {
		return path
	}

	var sb strings.Builder
	sb.Grow(len(path))
	depth := 0 // inside a :param<constraint>, where braces are regex
	for i := 0; i < len(path); {
		switch path[i] {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		}
		if path[i] == '{' && depth == 0 {
			if end := strings.IndexByte(path[i:], '}'); end > 1 {
				name := path[i+1 : i+end]
				optional := strings.HasSuffix(name, "?")
				name = strings.TrimSuffix(name, "?")
				if isParamName(name) {
					sb.WriteByte(':')
					sb.WriteString(name)
					if optional {
						sb.WriteByte('?')
					}
					i += end + 1
					continue
				}
			}
		}
		sb.WriteByte(path[i])
		i++
	}
	return sb.String()
}

// isParamName reports whether s can name a route parameter: a letter or
// underscore, then letters, digits and underscores.
func isParamName(s string) bool {
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isParamNameChar(s[i]) {
			return false
		}
	}
	return true
}

// URLFor generates the URL of a named route, like URL, but says what is
// wrong instead of producing a broken link: a name no route carries, and
// a required parameter the params leave out, are both errors. Optional
// parameters ({page?}) that are not given are dropped.
func (r *Router) URLFor(name string, params ...map[string]any) (string, error) {
	route := r.namedRoutes[name]
	if route == nil {
		return "", fmt.Errorf("route %q is not defined", name)
	}

	var given map[string]any
	if len(params) > 0 {
		given = params[0]
	}

	var missing []string
	segments := strings.Split(route.path, "/")
	kept := segments[:0]
	for _, segment := range segments {
		filled, drop, absent := fillSegment(segment, given)
		missing = append(missing, absent...)
		if !drop {
			kept = append(kept, filled)
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("route %q needs %s", name, strings.Join(quoteAll(missing), ", "))
	}

	path := strings.Join(kept, "/")
	if path == "" {
		path = "/"
	}
	return path, nil
}

// fillSegment substitutes every parameter in one path segment - there
// may be several, as in /range/:from-:to or /:file.:ext - dropping any
// <constraint>. A segment that is nothing but an optional parameter no
// one gave is dropped; the required parameters left without a value are
// returned.
func fillSegment(segment string, given map[string]any) (filled string, drop bool, missing []string) {
	if !strings.Contains(segment, ":") {
		return segment, false, nil
	}

	var out strings.Builder
	onlyOptional := true
	for i := 0; i < len(segment); {
		// A backslash escapes the next character - /clock\:now is the
		// literal /clock:now - and the URL carries it without the escape.
		if segment[i] == '\\' && i+1 < len(segment) {
			out.WriteByte(segment[i+1])
			onlyOptional = false
			i += 2
			continue
		}
		if segment[i] != ':' {
			out.WriteByte(segment[i])
			onlyOptional = false
			i++
			continue
		}

		start := i
		i++
		end := i
		for end < len(segment) && isParamNameChar(segment[end]) {
			end++
		}
		name := segment[i:end]
		i = end
		if i < len(segment) && segment[i] == '<' {
			depth := 0
			for ; i < len(segment); i++ {
				if segment[i] == '<' {
					depth++
				} else if segment[i] == '>' {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
			}
		}
		optional := i < len(segment) && segment[i] == '?'
		if optional {
			i++
		}

		value, ok := given[name]
		switch {
		case ok:
			out.WriteString(url.PathEscape(fmt.Sprint(value)))
			onlyOptional = false
		case optional:
			// Left out.
		default:
			missing = append(missing, name)
			out.WriteString(segment[start:i])
			onlyOptional = false
		}
	}
	return out.String(), onlyOptional && out.Len() == 0, missing
}

func quoteAll(values []string) []string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = strconv.Quote(value)
	}
	return quoted
}

// HasParam reports whether the route's path declares the named parameter,
// required or optional: "/posts/{post}" has "post".
func (r *Route) HasParam(name string) bool {
	for segment := range strings.SplitSeq(r.path, "/") {
		// A segment may hold more than one parameter ("/:from-:to"), so
		// look at each ":" in it.
		for rest := segment; ; {
			i := strings.IndexByte(rest, ':')
			if i < 0 {
				break
			}
			rest = rest[i+1:]
			end := strings.IndexFunc(rest, func(c rune) bool {
				return !(c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
			})
			if end < 0 {
				end = len(rest)
			}
			if rest[:end] == name {
				return true
			}
			rest = rest[end:]
		}
	}
	return false
}
