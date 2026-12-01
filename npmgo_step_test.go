package fuigo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scriptProject writes, under dir, a project whose only dependency "hooked" is a
// local tarball with a postinstall script that writes ran.txt in the package. No
// registry is involved. trusted is the package.json trustedDependencies.
func scriptProject(t *testing.T, dir string, trusted ...string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	manifest := `{"name":"hooked","version":"1.0.0","scripts":{"postinstall":"echo ran > ran.txt"}}`
	if err := tw.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0o644, Size: int64(len(manifest))}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte(manifest))
	tw.Close()
	gz.Close()
	sum := sha512.Sum512(buf.Bytes())
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])

	write(t, dir, "vendor/hooked-1.0.0.tgz", buf.String())
	write(t, dir, "package-lock.json", fmt.Sprintf(`{"name":"app","lockfileVersion":3,"packages":{
		"":{"name":"app","dependencies":{"hooked":"file:vendor/hooked-1.0.0.tgz"}},
		"node_modules/hooked":{"version":"1.0.0","resolved":"file:vendor/hooked-1.0.0.tgz","integrity":%q,"hasInstallScript":true}}}`, integrity))
	list := `[]`
	if len(trusted) > 0 {
		list = `["` + strings.Join(trusted, `","`) + `"]`
	}
	write(t, dir, "package.json", `{"name":"app","version":"1.0.0","trustedDependencies":`+list+`}`)
	return filepath.Join(dir, "node_modules", "hooked", "ran.txt")
}

func runStep(t *testing.T, root string, step Step) error {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // npmgo's default cache, kept out of the user's
	return ExecuteSteps(root, []Step{step}, DefaultBuiltins(nil))
}

// An unlisted dependency with an install script stops the build at the step,
// with npmgo's error as it is, the step and its workdir.
func TestNpmgoStepUntrustedFails(t *testing.T) {
	root := t.TempDir()
	ran := scriptProject(t, filepath.Join(root, "web"))
	err := runStep(t, root, Step{Command: "npmgo install", Workdir: "web"})
	if err == nil {
		t.Fatal("no error")
	}
	t.Logf("error:\n%v", err)
	for _, want := range []string{
		"step 1 (npmgo install, workdir: web) failed: ",
		"1 dependency with install scripts not in package.json trustedDependencies:\n",
		`  hooked (node_modules/hooked): postinstall script "echo ran > ran.txt"`,
		`add each package you trust to "trustedDependencies" in package.json, or use --ignore-scripts`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q", want)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the script ran")
	}
	if _, err := os.Stat(filepath.Join(root, "web", "node_modules")); err == nil {
		t.Error("node_modules was written")
	}
}

// The module root is named as the workdir too.
func TestNpmgoStepFailureNamesRootWorkdir(t *testing.T) {
	root := t.TempDir()
	scriptProject(t, root)
	err := runStep(t, root, Step{Command: "npmgo install"})
	if err == nil || !strings.Contains(err.Error(), "step 1 (npmgo install, workdir: .) failed: ") {
		t.Fatalf("err = %v", err)
	}
}

func TestNpmgoStepIgnoreScripts(t *testing.T) {
	root := t.TempDir()
	ran := scriptProject(t, root)
	if err := runStep(t, root, Step{Command: "npmgo install --ignore-scripts"}); err != nil {
		t.Fatalf("step: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules", "hooked", "package.json")); err != nil {
		t.Error("not installed:", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the script ran")
	}
}

func TestNpmgoStepTrustedScriptRuns(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not on PATH")
	}
	root := t.TempDir()
	ran := scriptProject(t, root, "hooked")
	if err := runStep(t, root, Step{Command: "npmgo install"}); err != nil {
		t.Fatalf("step: %v", err)
	}
	if got, err := os.ReadFile(ran); err != nil || strings.TrimSpace(string(got)) != "ran" {
		t.Errorf("ran.txt = %q, %v", got, err)
	}
}

