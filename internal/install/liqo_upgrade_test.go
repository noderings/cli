package install

import (
	"context"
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

func TestNewLiqoUpgradeRejectsHelmSetSeparators(t *testing.T) {
	t.Parallel()
	for _, version := range []string{
		"0.0.0-foo,clusterId=injected",
		"v0.0.0-foo,clusterId=injected",
		"0.0.0-foo=bar",
	} {
		if _, err := NewLiqoUpgrade("", version, "", ""); err == nil {
			t.Fatalf("version %q accepted", version)
		}
	}

	u := LiqoUpgrade{
		Chart:        "/tmp/liqo",
		ChartVersion: "0.0.0-ok",
		ImageTag:     "v0.0.0-ok,clusterId=injected",
		Release:      liqoHelmRelease,
		Namespace:    config.DefaultLiqoNamespace,
		Timeout:      defaultLiqoHelmTimeout,
	}
	if err := u.Validate(); err == nil {
		t.Fatal("image tag with a comma accepted")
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
	missing, err := LiqoCRDDir(t.TempDir())
	if err == nil || missing != "" || !strings.Contains(err.Error(), "CRD directory") {
		t.Fatalf("missing dir=%q err=%v", missing, err)
	}

	fileRoot := t.TempDir()
	crdFile := filepath.Join(fileRoot, liqoCRDRelDir)
	if err := os.MkdirAll(filepath.Dir(crdFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(crdFile, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LiqoCRDDir(fileRoot); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("file path err=%v", err)
	}
}

func TestLiqoUpgradeDryRunUsesExtractedChart(t *testing.T) {
	t.Parallel()
	u, err := NewLiqoUpgrade("", "", "/tmp/kubeconfig", "")
	if err != nil {
		t.Fatal(err)
	}
	out := LiqoUpgradeDryRun(u)
	if !strings.Contains(out, "helm pull "+config.DefaultLiqoChartOCI+" --version "+config.DefaultLiqoChartVersion+"\n") {
		t.Fatalf("missing pull: %s", out)
	}
	upgrade := out[strings.LastIndex(out, "helm upgrade "):]
	if strings.Contains(upgrade, helmFlagVersion) {
		t.Fatalf("extracted chart upgrade must not pass %s: %s", helmFlagVersion, upgrade)
	}
	if !strings.Contains(upgrade, liqoPulledChartPlaceholder) {
		t.Fatalf("upgrade must use the pulled chart: %s", upgrade)
	}
	if !strings.Contains(out, liqoPulledChartPlaceholder+"/"+liqoCRDRelDir) {
		t.Fatalf("CRDs must come from the pulled chart: %s", out)
	}
}

func TestUpgradeLiqoReleaseMissingReleaseDoesNotUpgrade(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	installFakeHelm(t, calls, "status")
	u, err := NewLiqoUpgrade("", "", "/tmp/kubeconfig", "1m")
	if err != nil {
		t.Fatal(err)
	}
	err = UpgradeLiqoRelease(context.Background(), u, nil)
	if err == nil || !strings.Contains(err.Error(), "no Liqo Helm release") {
		t.Fatalf("err=%v", err)
	}
	got, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), helmCmdUpgrade) {
		t.Fatalf("upgrade ran without a release: %s", got)
	}
}

func TestUpgradeLiqoReleaseUpgradesExtractedChart(t *testing.T) {
	chart := t.TempDir()
	if err := os.WriteFile(filepath.Join(chart, helmChartFile), []byte("apiVersion: v2\nname: liqo\nversion: 0.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(chart, liqoCRDRelDir), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	installFakeHelm(t, calls, "")
	u, err := NewLiqoUpgrade(chart, "", "/tmp/kubeconfig", "1m")
	if err != nil {
		t.Fatal(err)
	}
	if err := UpgradeLiqoRelease(context.Background(), u, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, helmCmdUpgrade+" "+liqoHelmRelease+" "+chart) {
		t.Fatalf("upgrade did not use the extracted chart: %s", text)
	}
	if strings.Contains(text, helmFlagVersion) {
		t.Fatalf("local upgrade passed %s: %s", helmFlagVersion, text)
	}
	if !strings.Contains(text, "kubectl apply") || !strings.Contains(text, filepath.Join(chart, liqoCRDRelDir)) {
		t.Fatalf("CRDs were not applied from the chart: %s", text)
	}
}

// installFakeHelm puts helm and kubectl on PATH. statusFail of "status" makes
// helm status report a missing release. An empty statusFail makes both succeed.
func installFakeHelm(t *testing.T, calls, statusFail string) {
	t.Helper()
	bin := t.TempDir()
	helm := "#!/bin/sh\nprintf '%s\\n' \"helm $*\" >> " + calls + "\n"
	if statusFail == "status" {
		helm += "if [ \"$1\" = status ]; then echo \"Error: release: not found\" >&2; exit 1; fi\n"
	}
	helm += "exit 0\n"
	kubectl := "#!/bin/sh\nprintf '%s\\n' \"kubectl $*\" >> " + calls + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "helm"), []byte(helm), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(kubectl), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
