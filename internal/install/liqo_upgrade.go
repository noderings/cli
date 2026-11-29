package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/noderings/cli/internal/config"
)

const (
	liqoHelmRelease            = "liqo"
	liqoHelmValueTag           = "tag"
	liqoCRDRelDir              = "charts/liqo-crds/crds"
	liqoPulledChartPlaceholder = "<pulled-chart>"
	defaultLiqoHelmTimeout     = "10m"
	helmFlagWait               = "--wait"
	helmFlagTimeout            = "--timeout"
)

// LiqoUpgrade is an in-place Helm upgrade of an existing provider Liqo release.
// It reuses the cluster id, CIDRs, and custom-resource list already stored on the
// release. It does not install Liqo, rotate peering, or ask for a hypervisor token.
type LiqoUpgrade struct {
	Chart        string
	ChartVersion string
	ImageTag     string
	Release      string
	Namespace    string
	Kubeconfig   string
	Timeout      string
}

// NewLiqoUpgrade builds an upgrade from the CLI pin. An empty chart uses the Harbor
// OCI chart. chartVersion is the Helm chart version (leading v is stripped). The
// image tag always keeps the v prefix.
func NewLiqoUpgrade(chart, chartVersion, kubeconfig, timeout string) (LiqoUpgrade, error) {
	chart = strings.TrimSpace(chart)
	if chart == "" {
		chart = config.DefaultLiqoChartOCI
	}
	if strings.TrimSpace(timeout) == "" {
		timeout = defaultLiqoHelmTimeout
	}
	u := LiqoUpgrade{
		Chart:        chart,
		ChartVersion: liqoChartVersion(chartVersion),
		ImageTag:     liqoImageTag(chartVersion),
		Release:      liqoHelmRelease,
		Namespace:    config.DefaultLiqoNamespace,
		Kubeconfig:   strings.TrimSpace(kubeconfig),
		Timeout:      strings.TrimSpace(timeout),
	}
	return u, u.Validate()
}

func (u LiqoUpgrade) Validate() error {
	if strings.TrimSpace(u.Chart) == "" {
		return fmt.Errorf("liqo chart is required")
	}
	if strings.TrimSpace(u.ImageTag) == "" {
		return fmt.Errorf("liqo image tag is required")
	}
	if strings.TrimSpace(u.Release) == "" || strings.TrimSpace(u.Namespace) == "" {
		return fmt.Errorf("liqo release and namespace are required")
	}
	if strings.TrimSpace(u.Timeout) == "" {
		return fmt.Errorf("liqo upgrade timeout is required")
	}
	if isOCIRef(u.Chart) && strings.TrimSpace(u.ChartVersion) == "" {
		return fmt.Errorf("liqo chart version is required for an OCI chart")
	}
	// Helm splits one --set-string value on commas, so a comma in the tag can
	// inject another key=value pair. Reject the separators before argv is built.
	if err := rejectHelmSetSeparators("liqo chart version", u.ChartVersion); err != nil {
		return err
	}
	if err := rejectHelmSetSeparators("liqo image tag", u.ImageTag); err != nil {
		return err
	}
	return nil
}

func rejectHelmSetSeparators(field, value string) error {
	if strings.ContainsAny(value, ",=") {
		return fmt.Errorf("%s %q must not contain ',' or '='", field, value)
	}
	return nil
}

// LiqoUpgradeArgs is the helm argv for the in-place upgrade.
// --reset-then-reuse-values keeps the cluster id and provider values while
// picking up chart keys added since the previous release. --reuse-values alone
// leaves those keys nil and the new chart fails to render.
// This is helm upgrade without --install: a missing release must fail closed.
func LiqoUpgradeArgs(u LiqoUpgrade) []string {
	args := []string{
		helmCmdUpgrade, u.Release, u.Chart,
		helmFlagNamespace, u.Namespace,
		helmFlagResetThenReuseValues,
		helmFlagSetString, liqoHelmValueTag + "=" + u.ImageTag,
		helmFlagWait,
		helmFlagTimeout, u.Timeout,
	}
	args = appendOCIChartVersion(args, u.Chart, u.ChartVersion)
	return withKubeconfig(u.Kubeconfig, args)
}

