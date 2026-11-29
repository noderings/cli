package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/noderings/cli/internal/config"
	"github.com/noderings/cli/internal/install"
	"github.com/noderings/cli/internal/logger"
)

const (
	flagLiqoChart        = "liqo-chart"
	flagLiqoChartVersion = "liqo-chart-version"
	flagLiqoTimeout      = "timeout"
)

var clusterLiqoCmd = &cobra.Command{
	Use:   "liqo",
	Short: "Manage the Liqo Helm release on this agent",
}

var clusterLiqoUpgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Upgrade the Liqo chart and images without re-peering",
	Long: `Upgrade the existing Liqo Helm release on this agent to the CLI-pinned build.

Reuses the cluster id, network CIDRs, and custom-resource list already stored
on the release. Applies the chart CRDs first, then runs helm upgrade with
--reset-then-reuse-values so new chart keys render. Does not uninstall Liqo,
change the cluster id, or ask for a hypervisor token.

Does not require NR_API_TOKEN or --org-id. Run on the agent VM.

The WireGuard gateway restarts. The peer can show Error for a short time and
then return to Connected. ` + fmt.Sprintf("This CLI pins chart %s and image %s.", config.DefaultLiqoChartVersion, config.DefaultLiqoVersion),
	Args: cobra.NoArgs,
	RunE: runClusterLiqoUpgrade,
}

func init() {
	clusterCmd.AddCommand(clusterLiqoCmd)
	clusterLiqoCmd.AddCommand(clusterLiqoUpgradeCmd)
	clusterLiqoUpgradeCmd.Flags().String(flagLiqoChart, "", "Local path or OCI ref for the Liqo chart (default: Harbor OCI pin)")
	clusterLiqoUpgradeCmd.Flags().String(flagLiqoChartVersion, "", "Helm chart version (image tag is the same value with a leading v)")
	clusterLiqoUpgradeCmd.Flags().String(flagLiqoTimeout, "", "Helm --wait timeout (default 10m)")
	clusterLiqoUpgradeCmd.Flags().Bool(flagDryRun, false, "Print the Helm upgrade and exit")
}

func runClusterLiqoUpgrade(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	cfgLoader := config.NewLoader()
	cfg, err := cfgLoader.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	log, err := logger.NewLogger(cfg.Logging.Level, cfg.Logging.File)
	if err != nil {
		return err
	}

	chart, err := cmd.Flags().GetString(flagLiqoChart)
	if err != nil {
		return err
	}
	chartVersion, err := cmd.Flags().GetString(flagLiqoChartVersion)
	if err != nil {
		return err
	}
	timeout, err := cmd.Flags().GetString(flagLiqoTimeout)
	if err != nil {
		return err
	}
	dryRun, err := cmd.Flags().GetBool(flagDryRun)
	if err != nil {
		return err
	}

	if _, err := install.EnsureCLIBinDir(); err != nil {
		log.Warnf("Could not add ~/.nr/bin to PATH: %v", err)
	}
	kubeconfig := install.EnsureReadableKubeconfig(ctx, "", log)
	u, err := install.NewLiqoUpgrade(chart, chartVersion, kubeconfig, timeout)
	if err != nil {
		return err
	}
	if dryRun {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "kubectl apply --server-side --force-conflicts -f <chart>/charts/liqo-crds/crds\nhelm %s\n", strings.Join(install.LiqoUpgradeArgs(u), " "))
		return err
	}
	log.Infof("Liqo upgrade target chart %s tag %s", u.ChartVersion, u.ImageTag)
	return install.UpgradeLiqoRelease(ctx, u, log)
}
