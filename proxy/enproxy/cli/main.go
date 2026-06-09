package main

import (
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"

	"github.com/ccontavalli/enkit/lib/client"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/marshal"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/kflags/kcobra"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/ccontavalli/enkit/lib/srand"
	runtimecli "github.com/ccontavalli/enkit/lib/uiblocks/runtime/cli"
	"github.com/ccontavalli/enkit/proxy/enproxy"
	controlpb "github.com/ccontavalli/enkit/proxy/enproxy/proto"
	"github.com/spf13/cobra"
)

const legacyConfigMessage = "selected config uses the legacy enproxy format; run `enproxyctl config update` first"

func rejectLegacyConfig() error {
	return kflags.NewUsageErrorf(legacyConfigMessage)
}

func currentConfigOrRejectLegacy(binding config.Binding, normalizer *enproxy.ConfigNormalizer) (enproxy.Config, enproxy.Warnings, error) {
	current, warnings, err := normalizer.ParseConfigBinding(binding)
	if err == nil {
		return current, warnings, nil
	}

	var legacy legacyConfig
	if legacyErr := binding.Unmarshal(&legacy); legacyErr == nil && legacy.looksLegacy() {
		return enproxy.Config{}, nil, rejectLegacyConfig()
	}
	return enproxy.Config{}, nil, err
}

func loadLegacyConfig(binding config.Binding, relayHost string) (legacyConfig, error) {
	var legacy legacyConfig
	if err := binding.Unmarshal(&legacy); err == nil && legacy.looksLegacy() {
		upgraded, err := legacy.upgrade(relayHost)
		if err != nil {
			return legacyConfig{}, err
		}
		if _, _, err := (&upgraded).Parse(); err != nil {
			return legacyConfig{}, err
		}
		return legacy, nil
	}

	if _, _, err := enproxy.ParseConfigBinding(binding, relayHost); err == nil {
		return legacyConfig{}, kflags.NewUsageErrorf("selected config is already in the current enproxy format")
	}

	if err := binding.Unmarshal(&legacy); err != nil {
		return legacyConfig{}, err
	}
	return legacyConfig{}, kflags.NewUsageErrorf("selected config is not in the legacy enproxy format")
}

func printWarnings(out io.Writer, warnings enproxy.Warnings) {
	for _, warning := range warnings {
		_, _ = fmt.Fprintln(out, warning)
	}
}

func loadableCurrentConfig(rng *rand.Rand, flags *enproxy.Flags, current enproxy.Config) error {
	mods, err := enproxy.RuntimeModifiersFromFlags(flags)
	if err != nil {
		return err
	}
	mods = append(mods, enproxy.WithConfig(current), enproxy.WithLogging(logger.Nil))
	ep, err := enproxy.New(rng, mods...)
	if err != nil {
		return err
	}
	return ep.Close()
}

func NewConfigCheckCommand(rng *rand.Rand, flags *enproxy.Flags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Validate the selected enproxy config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			normalizer, err := enproxy.NewConfigNormalizer(
				strings.TrimSpace(flags.Nassh.RelayHost),
				flags.DisabledAuthentication,
				flags.UnsafeIgnoreAuthentication,
			)
			if err != nil {
				return err
			}

			workspace, store, binding, _, err := enproxy.OpenConfigBinding(rng, flags)
			if err != nil {
				return err
			}
			defer workspace.Close()
			defer store.Close()

			current, warnings, err := currentConfigOrRejectLegacy(binding, normalizer)
			if err != nil {
				if err.Error() == legacyConfigMessage {
					return err
				}
				return fmt.Errorf("selected config is not loadable: %w", err)
			}
			printWarnings(cmd.ErrOrStderr(), warnings)
			if err := loadableCurrentConfig(rng, flags, current); err != nil {
				return fmt.Errorf("selected config is not loadable: %w", err)
			}
			return nil
		},
	}
	return cmd
}

