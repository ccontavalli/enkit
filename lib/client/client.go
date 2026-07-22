package client

import (
	"context"
	"errors"
	"github.com/ccontavalli/enkit/lib/cache"
	"github.com/ccontavalli/enkit/lib/client/ccontext"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/defcon"
	"github.com/ccontavalli/enkit/lib/config/identity"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/kflags/provider"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/logger/klog"
	loglifecycle "github.com/ccontavalli/enkit/lib/logger/lifecycle"
	"github.com/ccontavalli/enkit/lib/oauth/cookie"
	"github.com/ccontavalli/enkit/lib/progress"
	"log"
	"net/http"
	"time"
)

type AuthFlags struct {
	// The identity to use.
	*identity.IdentityFlags

	// Flags indicating how to connect to the authentication server.
	*ServerFlags
}

func DefaultAuthFlags() *AuthFlags {
	return &AuthFlags{
		IdentityFlags: identity.DefaultIdentityFlags(),
		ServerFlags:   DefaultServerFlags("auth", "Authentication server", ""),
	}
}

func (af *AuthFlags) Register(flags kflags.FlagSet, prefix string) *AuthFlags {
	af.IdentityFlags.Register(flags, prefix)
	af.ServerFlags.Register(flags, prefix)
	return af
}

type BaseFlags struct {
	*klog.Flags
	LogLifecycle *loglifecycle.Flags
	*AuthFlags
	*cache.Local
	*provider.ProviderFlags

	// Function capable of opening the config stores.
	// This is not controlled by command line, but useful for tests or
	// other libraries consuming BaseFlags.
	ConfigOpener config.Opener

	// The name used to build the paths to find config files or cached files.
	// For example, if ConfigName is "enkit", config files may be stored in "~/.config/enkit".
	// This name can be shared across multiple CLI tools needing the same configs.
	ConfigName string

	// The prefix to prepend to authentication cookies.
	// This is only useful if you have multiple organizations using different instance of enkit tools.
	CookiePrefix string

	// The name of the command, used in help strings and to load config customizations specific to the command.
	CommandName string

	// Avoid displaying progress bars.
	NoProgress bool

	// Allow to override the security token used, and identity.
	OverrideToken    string
	OverrideIdentity string

	// Logger object. Guaranteed to never be nil, and always be usable.
	Log *logger.Proxy

	logInitialized     bool
	logShutdownTimeout time.Duration
}

func DefaultBaseFlags(commandName, configName string) *BaseFlags {
	return &BaseFlags{
		ConfigOpener: defcon.Open,
		ConfigName:   configName,
		CommandName:  commandName,

		Flags:         klog.DefaultFlags(),
		LogLifecycle:  loglifecycle.DefaultFlags(),
		AuthFlags:     DefaultAuthFlags(),
		Local:         cache.NewLocal(configName),
		ProviderFlags: provider.DefaultProviderFlags(),

		Log: &logger.Proxy{Logger: logger.NewAccumulator()},
	}
}

// Use with kcobra.Run or similar functions to decoarete an IdentityError
// with the proper error message to guide the user through authentication.
//
// For example, use kcobra.Run(..., WithErrorHandler(
//
//	HandleIdentityError("run enkit login to log in")
//
// to make sure the user is told to use enkit login in case of identity
// related errors.
func (bf *BaseFlags) IdentityErrorHandler(message string) kflags.ErrorHandler {
	return func(err error) error {
		var ie *kflags.IdentityError
		if !errors.As(err, &ie) {
			return err
		}
		identity := bf.Identity()
		if identity == "" {
			identity, _, _ = bf.IdentityToken()
			if identity == "" {
				identity = "youruser@yourdomain.com"
			}
		}
		return kflags.NewStatusErrorf(100,
			"Attempting to use your credentials failed with:\n%w\n\nThis probably means that you just need to log in again with:\n\t%s %s",
			logger.NewIndentedError(err, "    (for debug only) "), message, identity)
	}
}

func (bf *BaseFlags) IdentityStore() (identity.IdentityStore, error) {
	bf.Log.Infof("Loading credentials from store '%s'", bf.ConfigName)
	id, err := identity.NewStore(bf.ConfigName, bf.ConfigOpener)
	if err != nil {
		return nil, kflags.NewIdentityError(err)
	}
	return id, nil
}

func (bf *BaseFlags) IdentityCookie() (string, *http.Cookie, error) {
	username, token, err := bf.IdentityToken()
	if err != nil {
		return "", nil, kflags.NewIdentityError(err)
	}

	return username, cookie.CredentialsCookie(bf.CookiePrefix, token), nil
}

func (bf *BaseFlags) IdentityToken() (string, string, error) {
	if bf.OverrideToken != "" || bf.OverrideIdentity != "" {
		if bf.OverrideIdentity == "" || bf.OverrideToken == "" {
			return "", "", kflags.NewUsageErrorf("if override-identity or override-token is specified, both need to be specified")
		}
		return bf.OverrideIdentity, bf.OverrideToken, nil
	}

	store, err := bf.IdentityStore()
	if err != nil {
		return "", "", err
	}

	identity := bf.Identity()
	username, token, err := store.Load(identity)
	if err != nil {
		bf.Log.Infof("Error loading credentials for '%s' - %s", bf.Printable(), err)
		return "", "", kflags.NewIdentityError(err)
	}
	bf.Log.Infof("Using credentials of '%s' for requested '%s'", username, bf.Printable())
	return username, token, nil
}

