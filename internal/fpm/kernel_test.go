package fpm

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestValidKernelTarget(t *testing.T) {
	for _, ok := range []string{"all", "6.6.30_1", "5.15.150_2", "6.12.0-rc1_1"} {
		if !validKernelTarget(ok) {
			t.Errorf("expected %q to be accepted", ok)
		}
	}
	for _, bad := range []string{"", "-f", "../x", "6.6;rm", "linux6.6", "ALL", "6 6"} {
		if validKernelTarget(bad) {
			t.Errorf("expected %q to be rejected", bad)
		}
	}
}

func TestKernelCommandNeedsRoot(t *testing.T) {
	for args, want := range map[string]bool{"": false, "list": false, "current": false, "rm": true, "remove": true, "purge": true} {
		var in []string
		if args != "" {
			in = []string{args}
		}
		if got := kernelCommandNeedsRoot(in); got != want {
			t.Errorf("kernelCommandNeedsRoot(%v) = %v, want %v", in, got, want)
		}
	}
	if canonicalCommand("kernels") != "kernel" {
		t.Error("kernels should alias kernel")
	}
}

func fakeExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChooseElevatorPrefersYelenaSudoShim(t *testing.T) {
	root := t.TempDir()
	shimDir := filepath.Join(root, "yelena-aimg-abc123")
	binDir := filepath.Join(root, "bin")
	shim := fakeExecutable(t, shimDir, "sudo", "exit 0")
	fakeExecutable(t, binDir, "doas", "exit 0")
	fakeExecutable(t, binDir, "sudo", "exit 0")
	if !isYelenaSudoShim(shim) || isYelenaSudoShim(filepath.Join(binDir, "sudo")) {
		t.Fatal("shim detection is wrong")
	}
	t.Setenv("FPM_ELEVATOR", "")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+binDir)
	if got := chooseElevator(); got != "sudo" {
		t.Fatalf("with the Yelena shim first, chooseElevator = %q, want sudo", got)
	}
	t.Setenv("PATH", binDir)
	if got := chooseElevator(); got != "doas" {
		t.Fatalf("without the shim, doas is preferred, got %q", got)
	}
	t.Setenv("FPM_ELEVATOR", "sudo")
	if got := chooseElevator(); got != "sudo" {
		t.Fatalf("FPM_ELEVATOR=sudo ignored, got %q", got)
	}
}

func captureStdout(t *testing.T, fn func() int) (string, int) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = writer
	code := fn()
	_ = writer.Close()
	os.Stdout = previous
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(data), code
}

