package lifecycle

import (
	"flag"
	"testing"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/stretchr/testify/assert"
)

func TestFlagsUseCallerNamespace(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	DefaultFlags().Register(&kflags.GoFlagSet{FlagSet: set}, "")
	assert.NotNil(t, set.Lookup("shutdown-timeout"))
}

func TestFlagsValidateTimeout(t *testing.T) {
	flags := DefaultFlags()
	assert.NoError(t, flags.Validate())
	flags.ShutdownTimeout = 0
	assert.Error(t, flags.Validate())
}
