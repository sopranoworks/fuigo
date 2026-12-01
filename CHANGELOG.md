# Changelog

## 0.5.0

### Behaviour changes

- **npmgo v0.5.0.** An `npmgo install` step now installs `file:`, git, bundled
  (`inBundle`) and no-`resolved` lock entries, links `node_modules/.bin`, and runs
  npm lifecycle scripts: the project's own, and a dependency's only if the
  project's `package.json` lists it in `trustedDependencies`. **A dependency with
  an install script that is not listed fails the step**, and the build, with
  npmgo's error naming each such package and its script. List it, or add
  `--ignore-scripts` to the step. Scripts need `node` on `PATH`. A step with
  `--cache-only` runs no script; an imported package with an install script fails
  the bundling step by name. See npmgo's CHANGELOG for 0.5.0.
- `fuigo --check`, and loading `fuigo.yaml` before any step runs, reject an
  `npmgo` step flag the step does not take, by name. Before, an unknown flag
  failed only when the step ran.
- A failing step's error always names its workdir, `.` for the module root:
  `step 2 (npmgo install, workdir: web) failed: …`.

### Added

- The `npmgo install` step takes every `npmgo install` flag, with the same meaning
  and defaults: `--ignore-scripts`, `--cache-dir`, `--registry`, `--token`,
  `--concurrency`, `--timeout`, alongside `--production`, `--lockfile`,
  `--target` and fuigo's `--cache-only`. `--flag=value` works too.

### Fixed

- `fuigo --version` printed `v0.2.2` for every release since 0.3.0; it prints
  `v0.5.0`.

Earlier releases: see the git history (`v0.2.1` … `v0.4.1`).