func fakeKernelTree(t *testing.T, versions ...string) string {
	t.Helper()
	root := t.TempDir()
	boot, modules := filepath.Join(root, "boot"), filepath.Join(root, "modules")
	for _, dir := range []string{boot, modules} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, version := range versions {
		for _, name := range []string{"vmlinuz-" + version, "initramfs-" + version + ".img", "config-" + version} {
			if err := os.WriteFile(filepath.Join(boot, name), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(modules, version), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldBoot, oldModules := kernelBootDir, kernelModulesDir
	kernelBootDir, kernelModulesDir = boot, modules
	t.Cleanup(func() { kernelBootDir, kernelModulesDir = oldBoot, oldModules })
	return root
}

func fakeKernelTools(t *testing.T, running string) string {
	t.Helper()
	dir := t.TempDir()
	fakeExecutable(t, dir, "uname", "echo "+running)
	fakeExecutable(t, dir, "xbps-query", `[ "$1" = -l ] && printf 'ii linux6.6-6.6.30_1 Linux kernel\nii linux6.12-6.12.1_1 Linux kernel\nii linux-6.12.1_1 meta\nii linux6.6-headers-6.6.30_1 headers\nii linux-firmware-20240101_1 fw\n'`)
	fakeExecutable(t, dir, "xbps-remove", `echo "$@" >> "$0.log"`)
	t.Setenv("PATH", dir)
	return dir
}

func TestKernelVersionLess(t *testing.T) {
	versions := []string{"6.12.1_1", "6.6.30_2", "6.6.30_1", "5.15.150_1"}
	sort.Slice(versions, func(i, j int) bool { return kernelVersionLess(versions[i], versions[j]) })
	want := []string{"5.15.150_1", "6.6.30_1", "6.6.30_2", "6.12.1_1"}
	if !reflect.DeepEqual(versions, want) {
		t.Fatalf("sorted = %v, want %v", versions, want)
	}
	if kernelPackageName("6.12.1_1") != "linux6.12" || kernelPackageName("x") != "" {
		t.Fatal("kernelPackageName is wrong")
	}
}

func TestListKernelEntriesWithoutVkpurge(t *testing.T) {
	fakeKernelTree(t, "6.1.90_1", "6.6.30_1", "6.12.1_1")
	fakeKernelTools(t, "6.12.1_1")
	entries, ok := listKernelEntries()
	if !ok {
		t.Fatal("inventory must not need vkpurge")
	}
	want := []kernelEntry{
		{Version: "6.1.90_1"},
		{Version: "6.6.30_1", Package: "linux6.6"},
		{Version: "6.12.1_1", Running: true, Package: "linux6.12"},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries = %+v, want %+v", entries, want)
	}
}

func TestPlutoKernelsStream(t *testing.T) {
	fakeKernelTree(t, "6.1.90_1", "6.4.9_1", "6.6.30_1")
	tools := fakeKernelTools(t, "6.6.30_1")
	fakeExecutable(t, tools, "vkpurge", `[ "$1" = list ] && { echo 6.1.90_1; exit 0; }
exit 2`)
	out, code := captureStdout(t, func() int { return runPluto([]string{"v2", "kernels"}) })
	if code != 0 {
		t.Fatalf("kernels returned %d: %s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("want managed leftover + running kernel + done, got %d lines: %s", len(lines), out)
	}
	var first, done struct {
		Signal  string         `json:"signal"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || first.Signal != "kernels.result" ||
		first.Payload["version"] != "6.1.90_1" || first.Payload["removable"] != true || first.Payload["running"] != false ||
		first.Payload["package"] != "" || first.Payload["leftover"] != true {
		t.Fatalf("bad first record: %s (%v)", lines[0], err)
	}
	if err := json.Unmarshal([]byte(lines[2]), &done); err != nil || done.Signal != "kernels.done" ||
		done.Payload["count"] != float64(2) || done.Payload["running"] != "6.6.30_1" {
		t.Fatalf("bad done record: %s (%v)", lines[2], err)
	}
	if strings.Contains(out, "6.4.9_1") {
		t.Fatalf("PLUTO must not expose a kernel absent from vkpurge list: %s", out)
	}
	if !strings.Contains(lines[1], `"running":true`) || !strings.Contains(lines[1], `"removable":false`) ||
		!strings.Contains(lines[1], `"package":"linux6.6"`) {
		t.Fatalf("running kernel must not be removable: %s", lines[1])
	}
}

func TestPlutoKernelsRejectsArgsAndMissingDirs(t *testing.T) {
	if _, code := captureStdout(t, func() int { return runPluto([]string{"v2", "kernels", "x"}) }); code != 2 {
		t.Fatalf("extra args should exit 2, got %d", code)
	}
	missing := filepath.Join(t.TempDir(), "none")
	oldBoot, oldModules := kernelBootDir, kernelModulesDir
	kernelBootDir, kernelModulesDir = missing, missing
	t.Cleanup(func() { kernelBootDir, kernelModulesDir = oldBoot, oldModules })
	out, code := captureStdout(t, func() int { return runPluto([]string{"v2", "kernels"}) })
	if code != 1 || !strings.Contains(out, "kernel_query_failed") {
		t.Fatalf("unreadable kernel dirs: code=%d out=%s", code, out)
	}
}

func TestRemoveKernelsOnlyThroughVkpurge(t *testing.T) {
	root := fakeKernelTree(t, "6.1.90_1", "6.6.30_1", "6.12.1_1")
	tools := fakeKernelTools(t, "6.12.1_1")
	removed := filepath.Join(root, "vkpurge-removed")
	t.Setenv("VKPURGE_REMOVED", removed)
	t.Setenv("KERNEL_BOOT_DIR", kernelBootDir)
	t.Setenv("KERNEL_MODULES_DIR", kernelModulesDir)
	fakeExecutable(t, tools, "vkpurge", `
if [ "$1" = list ]; then
  [ -f "$VKPURGE_REMOVED" ] || echo 6.1.90_1
  exit 0
fi
if [ "$1" = rm ] && [ "$2" = 6.1.90_1 ]; then
  : > "$VKPURGE_REMOVED"
  /bin/rm -f "$KERNEL_BOOT_DIR/vmlinuz-$2" "$KERNEL_BOOT_DIR/initramfs-$2.img" "$KERNEL_BOOT_DIR/config-$2"
  /bin/rm -rf "$KERNEL_MODULES_DIR/$2"
  exit 0
fi
exit 2`)
	yesFlag = true
	t.Cleanup(func() { yesFlag = false })

	out, _ := captureStdout(t, func() int { removeKernels([]string{"all"}); return 0 })
	if _, err := os.Stat(filepath.Join(kernelBootDir, "vmlinuz-6.1.90_1")); !os.IsNotExist(err) {
		t.Fatalf("vkpurge should remove its listed leftover; output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(kernelModulesDir, "6.1.90_1")); !os.IsNotExist(err) {
		t.Fatal("vkpurge should remove the leftover modules")
	}
	if _, err := os.Stat(filepath.Join(kernelBootDir, "vmlinuz-6.6.30_1")); err != nil {
		t.Fatal("all must not remove a package-owned kernel")
	}
	if _, err := os.Stat(filepath.Join(tools, "xbps-remove.log")); !os.IsNotExist(err) {
		t.Fatal("kernel removal must never invoke xbps-remove")
	}
	if _, err := os.Stat(filepath.Join(kernelBootDir, "vmlinuz-6.12.1_1")); err != nil {
		t.Fatal("the running kernel must never be removed")
	}
}

func TestRemoveKernelsSkipsVersionsNotListedByVkpurge(t *testing.T) {
	fakeKernelTree(t, "6.1.90_1")
	tools := fakeKernelTools(t, "6.12.1_1")
	fakeExecutable(t, tools, "vkpurge", `[ "$1" = list ] && exit 0
echo "$@" >> "$VKPURGE_CALL_LOG"
exit 0`)
	log := filepath.Join(t.TempDir(), "vkpurge.log")
	t.Setenv("VKPURGE_CALL_LOG", log)
	yesFlag = true
	t.Cleanup(func() { yesFlag = false })

	removeKernels([]string{"all"})
	if _, err := os.Stat(filepath.Join(kernelBootDir, "vmlinuz-6.1.90_1")); err != nil {
		t.Fatal("a disk-only leftover must remain untouched when vkpurge does not list it")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("FPM must not call vkpurge rm for a version absent from vkpurge list")
	}
}

func TestRemoveKernelsRequiresVkpurge(t *testing.T) {
	fakeKernelTree(t, "6.1.90_1")
	fakeKernelTools(t, "6.12.1_1")
	yesFlag = true
	t.Cleanup(func() { yesFlag = false })

	removeKernels([]string{"6.1.90_1"})
	if _, err := os.Stat(filepath.Join(kernelBootDir, "vmlinuz-6.1.90_1")); err != nil {
		t.Fatal("a kernel must remain untouched when vkpurge is unavailable")
	}
}

func TestListKernelsHidesVersionsNotManagedByVkpurge(t *testing.T) {
	fakeKernelTree(t, "6.1.90_1")
	tools := fakeKernelTools(t, "6.12.1_1")
	fakeExecutable(t, tools, "vkpurge", `[ "$1" = list ] && exit 0
exit 2`)
	out, _ := captureStdout(t, func() int { listKernels(); return 0 })
	if strings.Contains(out, "6.1.90_1") || strings.Contains(out, tr("lbl_kernel_removable")) {
		t.Fatalf("kernel not managed by vkpurge must not appear in the list: %s", out)
	}
}

func TestRemoveKernelsRejectsVkpurgeFalseSuccess(t *testing.T) {
	fakeKernelTree(t, "6.1.90_1")
	tools := fakeKernelTools(t, "6.12.1_1")
	fakeExecutable(t, tools, "vkpurge", `[ "$1" = list ] && { echo 6.1.90_1; exit 0; }
exit 0`)
	yesFlag = true
	t.Cleanup(func() { yesFlag = false })

	out, _ := captureStdout(t, func() int { removeKernels([]string{"6.1.90_1"}); return 0 })
	if strings.Contains(out, tr("ok_kernels_removed")) {
		t.Fatalf("FPM must not report success while the kernel remains: %s", out)
	}
	if _, err := os.Stat(filepath.Join(kernelBootDir, "vmlinuz-6.1.90_1")); err != nil {
		t.Fatal("the false-success vkpurge test must leave the disk inventory unchanged")
	}
}
