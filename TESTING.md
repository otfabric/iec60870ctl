# Testing

Every tier runs locally with one make target and in CI. Nothing needs hardware: each tool
brings its own simulated station, go-iec60870-5 brings its servers and clients, and the
independent implementations come as published container images.

| Tier | Make target | CI | What it shows |
|------|-------------|----|---------------|
| Unit and command tests | `make test` (race detector) | CI, go 1.26 and 1.27 | every command through `Run`: stdout, stderr and exit code, error paths included, against the tool's simulated station on a loopback port |
| 32-bit | `GOARCH=386 go test ./...` (Linux) | CI (`test-386` job) | the unit and command tests where `int` has 32 bits, as on linux/arm/v7: counts and limits hold there too |
| Coverage | `make coverage-pkg-check` | CI (`tools` job) and Codecov | at least 90 % of the statements, in total and in every package, measured across the module (`-coverpkg=./...`) |
| Fuzz | `make fuzz FUZZTIME=10s` | CI (go-ci, 10 s per target) | every parser of user input: URLs, address lists and ranges, values, types, times, station models, security names; targets are discovered, never listed |
| Hostile peers and chaos | `make chaos CHAOS_SEEDS=20` | CI (`tools` job) | `TestHostile…`: a peer that floods, stalls, sends garbage or malformed frames, never ends a procedure, closes mid-exchange. `TestChaos…`: commands through a link that drops, corrupts, splits, duplicates, delays and cuts traffic, by seed; every run ends within its time-out with a documented exit code and leaves no goroutines |
| e2e | `make e2e` | CI (`tools` job) | the built binaries: `version`, usage errors, and each tool's client against go-iec60870-5's own server of the standard, and its `server start` against go-iec60870-5's client |
| Interop | `make interop` (Docker) | Interop workflow, one job per tool | the built binaries against the independent implementations of [otfabric/iec60870-5-interop](https://github.com/otfabric/iec60870-5-interop) v0.5.0, pinned by digest, in both roles where the image has the role |

`INTEROP_PKG=./interop/iec104ctl/...` runs one tool's interop suite. `IEC10x_REQUIRE_INTEROP=1`
(set in CI) turns a missing image or Docker into a failure instead of a skip; the image of
each reference can be overridden with `IEC10x_INTEROP_<NAME>_IMAGE`.

## Interop references (iec60870-5-interop v0.9.0)

| Tool | Reference servers (our client) | Reference clients (our server) |
|------|-------------------------------|--------------------------------|
| iec104ctl | lib60870-C, OpenMUC j60870, wendy512/iec104, cB-Sigma/iec60870, pascaldekloe/part5 | the same five |
| iec101ctl | lib60870-C, cB-Sigma/iec60870, digitalpetri/iec60870 | the same three |
| iec102ctl | none exists (no open controlled station) | gisce/iec870ree (REE profile master) |
| iec103ctl | vitusdong/iec103-dotnet | vitusdong, ARIEC103, Open103, go-iecp5 cs103 |

Known upstream bugs are listed by the harness (`known-bugs*.tsv`) and skipped or reported
as known, never counted as passes.

Last full local run (2026-12-15, the v0.9.0 images, Docker on macOS arm64, `make interop V=1` with every
`IEC10x_REQUIRE_INTEROP=1`; counts are the `--- PASS` / `--- SKIP` lines of `go test -v`,
tests and subtests):

| Tool | Pass | Skipped | Fail | Skips |
|------|------|---------|------|-------|
| iec101ctl | 579 (22 client scenarios, both link modes, default and four non-default field-size sets; the reference-client cases) | 5 | 0 | digitalpetri balanced station: known upstream bug, confirmed to reproduce before skipping |
| iec102ctl | 19 (gisce against the simulated meter: 18 operations) | 0 | 0 | |
| iec103ctl | 93 | 44 | 0 | known upstream bugs of vitusdong, ARIEC103 and Open103; features an image does not declare |
| iec104ctl | 42 (client subtests against 5 servers, 5 reference clients against the server) | 1 | 0 | j60870 1.8.0 cannot decode C_RD_NA_1: known upstream bug |

## Writing tests

- Command tests run the command tree through `Run(ctx, args, stdout, stderr)` and assert
  on all three outputs; use the tool's `stationtest` for a station.
- A test that needs time uses an `eventually` helper or a channel, not a fixed sleep.
- A new parser of user input gets a `Fuzz` target with seeds; a crasher found by `make
  fuzz` is kept in `testdata/fuzz/`.
- A hostile or chaos test is deterministic for its seed and bounded in time.

## Callback isolation matrix

CONC-R01 and CONC-R02 as policy 1.8 strengthened them (otfabric/engineering
`standards/concurrency.md`, "Application code execution"). The rows C1 to C12 apply where
a tool runs application code: a function, interface or sink that someone else supplies.
iec60870ctl runs none:

- Every package is `internal/` or a `main` package (`cmd/<tool>`); another module cannot
  supply a callback, and the tools load no plugin, hook or script and start no process.
- The function values in the code are the tools' own: the `Hooks` of the serial clients
  (`internal/iec101ctl/iec/conn.go:37-43`), the stations' `Log` and `Now` options
  (`internal/iec101ctl/station/station.go:32-38`, the same in the other three tools), set by the tools' `server start` to write
  events to their own stdout. A station serialises its event lines with a lock that guards
  only the output (`logMu`, `internal/iec101ctl/station/station.go:187-195`,
  `internal/iec104ctl/station/station.go:334-342`), never protocol state.
- What the tools pass into go-iec60870-5 (client and server handlers, state, switch and
  start handlers, the `--debug` tracer as `Metrics`, the iec102 station's logger) is their
  own code running under the library's execution model. That model is go-iec60870-5's
  and is reviewed there (otfabric/engineering `audit/reviews/policy-1.8/go-iec60870-5.md`).

| Row | Status |
|---|---|
| C1 A callback blocks indefinitely | n/a: no application code; the tools' own callbacks into go-iec60870-5 are covered by its review |
| C2 A callback re-enters its API | n/a: as C1 |
| C3 A callback calls another API | n/a: as C1 |
| C4 A callback calls `Close` | n/a: as C1 |
| C5 Every execution reservation is occupied | n/a: the tools keep no execution budget for application code |
| C6 Timeouts repeat under load | n/a: no application code is run or abandoned on a timeout |
| C7 A late result | n/a: no callback result of application code is applied |
| C8 An observer blocks or fails during a state change | n/a: no application observer; the event sink is the tool's own stdout |
| C9 A store fails | n/a: no persistence callback |
| C10 Panic or `runtime.Goexit` during a mutation | n/a: as C1 |
| C11 Shutdown while a callback is abandoned | n/a: as C1; the tools' own shutdown is covered by the chaos tests, which leave no goroutines |
| C12 No callback configured | n/a: no optional application callback |

## When CI runs

| Event | Workflow | What runs |
|---|---|---|
| Pull request | `pr.yml` | `docs.yml` (docsync, otfabric-policy) always; `ci.yml`, `interop.yml` unless every changed file is documentation; then `OT Fabric Required Checks` |
| Push to a branch | none | nothing; dispatch `ci.yml`, `interop.yml` to test a branch without a pull request |
| Push to `main` | `docs.yml` | the light checks; the merged commit was tested as the pull request's merge commit |
| Release | `release.yml` | the release workflow tests the release commit again |

Documentation means an added or modified `*.md` file outside `.github/`, `testdata/` and `vendor/`, other than `AGENTS.md` and `CLAUDE.md`. A deleted or renamed document, or any other file, runs everything. `OT Fabric Required Checks` fails unless every job that applies succeeded; its summary lists them.
