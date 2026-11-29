package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/noderings/cli/internal/config"
)

func TestLiqoUpgradeArgsResetsThenReusesAndSetsImageTag(t *testing.T) {
	t.Parallel()
	u, err := NewLiqoUpgrade("", "", "/tmp/kubeconfig", "")
	if err != nil {
		t.Fatal(err)
	}
	if u.Chart != config.DefaultLiqoChartOCI {
		t.Fatalf("chart=%q", u.Chart)
	}
	if u.ChartVersion != config.DefaultLiqoChartVersion {
		t.Fatalf("chart version=%q", u.ChartVersion)
	}
	if u.ImageTag != config.DefaultLiqoVersion {
		t.Fatalf("image tag=%q", u.ImageTag)
	}
	if u.Timeout != defaultLiqoHelmTimeout {
		t.Fatalf("timeout=%q", u.Timeout)
	}
	args := LiqoUpgradeArgs(u)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		helmCmdUpgrade + " " + liqoHelmRelease + " " + config.DefaultLiqoChartOCI,
		helmFlagNamespace + " " + config.DefaultLiqoNamespace,
		helmFlagResetThenReuseValues,
		helmFlagSetString + " " + liqoHelmValueTag + "=" + config.DefaultLiqoVersion,
		helmFlagWait,
		helmFlagTimeout + " " + defaultLiqoHelmTimeout,
		helmFlagVersion + " " + config.DefaultLiqoChartVersion,
		helmFlagKubeconfig + " /tmp/kubeconfig",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	for _, forbidden := range []string{
		helmFlagInstall,
		helmFlagReuseValues,
		"--cluster-id",
		"statusSync",
		"TOKEN",
		"existingSecret",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("argv must not contain %q: %s", forbidden, joined)
		}
	}
	if strings.Contains(joined, liqoHelmValueTag+"="+config.DefaultLiqoChartVersion) {
		t.Fatalf("bare chart version must not be the image tag: %s", joined)
	}
}

func TestLiqoUpgradeArgsLocalChartOmitsVersion(t *testing.T) {
	t.Parallel()
	u, err := NewLiqoUpgrade("/tmp/liqo", "v0.0.0-deadbeef", "", "5m")
	if err != nil {
		t.Fatal(err)
	}
	if u.ChartVersion != "0.0.0-deadbeef" || u.ImageTag != "v0.0.0-deadbeef" {
		t.Fatalf("version=%q tag=%q", u.ChartVersion, u.ImageTag)
	}
	joined := strings.Join(LiqoUpgradeArgs(u), " ")
	if strings.Contains(joined, helmFlagVersion) {
		t.Fatalf("local chart must not pass %s: %s", helmFlagVersion, joined)
	}
	if !strings.Contains(joined, liqoHelmValueTag+"=v0.0.0-deadbeef") {
		t.Fatalf("missing image tag: %s", joined)
	}
	if u.Timeout != "5m" {
		t.Fatalf("timeout=%q", u.Timeout)
	}
}

func TestLiqoCRDDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, liqoCRDRelDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := LiqoCRDDir(root)
	if err != nil || got != dir {
		t.Fatalf("dir=%q err=%v", got, err)
	}
	if _, err := LiqoCRDDir(t.TempDir()); err == nil {
		t.Fatal("expected missing CRD directory to fail")
	}
}
