// Package blobcli provides reusable blob-store Cobra commands.
package blobcli

import (
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/ccontavalli/enkit/lib/kflags/kcobra"
	"github.com/spf13/cobra"
)

type Root struct {
	Command *cobra.Command
	Source  *StoreFlags
	Dest    *StoreFlags
	client  *http.Client
}

// NewCommand creates a standalone blob-store command tree.
func NewCommand() *cobra.Command {
	return newRoot(&cobra.Command{
		Use:           "blob",
		Short:         "Inspect, copy, and back up blob stores",
		SilenceUsage:  true,
		SilenceErrors: true,
	}).Command
}

// NewSubcommand creates the blob subtree used by enstore.
func NewSubcommand() *cobra.Command {
	return NewCommand()
}

// AddCommands registers blob-store operations on root.
func AddCommands(root *cobra.Command) {
	newRoot(root)
}

func newRoot(command *cobra.Command) *Root {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	root := &Root{
		Command: command,
		Source:  defaultStoreFlags(),
		Dest:    defaultStoreFlags(),
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           dialer.DialContext,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          32,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
				ExpectContinueTimeout: time.Second,
			},
			CheckRedirect: func(_ *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return fmt.Errorf("too many redirects")
				}
				return nil
			},
		},
	}
	flags := &kcobra.FlagSet{FlagSet: command.PersistentFlags()}
	root.Source.register(flags, "src-")
	root.Dest.register(flags, "dst-")
	command.AddCommand(
		newListCommand(root),
		newStatCommand(root),
		newGetCommand(root),
		newPutCommand(root),
		newDeleteCommand(root),
		newVerifyCommand(root),
		newBackupCommand(root),
		newRestoreCommand(root),
		newCopyCommand(root),
	)
	return root
}