func (bf *BaseFlags) Register(set kflags.FlagSet, prefix string) *BaseFlags {
	bf.Flags.Register(set, prefix)
	if bf.LogLifecycle == nil {
		bf.LogLifecycle = loglifecycle.DefaultFlags()
	}
	bf.LogLifecycle.Register(set, prefix+"log-")
	bf.AuthFlags.Register(set, prefix)
	bf.Local.Register(set, prefix)
	bf.ProviderFlags.Register(set, prefix)

	set.StringVar(&bf.OverrideToken, prefix+"override-token", "", "Use this security token instead of loading one from disk")
	set.StringVar(&bf.OverrideIdentity, prefix+"override-identity", "", "Use this identity instead of loading one from disk")

	set.StringVar(&bf.CookiePrefix, prefix+"cookie-prefix", "", "Prefix to use in naming the authentication cookie. You should not normally need to change this")
	set.BoolVar(&bf.NoProgress, prefix+"no-progress", bf.NoProgress, "Disable progress bars")
	return bf
}

func (bf *BaseFlags) LoadFlagAssets(populator kflags.Populator, assets map[string][]byte) {
	populator(kflags.NewAssetAugmenter(bf.Log, bf.CommandName, assets))
}

func (bf *BaseFlags) Run(set kflags.FlagSet, populator kflags.Populator, run kflags.Runner) {
	shutdown := func() error {
		timeout := bf.logShutdownTimeout
		if timeout <= 0 {
			timeout = loglifecycle.DefaultFlags().ShutdownTimeout
			if bf.LogLifecycle != nil && bf.LogLifecycle.ShutdownTimeout > 0 {
				timeout = bf.LogLifecycle.ShutdownTimeout
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return bf.Log.Shutdown(ctx)
	}
	if finalizers, ok := set.(interface{ AddFinalizer(func() error) }); ok {
		finalizers.AddFinalizer(shutdown)
	} else {
		defer func() {
			if err := shutdown(); err != nil {
				log.Printf("could not shut down logger - %s", err)
			}
		}()
	}

	bf.Register(set, "")
	// At this point, all flags have the default value set from the .go files.
	// Change the defaults based on environment variables.
	if err := populator(kflags.NewEnvAugmenter()); err != nil {
		bf.Log.Infof("Setting default flags from environment failed with: %s", err)
	}

	// Now that we have (possibly) user chosen defaults, load the defaults
	// from the configured default provider.
	//
	// This will likely result in fetching the flags from https/astore.
	if err := bf.UpdateFlagDefaults(populator, ""); err != nil {
		bf.Log.Infof("Updating default flags for domain failed with: %s", err)
	}

	// Finally, run the command.
	run(set, bf.Log.Infof, bf.Init)
}

// Init initializes logging after all flags have been parsed.
//
// Run invokes Init automatically. Logging configuration remains fixed for the
// lifetime of the command, and calling Init more than once is an error.
func (bf *BaseFlags) Init() error {
	if bf.logInitialized {
		return errors.New("logging is already initialized")
	}
	bf.logInitialized = true
	if err := bf.LogLifecycle.Validate(); err != nil {
		return err
	}
	bf.logShutdownTimeout = bf.LogLifecycle.ShutdownTimeout

	var newlog logger.Logger
	newlog, err := klog.New(bf.CommandName, klog.FromFlags(bf.Flags))
	if err != nil {
		bf.Log.Infof("could not initialize logger - %s", err)
		newlog = &logger.DefaultLogger{Printer: log.Printf}
	}

	bf.Log.Replace(newlog)
	return err
}

// UpdateFlagDefaults updates flag defaults from an https/astore server. It does
// not reconfigure logging after Init has selected the command's logger.
func (bf *BaseFlags) UpdateFlagDefaults(populator kflags.Populator, domain string) error {
	// Try to load an authentication cookie before even trying.
	// This may just work based on env variables, or previously loaded defaults, but
	// it's optional - keep going if this fails.
	username, cookie, err := bf.IdentityCookie()
	if err != nil {
		bf.Log.Infof("could not retrieve authentication cookie - continuing without (error: %s)", err)
	}
	if domain == "" {
		_, domain = identity.SplitUsername(username, bf.Domain())
	}

	options := &provider.Options{
		Log:    bf.Log,
		Cookie: cookie,

		Cache: bf.Local,

		CommandName: bf.CommandName,
		Domain:      domain,
	}

	// Load the new flag defaults. Objects initialized from parsed command-line
	// flags retain their configuration for the lifetime of the command.
	if err := provider.SetFlagDefaults(populator, bf.ProviderFlags, options); err != nil {
		bf.Log.Infof("could not retrieve remote defaults - continuing without (error: %s)", err)
	}
	return nil
}

// Context() creates a new Context object.
func (bf *BaseFlags) Context() *ccontext.Context {
	context := ccontext.DefaultContext()

	context.Logger = bf.Log
	if bf.NoProgress {
		context.Progress = progress.NewDiscard
	} else {
		context.Progress = progress.NewBar
	}

	return context
}