// A trusted script with no node to run it fails with npmgo's message.
func TestNpmgoStepTrustedScriptWithoutNode(t *testing.T) {
	root := t.TempDir()
	ran := scriptProject(t, root, "hooked")
	t.Setenv("PATH", t.TempDir())
	err := runStep(t, root, Step{Command: "npmgo install"})
	if err == nil || !strings.Contains(err.Error(), `node_modules/hooked: postinstall script "echo ran > ran.txt" needs node, which is not on PATH`) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the script ran")
	}
}

// The step takes npmgo install's flags with their meaning, and relative paths
// from its workdir.
func TestParseNpmgoArgs(t *testing.T) {
	dir := filepath.FromSlash("/proj/web")
	step, err := parseNpmgoArgs(dir, strings.Fields(
		"install --ignore-scripts --production --cache-dir .cache --registry http://r.example --token tk "+
			"--concurrency 3 --lockfile sub/lock.json --target out --timeout 5s"))
	if err != nil {
		t.Fatal(err)
	}
	o := step.opts
	if !o.IgnoreScripts || !o.Production || o.CacheDir != filepath.Join(dir, ".cache") || o.Registry != "http://r.example" ||
		o.Token != "tk" || o.Concurrency != 3 || o.LockfilePath != filepath.Join(dir, "sub", "lock.json") ||
		o.TargetDir != filepath.Join(dir, "out") || o.Timeout != 5*time.Second || step.cacheOnly {
		t.Errorf("opts = %+v", o)
	}

	step, err = parseNpmgoArgs(dir, []string{"install", "--cache-only", "--ignore-scripts=true"})
	if err != nil || !step.cacheOnly || !step.opts.IgnoreScripts {
		t.Errorf("step = %+v, %v", step, err)
	}
	// Defaults are npmgo install's.
	step, err = parseNpmgoArgs(dir, []string{"install"})
	if err != nil || step.opts.IgnoreScripts || step.opts.CacheDir != "" || step.opts.Concurrency != 8 ||
		step.opts.Timeout != 30*time.Second || step.opts.LockfilePath != filepath.Join(dir, "package-lock.json") ||
		step.opts.TargetDir != filepath.Join(dir, "node_modules") {
		t.Errorf("defaults = %+v, %v", step.opts, err)
	}

	for args, want := range map[string]string{
		"install --frozen-lockfile":  `npmgo: unknown flag "--frozen-lockfile"`,
		"install --trusted esbuild":  `npmgo: unknown flag "--trusted"`,
		"install --help":             `npmgo: unknown flag "--help"`,
		"install --lockfile":         "npmgo: --lockfile requires a value",
		"install extra":              `npmgo: unexpected argument "extra"`,
		"install --concurrency many": "npmgo: invalid value",
		"ci":                         "npmgo: expected 'install' subcommand",
	} {
		_, err := parseNpmgoArgs(dir, strings.Fields(args))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", args, err, want)
		}
	}
}

// fuigo --check accepts the flags the step accepts and rejects others by name,
// and so does loading the config, before any step runs.
func TestValidateNpmgoFlags(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "fuigo.yaml", "steps:\n  - npmgo install --ignore-scripts --cache-only\n  - command: npmgo install --ignore-scripts\n    workdir: web\n")
	if found, _, problems := ValidateConfig(dir); !found || len(problems) > 0 {
		t.Errorf("problems = %v", problems)
	}
	if _, err := LoadConfig(dir); err != nil {
		t.Errorf("LoadConfig: %v", err)
	}

	write(t, dir, "fuigo.yaml", "steps:\n  - go generate ./...\n  - npmgo install --bogus\n  - npmgo install --trust-all\n")
	_, _, problems := ValidateConfig(dir)
	want := []string{`step 2: npmgo: unknown flag "--bogus"`, `step 3: npmgo: unknown flag "--trust-all"`}
	if strings.Join(problems, "\n") != strings.Join(want, "\n") {
		t.Errorf("problems = %q, want %q", problems, want)
	}
	if _, err := LoadConfig(dir); err == nil || !strings.Contains(err.Error(), `unknown flag "--bogus"`) {
		t.Errorf("LoadConfig: %v", err)
	}
}
