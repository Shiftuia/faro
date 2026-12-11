# Deploy decoupling

Run `CGO_ENABLED=0 go test -count=1 -v ./acceptance/deploy` on Linux or macOS.
The suite builds the real `faro` command and runs it against one host fixture: a state dir with nothing under it, the
shipped declarations, an agent-skills repo with both shipped roles, the owner's clone of each repo, and a bin dir with
git, a fake podman (`image exists` fails for the ref in `bin/missing`) and a fake hostres. `-short` skips the PATH
simulation.

| Criterion | Test | Evidence |
|---|---|---|
| AC-1 | TestMinimalConfigLoadsTheDocumentedDefaults, TestExplicitValuesOverrideDefaults | `testdata/minimal.toml` (host facts only) loads equal to `testdata/full.toml` (the former full rendering); an explicit value wins, also inside an omitted table, and its neighbours keep their defaults. |
| AC-8 | TestEveryValidConfigReadsBackAsRecorded, TestServeRecordsAnExplicitZero | Every scalar key set to zero, `false` or `""` where the config still loads reads back unchanged from its `config.applied` JSON through `config.v1`; serve records `retry.resume_attempts = 0` and `notify.per_kind_min_interval_s = 0` as 0, as `faro events` shows. |
| AC-2 | TestServeRunsOnAMinimalConfig | Serve on the minimal config (broker `none`) takes lock, socket, database and run roots under `server.state_dir`; `faro health` reaches it there. |
| AC-3 | TestValidateAcceptsAConfigServeWouldStart | `faro config validate [path]` prints `ok`, exits 0 while another process holds the lock, and leaves the state dir untouched. |
| AC-4 | TestValidateRefusesWhatServeRefuses | Malformed TOML, a mistyped `server.lock_file`, a relative `server.unix_socket`, a missing capacity row, an absent image, a live path that is no checkout and a role missing at the pin: exit 1, the message alone on stderr, nothing written; serve logs `error=` with that same message. |
| AC-5 | TestImageManifestCoversEveryShippedImageKey, TestImageManifestDirectoriesStayUnderImages | `images/images.toml` has a buildable row for each image key a shipped declaration or faro's own repo contract resolves (`agent`, `go`); every image but `agent` starts `FROM ${AGENT_IMAGE}`. |
| AC-6 | TestFaroDevelopsItselfOnTheGoToolchain, TestToolchainImagePinsTheGatesTools | `faro-contract.toml` reads as Prepare reads it: toolchain `go`, `make check`, protected `acceptance`, `tools`, `testdata`, `contracts`, 4096 MiB scratch. The Go image downloads exactly the artifacts in `testdata/upstream.toml` (Go at go.mod's version, sqlc and go-arch-lint at `scripts/check.sh`'s, golangci-lint, gitleaks, Node 22 and `@fission-ai/openspec`), each checked against its publisher's digest before use, and apt installs `dbus-daemon`. |
| AC-9 | TestDeployerBuildsTheToolchainThatRunsFarosGate (`-tags realproc`, host only) | The deployer's build of every manifest row succeeds on the host; the Go image runs every gate executable at the gate's versions, and `./acceptance/harvest` and `./cmd/faro` pass inside it, confined as a check container; there, with `--network none`, `chromium` and DejaVu Sans are present and `./acceptance/uishots`' realproc test passes. |
| Headless browser (task 924) | TestToolchainImageInstallsAHeadlessBrowser | The Go image's apt installs `chromium` and a `fonts-dejavu*` package: pinned by the distro, no download of its own. |
| Dev container facts | TestValidateRefusesAnUnusableGitReadTokenFile, TestValidateAcceptsAPrivateGitReadTokenFile, TestValidateRefusesMalformedDevContainerFacts, TestDevContainerFactsLoadAsWritten, TestAnImageRowWithoutACacheKeepsItsKey, TestResolveRootsResolvesTheCacheRoot | A `[dev] git_read_token_file` that is missing, a directory, group-readable or empty fails `config.Load` with `config.ErrGitReadTokenFile` and validate and serve naming the key; a `0600` one loads and no output or loaded config holds its content. A malformed scope (a password never echoed), prefix or image row variable, a cache row keyed `go/1.27`, `..` or `.`, and a relative or unclean cache root or token path are refused naming the key; good values read back as written. `config.ResolveRoots` makes and resolves `server.cache_root`. |
| Toolchain threads | TestToolchainThreadEnvLoadsAsWritten, TestValidateRefusesAMalformedThreadEnv | An `[images.<key>]` row's `thread_env` (`{name, value}`, `{threads}` in the value) loads as written, in order. A name that is no variable name, given twice, a generic thread variable (`HOSTRES_CPU`, `OMP_NUM_THREADS`, ...) or the row's own `cache_env` is refused by validate naming `thread_env` and the variable. |
| agy (task 2331) | TestAgentImagePinsAgyByDigest | The agent image downloads agy at `ARG AGY_VERSION` exactly as `testdata/upstream.toml`'s `image = "agent"` row states (the publisher's release manifest), checks its sha512 before use and installs `/usr/local/bin/agy`; rows without `image` stay the Go image's. |
| agy accounts (task 2331) | TestValidateAdmitsAnAgyAccountByItsHome, TestValidateRefusesAnAgyAccountWithoutItsHome, TestNoShippedWorkTypeRoutesToAgy | An agy account's `token_file` is its home directory: validate accepts it with a routing row naming agy and refuses a missing home or a file, naming `routing.accounts[1].token_file`. No shipped work type, default route or role default names agy. |
| Host mounts per image (task 4160) | TestImageMountsLoadAsWritten, TestValidateRefusesAMalformedImageMount, TestValidateRefusesAMountSourceRemovedSinceTheLastLoad | An `[images.<key>]` row's `mounts` (`source`, `target`, optional `env`), `shm_mib` and `scratch` (`tmpfs`, `disk`) load as written. Validate refuses, naming `mounts` (or the key) and the value: a source that is relative, unclean, missing, a file or holds `:`; a target that is relative, unclean, `/`, given twice, inside or over `/scratch`, `/tmp`, `/faro`, `/dev` or the state dir; a `read_only` key; an `env` that is no name, given twice, a generic thread variable, the row's `cache_env` or a `thread_env` name. A source removed after one load fails the next. |
| Video toolchain (task 4160) | TestImageManifestBuildsTheVideoToolchain, TestVideoToolchainImagePinsItsDownloads, TestDeployerBuildsTheVideoToolchain (`-tags realproc`, host only) | `[images.video]` builds the toolchain-video directory under images (`localhost/faro-toolchain-video`) FROM the agent image, every stage on it or an earlier stage, its directory the Containerfile and exactly what it copies. It downloads exactly the `image = "video"` rows of `testdata/upstream.toml`, each digest-checked before use; each `git fetch` names a full commit checked by `test "$(git rev-parse HEAD)" = ...`; it sets no `ENGINE_MODELS_DIR`; its PATH holds `/opt/video-node/v<NODE_VERSION>/bin`. On the host the built image runs its pinned tools offline in a check container with the models mount read-only. |
| AC-7 | TestGateTestsNeedNoHostContainerOrServiceManager | The packages that drive containers, units or the broker pass with no podman, systemctl, systemd-run, busctl or hostres on PATH and no user bus. |