func NewConfigPrintCommand(rng *rand.Rand, flags *enproxy.Flags) *cobra.Command {
	format := "yaml"
	cmd := &cobra.Command{
		Use:   "print",
		Short: "Print the selected effective enproxy config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			normalizer, err := enproxy.NewConfigNormalizer(
				strings.TrimSpace(flags.Nassh.RelayHost),
				flags.DisabledAuthentication,
				flags.UnsafeIgnoreAuthentication,
			)
			if err != nil {
				return err
			}

			workspace, store, binding, _, err := enproxy.OpenConfigBinding(rng, flags)
			if err != nil {
				return err
			}
			defer workspace.Close()
			defer store.Close()

			current, warnings, err := currentConfigOrRejectLegacy(binding, normalizer)
			if err != nil {
				return err
			}
			printWarnings(cmd.ErrOrStderr(), warnings)

			marshaller := marshal.ByFormat(format)
			if marshaller == nil {
				return kflags.NewUsageErrorf("unknown output format %q", format)
			}
			data, err := marshaller.Marshal(current)
			if err != nil {
				return err
			}
			if _, err := cmd.OutOrStdout().Write(data); err != nil {
				return err
			}
			if len(data) == 0 || data[len(data)-1] != '\n' {
				_, err = fmt.Fprintln(cmd.OutOrStdout())
			}
			return err
		},
	}
	cmd.Flags().StringVar(&format, "format", format, "Output format to use: yaml, json, or toml")
	return cmd
}

func NewConfigUpdateCommand(rng *rand.Rand, flags *enproxy.Flags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Rewrite a legacy enproxy config into the current format",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			workspace, store, binding, _, err := enproxy.OpenConfigBinding(rng, flags)
			if err != nil {
				return err
			}
			defer workspace.Close()
			defer store.Close()

			relayHost := strings.TrimSpace(flags.Nassh.RelayHost)
			legacy, err := loadLegacyConfig(binding, relayHost)
			if err != nil {
				return err
			}
			upgraded, err := legacy.upgrade(relayHost)
			if err != nil {
				return err
			}
			if err := binding.Marshal(upgraded); err != nil {
				return fmt.Errorf("failed to update config: %w", err)
			}
			return nil
		},
	}
	return cmd
}

func NewConfigCommand(rng *rand.Rand, flags *enproxy.Flags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Query and rewrite enproxy configuration",
	}
	cmd.AddCommand(
		NewConfigCheckCommand(rng, flags),
		NewConfigPrintCommand(rng, flags),
		NewConfigUpdateCommand(rng, flags),
	)
	return cmd
}

func controlClient(flags *runtimecli.Flags) (controlpb.EnproxyControlClient, error) {
	if strings.TrimSpace(flags.Server) == "" {
		return nil, kflags.NewUsageErrorf("must specify --server")
	}
	mods := []client.GwcOrGrpcOptions{}
	if flags.AllowInsecure {
		mods = append(mods, client.WithInsecure())
	}
	if strings.TrimSpace(flags.Cookie) != "" {
		cookie, err := runtimecli.ParseCookie(flags.Cookie)
		if err != nil {
			return nil, err
		}
		mods = append(mods, client.WithCookie(cookie))
	}
	conn, err := client.Connect(flags.Server, mods...)
	if err != nil {
		return nil, err
	}
	return controlpb.NewEnproxyControlClient(conn), nil
}

func printActiveConfig(out io.Writer, active *controlpb.GetActiveConfigResponse) {
	fmt.Fprintf(out, "applied_generation: %d\n", active.GetAppliedGeneration())
	fmt.Fprintf(out, "applied_at_unix: %d\n", active.GetAppliedAtUnixSeconds())
	if strings.TrimSpace(active.GetConfigStore()) == "" {
		fmt.Fprintln(out, "config_store: not configured")
	} else {
		fmt.Fprintf(out, "config_store: %s\n", active.GetConfigStore())
	}
	for _, warning := range active.GetWarnings() {
		fmt.Fprintf(out, "warning: %s\n", warning)
	}
}

func NewRuntimeStatusCommand(flags *runtimecli.Flags) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show runtime enproxy status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			client, err := controlClient(flags)
			if err != nil {
				return err
			}
			resp, err := client.GetActiveConfig(cmd.Context(), &controlpb.GetActiveConfigRequest{})
			if err != nil {
				return err
			}
			printActiveConfig(cmd.OutOrStdout(), resp)
			return nil
		},
	}
}

