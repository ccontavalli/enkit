package krequest

import (
	"net/http"
	"strings"

	"github.com/ccontavalli/enkit/lib/kflags"
)

// Flags configures headers and cookies added to HTTP requests.
type Flags struct {
	Headers []string
	Cookies []string
}

// DefaultFlags returns the default request flags.
func DefaultFlags() *Flags {
	return &Flags{}
}

// Register registers repeatable HTTP header and cookie flags.
func (f *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringArrayVar(&f.Headers, prefix+"http-header", f.Headers, "HTTP header to add to each request, in 'Name: value' form (repeatable)")
	set.StringArrayVar(&f.Cookies, prefix+"http-cookie", f.Cookies, "HTTP cookie to add to each request, in 'name=value' form (repeatable)")
	return f
}

// FromFlags parses request flags into modifiers. Missing syntax separators are
// reported when the client is constructed; header and cookie contents are
// passed through without validation.
func FromFlags(flags *Flags) (Modifiers, error) {
	if flags == nil {
		return nil, nil
	}

	mods := make(Modifiers, 0, len(flags.Headers)+len(flags.Cookies))
	for _, value := range flags.Headers {
		name, headerValue, ok := strings.Cut(value, ":")
		name = strings.TrimSpace(name)
		if !ok {
			return nil, kflags.NewUsageErrorf("invalid HTTP header %q: expected 'Name: value'", value)
		}
		headerValue = strings.TrimSpace(headerValue)
		if strings.EqualFold(name, "Host") {
			mods = append(mods, SetHost(headerValue))
		} else {
			mods = append(mods, AddHeader(name, headerValue))
		}
	}
	for _, value := range flags.Cookies {
		name, cookieValue, ok := strings.Cut(value, "=")
		cookie := &http.Cookie{
			Name:  strings.TrimSpace(name),
			Value: strings.TrimSpace(cookieValue),
		}
		if !ok {
			return nil, kflags.NewUsageErrorf("invalid HTTP cookie %q: expected 'name=value'", value)
		}
		mods = append(mods, WithCookie(cookie))
	}
	return mods, nil
}

type Modifier func(req *http.Request) error

func WithCookie(cookie *http.Cookie) Modifier {
	return func(r *http.Request) error {
		r.AddCookie(cookie)
		return nil
	}
}

// AddQuery adds a query parameter to the request.
//
// For example:
//
//	AddQuery("q", "this is a query")
//
// will add "?q=this%20is%20a%20query" to your URL.
//
// Internally, it invokes URL.Query().Add(), see the
// documentation for the net/url package.
func AddQuery(key, value string) Modifier {
	return func(r *http.Request) error {
		r.URL.Query().Add(key, value)
		return nil
	}
}

// SetQuery sets a query parameter.
//
// Like AddQuery, but invokes URL.Query().Set() instead.
func SetQuery(key, value string) Modifier {
	return func(r *http.Request) error {
		r.URL.Query().Set(key, value)
		return nil
	}
}

// DelQuery removes a query parameter.
//
// Invokes URL.Query().Del() internally.
func DelQuery(key, value string) Modifier {
	return func(r *http.Request) error {
		r.URL.Query().Del(key)
		return nil
	}
}

func AddHeader(key, value string) Modifier {
	return func(r *http.Request) error {
		r.Header.Add(key, value)
		return nil
	}
}

func DelHeader(key string) Modifier {
	return func(r *http.Request) error {
		r.Header.Del(key)
		return nil
	}
}

func SetHeader(key, value string) Modifier {
	return func(r *http.Request) error {
		r.Header.Set(key, value)
		return nil
	}
}

// SetHeaders replaces the request's complete header collection. The supplied
// map is assigned directly: it is not copied, and remains shared with the
// caller and any modifiers applied afterward.
func SetHeaders(headers http.Header) Modifier {
	return func(r *http.Request) error {
		r.Header = headers
		return nil
	}
}

// SetHost overrides the host header in the request.
//
// This is useful, for example, when the name to lookup in DNS is
// different than the name the server is expecting to receive.
func SetHost(host string) Modifier {
	return func(r *http.Request) error {
		r.Host = host
		return nil
	}
}

// SetRawHeaders sets a set of values for a specific header, with no canonicalization.
//
// This is the same as SetHeader, except that the name of the header is not
// capitalized and escaped, and that a set of values can be specified in a
// single call.
//
// For example, SetHeader("x-my-header", "foo") would result into an header
// "X-My-Header: foo" being added, while SetRawHeaders("x-my-header", []string{"foo"})
// would result in "x-my-header: foo".
func SetRawHeaders(key string, value []string) Modifier {
	return func(r *http.Request) error {
		r.Header[key] = value
		return nil
	}
}

// SetRawHeader is a convenience wrapper to set a single header value like SetRawHeaders.
func SetRawHeader(key string, value string) Modifier {
	return func(r *http.Request) error {
		r.Header[key] = []string{value}
		return nil
	}
}

type Modifiers []Modifier

func (cg Modifiers) Apply(base *http.Request) error {
	for _, cm := range cg {
		if err := cm(base); err != nil {
			return err
		}
	}
	return nil
}
