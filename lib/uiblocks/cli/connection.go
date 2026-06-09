package uiblockcli

import (
	"net/http"
	"strings"

	"github.com/ccontavalli/enkit/lib/client"
	"github.com/ccontavalli/enkit/lib/kflags"
	"google.golang.org/grpc"
)

type Flags struct {
	Server        string
	AllowInsecure bool
	Cookie        string
}

func (fl *Flags) Register(set kflags.FlagSet, prefix string) *Flags {
	set.StringVar(&fl.Server, prefix+"server", fl.Server, "Uiblock gRPC or gRPC-Web endpoint")
	set.BoolVar(&fl.AllowInsecure, prefix+"allow-insecure", fl.AllowInsecure, "Allow insecure TLS when connecting to the uiblock endpoint")
	set.StringVar(&fl.Cookie, prefix+"cookie", fl.Cookie, "Cookie to send with uiblock requests, formatted as name=value")
	return fl
}

func (fl *Flags) Connect() (grpc.ClientConnInterface, error) {
	if strings.TrimSpace(fl.Server) == "" {
		return nil, kflags.NewUsageErrorf("must specify --server")
	}
	mods := []client.GwcOrGrpcOptions{}
	if fl.AllowInsecure {
		mods = append(mods, client.WithInsecure())
	}
	if strings.TrimSpace(fl.Cookie) != "" {
		cookie, err := ParseCookie(fl.Cookie)
		if err != nil {
			return nil, err
		}
		mods = append(mods, client.WithCookie(cookie))
	}
	return client.Connect(fl.Server, mods...)
}

func ParseCookie(value string) (*http.Cookie, error) {
	name, cookieValue, found := strings.Cut(value, "=")
	name = strings.TrimSpace(name)
	if !found || name == "" {
		return nil, kflags.NewUsageErrorf("--cookie must be formatted as name=value")
	}
	return &http.Cookie{Name: name, Value: cookieValue}, nil
}

func EnsureFlags(flags *Flags) *Flags {
	if flags == nil {
		return &Flags{}
	}
	return flags
}