// LiqoCRDDir is the chart directory of Liqo CRD manifests. Helm does not upgrade
// CRDs from a subchart on upgrade, and the new chart writes statusSync.
func LiqoCRDDir(chartPath string) (string, error) {
	dir := filepath.Join(chartPath, liqoCRDRelDir)
	st, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("liqo chart %s CRD directory %s: %w", chartPath, dir, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("liqo chart %s CRD path %s is not a directory", chartPath, dir)
	}
	return dir, nil
}

// LiqoUpgradeDryRun is the command sequence UpgradeLiqoRelease runs.
// An OCI chart is pulled first. Helm then upgrades that extracted chart, so the
// upgrade argv has no --version.
func LiqoUpgradeDryRun(u LiqoUpgrade) string {
	chartPath := u.Chart
	var b strings.Builder
	if isOCIRef(u.Chart) {
		fmt.Fprintf(&b, "helm pull %s --version %s\n", u.Chart, u.ChartVersion)
		chartPath = liqoPulledChartPlaceholder
	}
	fmt.Fprintf(&b, "kubectl apply --server-side --force-conflicts -f %s/%s\n", chartPath, liqoCRDRelDir)
	fmt.Fprintf(&b, "helm %s\n", strings.Join(liqoExecutedUpgradeArgs(u, chartPath), " "))
	return b.String()
}

func liqoExecutedUpgradeArgs(u LiqoUpgrade, chartPath string) []string {
	run := u
	run.Chart = chartPath
	return LiqoUpgradeArgs(run)
}

// UpgradeLiqoRelease applies the chart CRDs, then upgrades the existing release.
func UpgradeLiqoRelease(ctx context.Context, u LiqoUpgrade, logger Logger) error {
	if logger == nil {
		logger = noopLogger{}
	}
	if err := u.Validate(); err != nil {
		return err
	}
	ok, err := helmReleaseExists(ctx, u.Kubeconfig, u.Release, u.Namespace)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no Liqo Helm release %s in namespace %s. Install with nr cluster register", u.Release, u.Namespace)
	}

	chartPath, cleanup, err := resolveLiqoChart(ctx, u, logger)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	crdDir, err := LiqoCRDDir(chartPath)
	if err != nil {
		return err
	}
	logger.Infof("Applying Liqo CRDs from %s", crdDir)
	if err := runCmd(ctx, binKubectl, withKubeconfig(u.Kubeconfig, []string{
		kubectlCmdApply, kubectlFlagServerSide, kubectlFlagForceConflicts,
		kubectlFlagFilename, crdDir,
	})...); err != nil {
		return fmt.Errorf("apply liqo CRDs: %w", err)
	}

	args := liqoExecutedUpgradeArgs(u, chartPath)
	logger.Infof("Upgrading Liqo chart %s tag=%s (reusing the existing cluster id)...", u.ChartVersion, u.ImageTag)
	if err := runCmd(ctx, binHelm, args...); err != nil {
		return fmt.Errorf("helm upgrade: %w", err)
	}
	logger.Infof("✓ Liqo chart %s / image %s", u.ChartVersion, u.ImageTag)
	return nil
}

func resolveLiqoChart(ctx context.Context, u LiqoUpgrade, logger Logger) (string, func(), error) {
	if !isOCIRef(u.Chart) {
		if _, err := os.Stat(filepath.Join(u.Chart, helmChartFile)); err != nil {
			return "", nil, fmt.Errorf("liqo chart %s: %w", u.Chart, err)
		}
		return u.Chart, nil, nil
	}
	mgr := NewLiqoManager(nil, nil, &LiqoConfig{
		ChartOCI:     u.Chart,
		ChartVersion: u.ChartVersion,
	}, logger)
	return mgr.prepareLocalChart(ctx)
}

func liqoChartVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return config.DefaultLiqoChartVersion
	}
	return strings.TrimPrefix(version, "v")
}

func liqoImageTag(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return config.DefaultLiqoVersion
	}
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}