func NewRuntimeReloadCommand(flags *runtimecli.Flags) *cobra.Command {
	return &cobra.Command{
		Use:   "reload",
		Short: "Reload enproxy config from its configured store",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			client, err := controlClient(flags)
			if err != nil {
				return err
			}
			resp, err := client.ReadAndApplyConfig(cmd.Context(), &controlpb.ReadAndApplyConfigRequest{})
			if err != nil {
				return err
			}
			printActiveConfig(cmd.OutOrStdout(), resp)
			return nil
		},
	}
}

func runtimeFormatFromPath(pathValue, explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.ToLower(strings.TrimSpace(explicit))
	}
	ext := strings.TrimPrefix(filepath.Ext(pathValue), ".")
	if ext == "yml" {
		return "yaml"
	}
	if ext != "" {
		return strings.ToLower(ext)
	}
	return "yaml"
}

func NewRuntimeConfigPrintCommand(flags *runtimecli.Flags) *cobra.Command {
	format := "yaml"
	cmd := &cobra.Command{
		Use:   "print",
		Short: "Print the effective runtime config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			client, err := controlClient(flags)
			if err != nil {
				return err
			}
			resp, err := client.GetActiveConfig(cmd.Context(), &controlpb.GetActiveConfigRequest{Format: format})
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), resp.GetConfigText())
			return err
		},
	}
	cmd.Flags().StringVar(&format, "format", format, "Output format: yaml, json, or toml")
	return cmd
}

func NewRuntimeConfigValidateCommand(flags *runtimecli.Flags) *cobra.Command {
	format := ""
	cmd := &cobra.Command{
		Use:   "validate --file CONFIG",
		Short: "Validate config text through the runtime control service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = args
			file, err := cmd.Flags().GetString("file")
			if err != nil {
				return err
			}
			if strings.TrimSpace(file) == "" {
				return kflags.NewUsageErrorf("must specify --file")
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			client, err := controlClient(flags)
			if err != nil {
				return err
			}
			resp, err := client.ValidateConfig(cmd.Context(), &controlpb.ValidateConfigRequest{
				Format:     runtimeFormatFromPath(file, format),
				ConfigText: string(data),
			})
			if err != nil {
				return err
			}
			for _, warning := range resp.GetWarnings() {
				fmt.Fprintf(cmd.ErrOrStderr(), "%s\n", warning)
			}
			if !resp.GetValid() {
				return fmt.Errorf("invalid config: %s", resp.GetError())
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Config: OK")
			return nil
		},
	}
	cmd.Flags().String("file", "", "Config file to validate")
	cmd.Flags().StringVar(&format, "format", format, "Input format override: yaml, json, or toml")
	return cmd
}

func NewRuntimeConfigCommand(flags *runtimecli.Flags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and validate runtime enproxy configuration",
	}
	cmd.AddCommand(
		NewRuntimeConfigPrintCommand(flags),
		NewRuntimeConfigValidateCommand(flags),
	)
	return cmd
}

func NewRuntimeCommand() *cobra.Command {
	flags := &runtimecli.Flags{}
	cmd := &cobra.Command{
		Use:   "runtime",
		Short: "Control a running enproxy through its mounted management API",
	}
	flags.Register(&kcobra.FlagSet{FlagSet: cmd.PersistentFlags()}, "")
	cmd.AddCommand(
		NewRuntimeStatusCommand(flags),
		NewRuntimeReloadCommand(flags),
		NewRuntimeConfigCommand(flags),
		runtimecli.NewDiagnosticsSubcommand(flags),
	)
	return cmd
}

func NewRoot(rng *rand.Rand) *cobra.Command {
	root := &cobra.Command{
		Use:           "enproxyctl",
		Short:         "Command-line tool for inspecting and managing enproxy",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	flags := enproxy.DefaultFlags().Register(&kcobra.FlagSet{FlagSet: root.PersistentFlags()}, "")
	root.AddCommand(NewConfigCommand(rng, flags), NewRuntimeCommand())
	return root
}

func main() {
	cobra.EnablePrefixMatching = true
	kcobra.Run(NewRoot(rand.New(srand.Source)))
}
