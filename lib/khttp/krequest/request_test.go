package krequest

import (
	"errors"
	"flag"
	"net/http"
	"testing"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/stretchr/testify/require"
)

func TestSetHeadersUsesSuppliedCollection(t *testing.T) {
	headers := http.Header{"X-Original": {"one"}}
	req, err := http.NewRequest(http.MethodGet, "http://example.test", nil)
	require.NoError(t, err)
	req.Header.Set("X-Replaced", "old")

	require.NoError(t, SetHeaders(headers)(req))
	headers.Set("X-Added-Later", "two")

	require.Equal(t, "one", req.Header.Get("X-Original"))
	require.Equal(t, "two", req.Header.Get("X-Added-Later"))
	require.Empty(t, req.Header.Get("X-Replaced"))
}

func TestRequestFlags(t *testing.T) {
	flags := &Flags{
		Headers: []string{
			"X-Test: one",
			"x-test: two:three",
			"X-Empty:",
			"Host: first.example",
			"host: final.example",
		},
		Cookies: []string{"first=one", "token=a=b"},
	}
	mods, err := FromFlags(flags)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodGet, "http://example.test", nil)
	require.NoError(t, err)

	require.NoError(t, mods.Apply(req))
	require.Equal(t, []string{"one", "two:three"}, req.Header.Values("X-Test"))
	require.Contains(t, req.Header, "X-Empty")
	require.Equal(t, "", req.Header.Get("X-Empty"))
	require.Equal(t, "final.example", req.Host)
	require.Equal(t, "first=one; token=a=b", req.Header.Get("Cookie"))
}

func TestRequestFlagsRegisterRepeatableFlags(t *testing.T) {
	standard := flag.NewFlagSet("request", flag.ContinueOnError)
	flags := DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: standard}, "test-")
	require.NoError(t, standard.Parse([]string{
		"--test-http-header=X-One: first",
		"--test-http-header=X-One: second",
		"--test-http-cookie=one=first",
		"--test-http-cookie=two=second",
	}))
	require.Equal(t, []string{"X-One: first", "X-One: second"}, flags.Headers)
	require.Equal(t, []string{"one=first", "two=second"}, flags.Cookies)
}

func TestRequestFlagsRejectInvalidValues(t *testing.T) {
	tests := []Flags{
		{Headers: []string{"missing-colon"}},
		{Cookies: []string{"missing-equals"}},
	}
	for _, flags := range tests {
		_, err := FromFlags(&flags)
		require.Error(t, err)
		var usage *kflags.UsageError
		require.True(t, errors.As(err, &usage))
	}
}

func TestRequestFlagsDoNotValidateCookies(t *testing.T) {
	mods, err := FromFlags(&Flags{Cookies: []string{
		"bad name=value",
		"name=bad;value",
	}})
	require.NoError(t, err)
	require.Len(t, mods, 2)
}

func TestRequestFlagsDoNotValidateHeaders(t *testing.T) {
	mods, err := FromFlags(&Flags{Headers: []string{
		"bad header: value",
		"X-Test: value\r\ninjected",
	}})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodGet, "http://example.test", nil)
	require.NoError(t, err)
	require.NoError(t, mods.Apply(req))
	require.Equal(t, "value", req.Header.Get("bad header"))
	require.Equal(t, "value\r\ninjected", req.Header.Get("X-Test"))
}

func TestNilRequestFlags(t *testing.T) {
	mods, err := FromFlags(nil)
	require.NoError(t, err)
	require.Empty(t, mods)
}
