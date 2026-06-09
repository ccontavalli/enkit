package buildinfocli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/kflags/kcobra"
	buildinfopb "github.com/ccontavalli/enkit/lib/uiblocks/buildinfo/proto"
	uiblockcli "github.com/ccontavalli/enkit/lib/uiblocks/cli"
	"github.com/spf13/cobra"
)

type Flags = uiblockcli.Flags

func buildInfoClient(flags *Flags) (buildinfopb.BuildInfoServiceClient, error) {
	conn, err := flags.Connect()
	if err != nil {
		return nil, err
	}
	return buildinfopb.NewBuildInfoServiceClient(conn), nil
}

func NewCommand(flags *Flags) *cobra.Command {
	flags = uiblockcli.EnsureFlags(flags)
	cmd := newBaseCommand()
	flags.Register(&kcobra.FlagSet{FlagSet: cmd.PersistentFlags()}, "")
	addCommands(cmd, flags)
	return cmd
}

func NewSubcommand(flags *Flags) *cobra.Command {
	flags = uiblockcli.EnsureFlags(flags)
	cmd := newBaseCommand()
	addCommands(cmd, flags)
	return cmd
}

func newBaseCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "buildinfo",
		Short: "Inspect build metadata exposed by a running binary",
	}
}

func addCommands(cmd *cobra.Command, flags *Flags) {
	cmd.AddCommand(
		NewStatusCommand(flags),
		NewCompareCommand(flags),
	)
}

func NewStatusCommand(flags *Flags) *cobra.Command {
	jsonOut := false
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show build metadata",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			build, err := load(cmd, flags)
			if err != nil {
				return err
			}
			if jsonOut {
				return printJSON(cmd.OutOrStdout(), build)
			}
			printStatus(cmd.OutOrStdout(), build)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", jsonOut, "Print build metadata as JSON")
	return cmd
}

func NewCompareCommand(flags *Flags) *cobra.Command {
	frontendCommit := ""
	cmd := &cobra.Command{
		Use:   "compare --frontend-commit COMMIT",
		Short: "Compare frontend and backend build commits",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			if strings.TrimSpace(frontendCommit) == "" {
				return kflags.NewUsageErrorf("must specify --frontend-commit")
			}
			build, err := load(cmd, flags)
			if err != nil {
				return err
			}
			backendCommit := strings.TrimSpace(build.GetGitCommit())
			if backendCommit == "" {
				return fmt.Errorf("backend build commit is unavailable")
			}
			if backendCommit != strings.TrimSpace(frontendCommit) {
				return fmt.Errorf("build mismatch: frontend=%s backend=%s", strings.TrimSpace(frontendCommit), backendCommit)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "builds match: %s\n", backendCommit)
			return nil
		},
	}
	cmd.Flags().StringVar(&frontendCommit, "frontend-commit", frontendCommit, "Frontend commit to compare against the running backend")
	return cmd
}

func load(cmd *cobra.Command, flags *Flags) (*buildinfopb.BuildInfo, error) {
	client, err := buildInfoClient(flags)
	if err != nil {
		return nil, err
	}
	return client.GetBuildInfo(cmd.Context(), &buildinfopb.GetBuildInfoRequest{})
}

func printJSON(out io.Writer, build *buildinfopb.BuildInfo) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(build)
}

func printStatus(out io.Writer, build *buildinfopb.BuildInfo) {
	fmt.Fprintf(out, "git_commit: %s\n", build.GetGitCommit())
	fmt.Fprintf(out, "git_branch: %s\n", build.GetGitBranch())
	fmt.Fprintf(out, "git_dirty: %t\n", len(build.GetDirtyFiles()) > 0)
	fmt.Fprintf(out, "builder: %s\n", build.GetBuilder())
	fmt.Fprintf(out, "git_base_sha: %s\n", build.GetGitBaseSha())
	fmt.Fprintf(out, "git_base_distance: %d\n", build.GetGitBaseDistance())
	if build.GetBuildTimestampUnix() > 0 {
		fmt.Fprintf(out, "build_timestamp_unix: %d\n", build.GetBuildTimestampUnix())
	}
	if len(build.GetDirtyFiles()) > 0 {
		fmt.Fprintf(out, "dirty_files: %s\n", strings.Join(build.GetDirtyFiles(), ", "))
	}
}
