package runtimecli

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/kflags/kcobra"
	uiblockcli "github.com/ccontavalli/enkit/lib/uiblocks/cli"
	runtimepb "github.com/ccontavalli/enkit/lib/uiblocks/runtime/proto"
	"github.com/spf13/cobra"
)

type Flags = uiblockcli.Flags

func ParseCookie(value string) (*http.Cookie, error) {
	return uiblockcli.ParseCookie(value)
}

func runtimeClient(flags *Flags) (runtimepb.RuntimeDiagnosticsClient, error) {
	conn, err := flags.Connect()
	if err != nil {
		return nil, err
	}
	return runtimepb.NewRuntimeDiagnosticsClient(conn), nil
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

func NewDiagnosticsCommand(flags *Flags) *cobra.Command {
	cmd := NewCommand(flags)
	cmd.Use = "diagnostics"
	cmd.Aliases = []string{"diag"}
	return cmd
}

func NewDiagnosticsSubcommand(flags *Flags) *cobra.Command {
	cmd := NewSubcommand(flags)
	cmd.Use = "diagnostics"
	cmd.Aliases = []string{"diag"}
	return cmd
}

func newBaseCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime",
		Short: "Inspect a running Go process through the runtime diagnostics service",
	}
}

func addCommands(cmd *cobra.Command, flags *Flags) {
	cmd.AddCommand(
		NewStatusCommand(flags),
		NewGoroutinesCommand(flags),
		NewThreadsCommand(flags),
		NewChildrenCommand(flags),
	)
}

func NewStatusCommand(flags *Flags) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show runtime summary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			resp, err := load(cmd, flags, defaultRuntimeDiagnosticsRequest())
			if err != nil {
				return err
			}
			printStatus(cmd.OutOrStdout(), resp)
			return nil
		},
	}
}

func NewGoroutinesCommand(flags *Flags) *cobra.Command {
	request := defaultRuntimeDiagnosticsRequest()
	grouping := ""
	cmd := &cobra.Command{
		Use:   "goroutines",
		Short: "Show grouped goroutine stacks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			if cmd.Flags().Changed("grouping") {
				mode, err := parseGroupingMode(grouping)
				if err != nil {
					return err
				}
				request.GoroutineGroupingMode = mode
			}
			resp, err := load(cmd, flags, request)
			if err != nil {
				return err
			}
			printGoroutines(cmd.OutOrStdout(), resp.GetData().GetGoroutineGroups())
			printWarnings(cmd.OutOrStdout(), resp.GetWarnings())
			return nil
		},
	}
	cmd.Flags().Int32Var(&request.GoroutineGroupLimit, "goroutine-limit", request.GetGoroutineGroupLimit(), "Maximum goroutine rows to print after grouping and filtering")
	cmd.Flags().Int32Var(&request.GoroutineGroupLimit, "limit", request.GetGoroutineGroupLimit(), "Alias for --goroutine-limit")
	cmd.Flags().StringVar(&request.GoroutineRowFilter, "filter", request.GetGoroutineRowFilter(), "Substring filter applied to grouped goroutine rows before limiting")
	cmd.Flags().StringVar(&grouping, "grouping", grouping, "Grouping mode: top-function, stack, none")
	return cmd
}

func NewThreadsCommand(flags *Flags) *cobra.Command {
	request := defaultRuntimeDiagnosticsRequest()
	cmd := &cobra.Command{
		Use:   "threads",
		Short: "Show OS thread diagnostics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			resp, err := load(cmd, flags, request)
			if err != nil {
				return err
			}
			printThreads(cmd.OutOrStdout(), resp.GetData().GetThreads())
			printWarnings(cmd.OutOrStdout(), resp.GetWarnings())
			return nil
		},
	}
	cmd.Flags().Int32Var(&request.ThreadLimit, "thread-limit", request.GetThreadLimit(), "Maximum OS thread rows to print")
	return cmd
}

