package downloader

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/khttp/krequest"
	"github.com/ccontavalli/enkit/lib/khttp/ktest"
	"github.com/ccontavalli/enkit/lib/khttp/protocol"
	"github.com/ccontavalli/enkit/lib/khttp/workpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistersRequestFlags(t *testing.T) {
	standard := flag.NewFlagSet("downloader", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: standard}, "app-")
	require.NotNil(t, standard.Lookup("app-download-http-header"))
	require.NotNil(t, standard.Lookup("app-download-http-cookie"))
}

// This is not actually testing anything in this library.
// It is just a smoke test invoking the protocol library.
func TestSimple(t *testing.T) {
	_, url, err := ktest.StartServer(ktest.HelloHandler)
	assert.Nil(t, err)

	data := ""
	err = protocol.Get(url, protocol.Read(protocol.String(&data)))
	assert.Nil(t, err)
	assert.Equal(t, "hello", data)
}

func TestFromFlagsAppliesRequestFlags(t *testing.T) {
	var header, cookie string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		header = req.Header.Get("X-Downloader")
		cookie = req.Header.Get("Cookie")
		_, _ = w.Write([]byte("hello"))
	}))
	defer server.Close()

	flags := DefaultFlags()
	flags.Request = &krequest.Flags{
		Headers: []string{"X-Downloader: configured"},
		Cookies: []string{"session=value"},
	}
	d, err := New(FromFlags(flags))
	require.NoError(t, err)
	var body string
	require.NoError(t, d.Get(server.URL, protocol.Read(protocol.String(&body)), workpool.ErrorIgnore))
	d.Wait()

	require.Equal(t, "hello", body)
	require.Equal(t, "configured", header)
	require.Equal(t, "session=value", cookie)
}

func TestFromFlagsRejectsInvalidRequestFlagsAtConstruction(t *testing.T) {
	flags := DefaultFlags()
	flags.Request.Headers = []string{"invalid"}

	d, err := New(FromFlags(flags))
	require.Error(t, err)
	require.Nil(t, d)
}

func TestParallel(t *testing.T) {
	_, url, err := ktest.StartServer(ktest.HelloHandler)
	assert.Nil(t, err)

	downloader, err := New(WithWorkpoolOptions(workpool.WithWorkers(2)))
	assert.Nil(t, err)

	results := make([]string, 10)
	for i := 0; i < 10; i++ {
		downloader.Get(url, protocol.Read(protocol.String(&results[i])), workpool.ErrorIgnore)
	}
	downloader.Wait()
	for i := 0; i < 10; i++ {
		assert.Equal(t, "hello", results[i])
	}
}
