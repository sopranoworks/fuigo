package fuigo

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	esbuild "github.com/evanw/esbuild/pkg/api"
	"github.com/sopranoworks/npmgo"
)

// Builtins holds the implementations fuigo dispatches built-in steps to. They
// are injectable so tests can substitute fakes. Logf, when set, receives
// progress messages; a nil Logf discards them.
type Builtins struct {
	Npmgo   func(dir string, args []string) error
	Esbuild func(dir string, args []string) error
	Logf    func(format string, args ...any)
}

// DefaultBuiltins returns Builtins wired to the compiled-in npmgo and esbuild
// libraries, logging progress through logf.
func DefaultBuiltins(logf func(format string, args ...any)) Builtins {
	return Builtins{
		Npmgo:   runNpmgo,
		Esbuild: runEsbuild,
		Logf:    logf,
	}
}

func (b Builtins) logf(format string, args ...any) {
	if b.Logf != nil {
		b.Logf(format, args...)
	}
}

// ExecuteSteps runs each step with root as the module root. A step is
// dispatched by its first token: "go" runs the external go tool; "npmgo" and
// "esbuild" invoke the built-in libraries. Any other command is rejected. When
// a step sets a Workdir it runs in root/Workdir, which must stay within root.
// Execution stops at the first failing step, returning an error that names it.
func ExecuteSteps(root string, steps []Step, builtins Builtins) error {
	for i, step := range steps {
		args, err := splitArgs(step.Command)
		if err != nil {
			return fmt.Errorf("step %d %q: %w", i+1, step.Command, err)
		}
		if len(args) == 0 {
			return fmt.Errorf("step %d is empty", i+1)
		}
		stepDir, err := resolveWorkdir(root, step.Workdir)
		if err != nil {
			return fmt.Errorf("step %d (%s): %w", i+1, step, err)
		}
		builtins.logf("running: %s", step)
		switch args[0] {
		case "go":
			err = runGoStep(stepDir, args[1:])
		case "npmgo":
			if builtins.Npmgo == nil {
				return fmt.Errorf("step %d: npmgo built-in not available", i+1)
			}
			err = builtins.Npmgo(stepDir, args[1:])
		case "esbuild":
			if builtins.Esbuild == nil {
				return fmt.Errorf("step %d: esbuild built-in not available", i+1)
			}
			err = builtins.Esbuild(stepDir, args[1:])
		default:
			return fmt.Errorf("step %d: unsupported command %q", i+1, args[0])
		}
		if err != nil {
			// The workdir is named even when it is the module root: a step's
			// paths, and a tool's messages about them, are relative to it.
			workdir := step.Workdir
			if workdir == "" {
				workdir = "."
			}
			return fmt.Errorf("step %d (%s, workdir: %s) failed: %w", i+1, step.Command, workdir, err)
		}
		builtins.logf("step %d complete", i+1)
	}
	return nil
}

// resolveWorkdir resolves a step's workdir against the module root, rejecting
// absolute paths and any path that escapes the root via "..".
func resolveWorkdir(root, workdir string) (string, error) {
	if workdir == "" {
		return root, nil
	}
	if err := validateWorkdir(workdir); err != nil {
		return "", err
	}
	return filepath.Join(root, filepath.FromSlash(workdir)), nil
}

// validateWorkdir checks a step workdir without resolving it: it must be
// relative and must not escape the module root via "..".
func validateWorkdir(workdir string) error {
	if filepath.IsAbs(workdir) {
		return fmt.Errorf("workdir %q must be relative to the module root", workdir)
	}
	clean := filepath.Clean(filepath.FromSlash(workdir))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("workdir %q escapes the module root", workdir)
	}
	return nil
}

// runGoStep executes the external go tool in dir, streaming output live.
func runGoStep(dir string, args []string) error {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	return cmd.Run()
}

// npmgoStep is a parsed "npmgo install" step: the options it gives npmgo, and
// whether it only fills the tarball cache.
type npmgoStep struct {
	opts      npmgo.Options
	cacheOnly bool
}

// parseNpmgoArgs parses the arguments of an npmgo step, which follow "npmgo".
// The step is "npmgo install" and takes its flags, with the same names, values
// and defaults as the npmgo CLI (cmd/npmgo), plus fuigo's own --cache-only,
// which fills the tarball cache for the esbuild step instead of writing
// node_modules (npmgo.CachePackages). Relative paths are relative to dir, the
// step's workdir. A flag the step does not know is an error naming it.
//
// Which dependencies may run lifecycle scripts is not a step setting: npmgo
// reads it from the project's package.json trustedDependencies.
func parseNpmgoArgs(dir string, args []string) (npmgoStep, error) {
	if len(args) == 0 || args[0] != "install" {
		return npmgoStep{}, fmt.Errorf("npmgo: expected 'install' subcommand")
	}
	fs := flag.NewFlagSet("npmgo install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		cacheOnly   = fs.Bool("cache-only", false, "")
		production  = fs.Bool("production", false, "")
		cacheDir    = fs.String("cache-dir", "", "")
		registry    = fs.String("registry", "", "")
		token       = fs.String("token", "", "")
		concurrency = fs.Int("concurrency", 8, "")
		lockfile    = fs.String("lockfile", "package-lock.json", "")
		target      = fs.String("target", "node_modules", "")
		timeout     = fs.Duration("timeout", 30*time.Second, "")
		noScripts   = fs.Bool("ignore-scripts", false, "")
	)
	if err := fs.Parse(args[1:]); err != nil {
		return npmgoStep{}, npmgoFlagError(err, args[1:])
	}
	if fs.NArg() > 0 {
		return npmgoStep{}, fmt.Errorf("npmgo: unexpected argument %q", fs.Arg(0))
	}
	step := npmgoStep{
		cacheOnly: *cacheOnly,
		opts: npmgo.Options{
			LockfilePath:  resolveUnder(dir, *lockfile),
			TargetDir:     resolveUnder(dir, *target),
			Registry:      *registry,
			Token:         *token,
			Concurrency:   *concurrency,
			Production:    *production,
			Timeout:       *timeout,
			IgnoreScripts: *noScripts,
			Logf:          func(format string, a ...any) { fmt.Printf("npmgo: "+format+"\n", a...) },
		},
	}
	if *cacheDir != "" {
		step.opts.CacheDir = resolveUnder(dir, *cacheDir)
	}
	return step, nil
}

