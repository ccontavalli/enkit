package main

import (
	"context"
	blobcli "github.com/ccontavalli/enkit/lib/config/blob/cli"
	configcli "github.com/ccontavalli/enkit/lib/config/cli"
	"github.com/ccontavalli/enkit/lib/kflags/kcobra"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/logger/klog"
	loglifecycle "github.com/ccontavalli/enkit/lib/logger/lifecycle"
	"github.com/spf13/cobra"
	"time"
)

type commandState struct {
	log             *klog.Logger
	shutdownTimeout time.Duration
}

func newCommand() (*cobra.Command, *commandState) {
	state := &commandState{}
	root := &cobra.Command{
		Use:           "enstore",
		Short:         "Inspect, copy, and back up Enkit stores",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	logFlags := klog.DefaultFlags().Register(
		&kcobra.FlagSet{FlagSet: root.PersistentFlags()},
		"",
	)
	logLifecycle := loglifecycle.DefaultFlags().Register(
		&kcobra.FlagSet{FlagSet: root.PersistentFlags()},
		"log-",
	)
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if err := logLifecycle.Validate(); err != nil {
			return err
		}
		log, err := klog.New("enstore", klog.FromFlags(logFlags))
		if err != nil {
			return err
		}
		state.log = log
		state.shutdownTimeout = logLifecycle.ShutdownTimeout
		cmd.SetContext(logger.SetCtx(cmd.Context(), log))
		return nil
	}
	root.AddCommand(configcli.NewSubcommand(), blobcli.NewSubcommand())
	return root, state
}

func NewCommand() *cobra.Command {
	root, _ := newCommand()
	return root
}

func (s *commandState) shutdown() error {
	if s.log == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()
	return s.log.Shutdown(ctx)
}

func main() {
	cobra.EnablePrefixMatching = true
	root, state := newCommand()
	kcobra.Run(root, kcobra.WithFinalizer(state.shutdown))
}
