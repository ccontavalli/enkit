package console

import (
	"bytes"
	"context"
	"flag"
	"testing"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagsUseCallerNamespace(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	assert.NotNil(t, set.Lookup("level"))
	assert.NotNil(t, set.Lookup("quiet"))
	assert.Nil(t, set.Lookup("console-level"))
}

func TestFromFlagsFiltersBeforeFormatting(t *testing.T) {
	var output bytes.Buffer
	flags := DefaultFlags()
	flags.Level = "error"
	log, err := New("test", WithOutput(&output), FromFlags(flags))
	require.NoError(t, err)

	log.Infof("hidden")
	log.Errorf("visible")
	require.NoError(t, log.Shutdown(context.Background()))
	assert.NotContains(t, output.String(), "hidden")
	assert.Contains(t, output.String(), "visible")
}