// npmgoFlagError words a flag package error the way the step reports flags,
// naming a flag as it was written.
func npmgoFlagError(err error, args []string) error {
	written := func(name string) string {
		for _, a := range args {
			if n, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "="); n == name && strings.HasPrefix(a, "-") {
				return strings.SplitN(a, "=", 2)[0]
			}
		}
		return "-" + name
	}
	msg := err.Error()
	switch {
	case errors.Is(err, flag.ErrHelp):
		for _, a := range args {
			if n := strings.TrimLeft(a, "-"); n == "h" || n == "help" {
				return fmt.Errorf("npmgo: unknown flag %q", a)
			}
		}
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		name := strings.TrimLeft(strings.TrimPrefix(msg, "flag provided but not defined: "), "-")
		return fmt.Errorf("npmgo: unknown flag %q", written(name))
	case strings.HasPrefix(msg, "flag needs an argument: "):
		name := strings.TrimLeft(strings.TrimPrefix(msg, "flag needs an argument: "), "-")
		return fmt.Errorf("npmgo: %s requires a value", written(name))
	}
	return fmt.Errorf("npmgo: %v", err)
}

// runNpmgo invokes the built-in npmgo library for an "npmgo install" step (see
// parseNpmgoArgs). npmgo's errors are returned as they are: a refusal to run an
// untrusted dependency's script names the packages and the ways on.
func runNpmgo(dir string, args []string) error {
	step, err := parseNpmgoArgs(dir, args)
	if err != nil {
		return err
	}
	if step.cacheOnly {
		_, err := npmgo.CachePackages(step.opts)
		return err
	}
	return npmgo.Install(step.opts)
}

// runEsbuild invokes the built-in esbuild Go API. Supported form:
//
//	esbuild --entry FILE [--entry FILE...] [--bundle] [--outdir DIR|--outfile FILE]
//	        [--minify] [--format esm|cjs|iife] [--sourcemap]
func runEsbuild(dir string, args []string) error {
	opts := esbuild.BuildOptions{
		AbsWorkingDir: dir,
		Write:         true,
		LogLevel:      esbuild.LogLevelInfo,
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--entry":
			if i+1 >= len(args) {
				return fmt.Errorf("esbuild: --entry requires a value")
			}
			i++
			opts.EntryPoints = append(opts.EntryPoints, args[i])
		case "--bundle":
			opts.Bundle = true
		case "--minify":
			opts.MinifyWhitespace = true
			opts.MinifyIdentifiers = true
			opts.MinifySyntax = true
		case "--sourcemap":
			opts.Sourcemap = esbuild.SourceMapLinked
		case "--outdir":
			if i+1 >= len(args) {
				return fmt.Errorf("esbuild: --outdir requires a value")
			}
			i++
			opts.Outdir = args[i]
		case "--outfile":
			if i+1 >= len(args) {
				return fmt.Errorf("esbuild: --outfile requires a value")
			}
			i++
			opts.Outfile = args[i]
		case "--format":
			if i+1 >= len(args) {
				return fmt.Errorf("esbuild: --format requires a value")
			}
			i++
			f, err := parseEsbuildFormat(args[i])
			if err != nil {
				return err
			}
			opts.Format = f
		default:
			return fmt.Errorf("esbuild: unknown flag %q", args[i])
		}
	}
	if len(opts.EntryPoints) == 0 {
		return fmt.Errorf("esbuild: at least one --entry is required")
	}
	result := esbuild.Build(opts)
	if len(result.Errors) > 0 {
		msgs := esbuild.FormatMessages(result.Errors, esbuild.FormatMessagesOptions{})
		return fmt.Errorf("esbuild: %s", strings.TrimSpace(strings.Join(msgs, "")))
	}
	return nil
}

func parseEsbuildFormat(s string) (esbuild.Format, error) {
	switch s {
	case "esm":
		return esbuild.FormatESModule, nil
	case "cjs":
		return esbuild.FormatCommonJS, nil
	case "iife":
		return esbuild.FormatIIFE, nil
	default:
		return esbuild.FormatDefault, fmt.Errorf("esbuild: unknown format %q", s)
	}
}

// resolveUnder joins rel under dir unless rel is already absolute.
func resolveUnder(dir, rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(dir, rel)
}

// splitArgs tokenizes a step into arguments on whitespace, honouring single and
// double quotes so that quoted values containing spaces stay intact.
func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune

	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}