func NewChildrenCommand(flags *Flags) *cobra.Command {
	request := defaultRuntimeDiagnosticsRequest()
	cmd := &cobra.Command{
		Use:   "children",
		Short: "Show child process diagnostics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			resp, err := load(cmd, flags, request)
			if err != nil {
				return err
			}
			printChildren(cmd.OutOrStdout(), resp.GetData().GetChildProcesses())
			printWarnings(cmd.OutOrStdout(), resp.GetWarnings())
			return nil
		},
	}
	cmd.Flags().Int32Var(&request.ChildProcessLimit, "child-limit", request.GetChildProcessLimit(), "Maximum child process rows to print")
	return cmd
}

func defaultRuntimeDiagnosticsRequest() *runtimepb.GetRuntimeDiagnosticsRequest {
	return &runtimepb.GetRuntimeDiagnosticsRequest{}
}

func load(cmd *cobra.Command, flags *Flags, request *runtimepb.GetRuntimeDiagnosticsRequest) (*runtimepb.RuntimeDiagnosticsResponse, error) {
	client, err := runtimeClient(flags)
	if err != nil {
		return nil, err
	}
	return client.GetRuntimeDiagnostics(cmd.Context(), request)
}

func printStatus(out io.Writer, resp *runtimepb.RuntimeDiagnosticsResponse) {
	data := resp.GetData()
	goRuntime := data.GetGoRuntime()
	process := data.GetProcess()
	fmt.Fprintf(out, "collected_at_unix: %d\n", data.GetCollectedAtUnix())
	fmt.Fprintf(out, "pid: %d\n", process.GetPid())
	fmt.Fprintf(out, "ppid: %d\n", process.GetPpid())
	fmt.Fprintf(out, "executable: %s\n", process.GetExecutable())
	fmt.Fprintf(out, "uptime_seconds: %d\n", process.GetUptimeSeconds())
	fmt.Fprintf(out, "cpu_seconds: %.2f\n", process.GetCpuSeconds())
	fmt.Fprintf(out, "recent_cpu_percent: %.1f\n", process.GetRecentCpuPercent())
	fmt.Fprintf(out, "rss_bytes: %d\n", process.GetRssBytes())
	fmt.Fprintf(out, "open_fd_count: %d\n", process.GetOpenFdCount())
	fmt.Fprintf(out, "goroutines: %d\n", goRuntime.GetGoroutines())
	fmt.Fprintf(out, "gomaxprocs: %d\n", goRuntime.GetGomaxprocs())
	fmt.Fprintf(out, "threads: %d\n", process.GetThreadCount())
	printWarnings(out, resp.GetWarnings())
}

func printGoroutines(out io.Writer, groups []*runtimepb.RuntimeGoroutineGroup) {
	for _, group := range groups {
		fmt.Fprintf(out, "%d\t%s\t%s\n", group.GetCount(), group.GetState(), group.GetTopFunction())
		if sample := strings.TrimSpace(group.GetSampleStack()); sample != "" {
			fmt.Fprintf(out, "%s\n\n", sample)
		}
	}
}

func printWarnings(out io.Writer, warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintf(out, "warning: %s\n", warning)
	}
}

func printThreads(out io.Writer, threads []*runtimepb.RuntimeThread) {
	for _, thread := range threads {
		fmt.Fprintf(out, "%d\t%s\t%s\t%.2fs\t%s\n",
			thread.GetTid(),
			thread.GetName(),
			thread.GetState(),
			thread.GetCpuSeconds(),
			thread.GetWaitChannel(),
		)
	}
}

func printChildren(out io.Writer, children []*runtimepb.RuntimeChildProcess) {
	for _, child := range children {
		fmt.Fprintf(out, "%d\t%s\t%s\t%.2fs\t%s\n",
			child.GetPid(),
			child.GetName(),
			child.GetState(),
			child.GetCpuSeconds(),
			child.GetCommand(),
		)
	}
}

func parseGroupingMode(value string) (runtimepb.RuntimeGoroutineGroupingMode, error) {
	mode, ok := runtimepb.ParseGoroutineGroupingMode(value)
	if !ok {
		return runtimepb.RuntimeGoroutineGroupingMode_RUNTIME_GOROUTINE_GROUPING_MODE_UNSPECIFIED, kflags.NewUsageErrorf("invalid --grouping %q; valid values: top-function, stack, none", value)
	}
	return mode, nil
}
