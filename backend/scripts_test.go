package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// buildFixtureTgz writes a valid tarball shaped like the Ookla archive
// (speedtest, speedtest.md, speedtest.5). Its SHA256 is not the pinned
// value, which is what the installer must reject.
func buildFixtureTgz(t *testing.T, path string) {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	defer func() { _ = f.Close() }()

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"speedtest", "speedtest.md", "speedtest.5"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: 4}); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write([]byte("test")); err != nil {
			t.Fatalf("write tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
}

// TestInstallSpeedtestRejectsAWrongChecksum is the regression guard for the
// installer's checksum step: a download whose SHA256 does not match the
// pinned value must abort BEFORE the code is unpacked and installed.
//
// The test runs the real script with a stub wget that serves a valid
// tarball (so unpacking would succeed) and a stub mv that records the call.
// Removing the sha256sum check therefore lets the installer proceed to mv
// and the test fails.
func TestInstallSpeedtestRejectsAWrongChecksum(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the installer is a POSIX shell script")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not available")
	}

	script, err := filepath.Abs(filepath.Join("..", "scripts", "install-speedtest.sh"))
	if err != nil {
		t.Fatalf("resolve script path: %v", err)
	}

	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.tgz")
	buildFixtureTgz(t, fixture)

	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}

	// wget -O <out> <url>  ->  copy the fixture to <out>
	wget := filepath.Join(bin, "wget")
	wgetBody := "#!/bin/sh\nout=\nwhile [ $# -gt 0 ]; do\n" +
		"  case \"$1\" in\n" +
		"    -O) out=\"$2\"; shift 2 ;;\n" +
		"    *) shift ;;\n" +
		"  esac\n" +
		"done\n" +
		"exec cp \"$FIXTURE\" \"$out\"\n"
	if err := os.WriteFile(wget, []byte(wgetBody), 0o755); err != nil {
		t.Fatalf("write wget stub: %v", err)
	}

	// uname -m  ->  a pinned architecture, so the host's architecture (and
	// its absence from the pin table) cannot decide the test's outcome.
	uname := filepath.Join(bin, "uname")
	if err := os.WriteFile(uname, []byte("#!/bin/sh\necho x86_64\n"), 0o755); err != nil {
		t.Fatalf("write uname stub: %v", err)
	}

	// mv <src> <dst>  ->  record the call instead of touching /usr/local/bin
	mvLog := filepath.Join(dir, "mv.log")
	mv := filepath.Join(bin, "mv")
	mvBody := "#!/bin/sh\necho \"$@\" >> \"$MV_LOG\"\n"
	if err := os.WriteFile(mv, []byte(mvBody), 0o755); err != nil {
		t.Fatalf("write mv stub: %v", err)
	}

	tmp := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatalf("mkdir tmp: %v", err)
	}

	cmd := exec.Command("sh", script)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TMPDIR="+tmp,
		"FIXTURE="+fixture,
		"MV_LOG="+mvLog,
		// Pin the version so an ambient OOKLA_VERSION cannot reach the script.
		"OOKLA_VERSION=1.2.0",
	)
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		t.Fatalf("the installer accepted a tarball whose SHA256 is not the pinned one; output:\n%s", out)
	}
	if !strings.Contains(string(out), "checksum mismatch") {
		t.Errorf("the installer aborted for the wrong reason; want a checksum mismatch, output:\n%s", out)
	}
	if _, statErr := os.Stat(mvLog); statErr == nil {
		data, _ := os.ReadFile(mvLog)
		t.Errorf("mv was called with %q even though the checksum did not match", strings.TrimSpace(string(data)))
	}
}

// TestDockerfileDoesNotResolveModulesAtBuildTime pins the build-time
// invariant: the image must download the modules the repository pins
// (`go mod download`) instead of resolving a fresh dependency set with
// `go mod tidy`, which can rewrite go.mod/go.sum during the build and ship
// dependencies CI never tested.
func TestDockerfileDoesNotResolveModulesAtBuildTime(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	dockerfile := string(data)

	if strings.Contains(dockerfile, "go mod tidy") {
		t.Error("Dockerfile runs `go mod tidy`: the image would resolve modules at build time instead of using the pinned go.mod/go.sum")
	}
	if !strings.Contains(dockerfile, "go mod download") {
		t.Error("Dockerfile does not run `go mod download`: the module cache for the build is not populated from the pinned module set")
	}
}