## Defaults for underspecified interfaces

- `faro config validate [path]` reads `path`, else `FARO_CONFIG`, else serve's default. Success: `ok\n` on stdout,
  nothing on stderr, exit 0. Refusal: the error text serve would log as `error=` (slog quotes it), then `\n`, on
  stderr, nothing on stdout, exit 1. It takes no lock and creates no file or directory.
- `images/images.toml` holds only `[images.<key>]` tables with `dir` (under `images/`), `name` (the image name the
  deployer tags) and `from_agent` (true for every image but `agent`). A `from_agent` Containerfile declares
  `ARG AGENT_IMAGE` before its first `FROM ${AGENT_IMAGE}`.
- The toolchain Containerfile names `ARG GO_VERSION=`, `ARG SQLC_VERSION=` and `ARG GO_ARCH_LINT_VERSION=`;
  `scripts/check.sh` names its pins `sqlc_version=` and `go_arch_lint_version=`. Each RUN download is
  `curl ... -o <path> <url>` and its check `echo "<digest>  <path>" | sha256sum -c -` (`sha512sum` for npm).
  `testdata/upstream.toml` is the publishers' digests, each read from its `from` URL; a re-pin changes it and the
  Containerfile together.
- The video Containerfile names its pins `ARG NODE_VERSION`, `UV_VERSION`, `GO_VERSION`, `OPENSPEC_VERSION`, `PG_MAJOR`,
  `HF_CHROME_VERSION` and `PW_CHROME_REVISION`, as the draft does. A URL may be an argument (`"${FFMPEG_URL}"`). The
  PGDG key is no download: Debian's `postgresql-common` ships it (`/usr/share/postgresql-common/pgdg/`).
- `-tags realproc` builds with the host's podman and network and runs the gate tests with the host's module cache
  mounted read-only: run `go mod download` (or `make check`) on the host first.

`images_test.go`'s `TestFaroDevelopsItselfOnTheGoToolchain` pins faro's own protected paths to exactly `tools` and `contracts` since dev.repo v9 (task 8794): the implementer may change the tests.
