# Deploying faro

The deployer contract: Ansible knows only host facts; faro owns every tunable's default and its
own images.

1. **Build images.** Read `images/images.toml` and build each row after the one its `from` names, tagged `<name>:<faro_version>`: a row without `from` from its own base, any other with `--build-arg BASE_IMAGE=<from row's name>@<its digest> --pull=never`. Build a row with `check_from` a second time the same way on that row, tagged `<name>-check:<faro_version>`. In `config.toml`'s matching `[images.<key>]`, write the first digest to `ref` and the `-check` one to `check_ref`; a row no stage names (`base`) needs no table.
2. **Render host facts.** The template holds only `config_version`, `broker`, `server.state_dir`
   (and `http_listen` when set), `hostres.endpoint` and `hostres.tenant_token_file` (and
   `executable` when set), `git`, `harvest.gitleaks`, `owner`, each repo's `id`, `path`, `remote`,
   `live_path`, `agent_skills`, `work_types_dir`, `capacity`, `images` (each row's `caches` and
   `private_env` when its toolchain declares them), `roles.rw_allowed`, each account's `id`, `cli`,
   `token_file`, `enabled`, `mcp_home`, `mcp_registry_file`, `clients`, `workdir_roots` (a client's folder root, when it may name a workdir), `notify.target`, `notify.discord`, `notify.agent`,
   `gates.allowed_actors` and `dev` (`git_read_token_file`, `private_module_prefixes`) when dev
   containers fetch a private module. Every other tunable takes `config.v1`'s documented default.
3. **Validate before restart.** Run `<faro_versioned_binary> config validate <rendered path>`.
   `ok` and exit 0 mean the config passed serve's own checks, not that serve will start: another
   daemon may still hold its lock. A nonzero exit stops the release before the restart, with the
   refusal on stderr.
4. **Restart.** `faro_state_dir` (0700) is the only directory Ansible creates; faro creates `data`,
   `run`, `workspace` and `tmp` under it at startup, and `backups` the first time it writes one.
   When only `faro.toml` changed, `systemctl reload faro` (unit `ExecReload=/bin/kill -HUP $MAINPID`) replaces it.

## Codex accounts

Automation adds these once the agent image carries `CODEX_VERSION` (rebuilt as step 1). Run `codex login` as the faro user with `CODEX_HOME=<home>`, one 0700 home per account: Codex refreshes `<home>/auth.json` (0600) itself, so faro mounts the home read-write and never copies it. Render one `[[routing.accounts]]` row per account: `cli = "codex"`, `token_file = "<home>/auth.json"`; `config validate` checks each file. Route `dev.repo`'s `review` in `routing.table` to codex first and Claude Opus second, with no `default_model` on the reviewer role (it bypasses the table). A limit moves to the next account, then candidate, at once; an expired login opens the failure gate and disables nothing. Verify: `CODEX_HOME=<home> FARO_CODEX_REALPROC_MODEL=<model> go test -tags realproc ./acceptance/codex`.

## Agy and OpenCode accounts

One dedicated 0700 home per account (`~/.agy-accounts/<name>`), signed in once with `HOME=<home> agy`; never the faro user's own HOME (mounted read-write, it exposes all of faro's state; `config validate` refuses it). `[[routing.accounts]]`: `cli = "agy"`, `token_file = "<home>"`. Only the owner's account is on; add agy to `routing.table` per work type, with Gemini models alone at `effort = "none"` (the model id carries the effort) and a `model_catalog_file` named. OpenCode accounts are the same kind of home (`cli = "opencode"`, `token_file = "<home>"`, signed in with `HOME=<home> opencode auth login`); it has no usage command, so set `limit_reset_after_min` on the account for limit answers that state no reset. Route its free models first and a paid candidate last in the `dev.repo` implement S row; mark each free candidate's `data_use` (`none`, `retains` or `trains`). A repo takes them only when its `faro-contract.toml` sets `model_data_use` at or above that term; absent means paid routes only. A task may request a model (`model.id`, a canonical `config/models.toml` id with its `family` and `label`, which every model needs, so deploy the file with the binary) on a work type whose stage sets `model_override` (`agent.run`): `GET /v1/models` lists the ones an enabled account can serve, and routing tries only the `routing.table` candidates that resolve to it, at admission and at a limit failover, so a busy or switched-off account is a wait naming the model, never a swap; a non-Claude candidate added to a row also becomes that stage's failover for tasks that request none.

## MCP servers

`mcp_registry_file` names `config/mcp.toml`, deployed with the binary. Before deploying: drain open tasks naming a server it lacks, or the start is refused, and confirm video-studio names its server `studio-media`, or its tasks are refused. Sign each Claude account in once per `account_login` server, as the faro user over `ssh -t`:

1. Make a dedicated 0700 directory, never `~/.claude`; set it as the account's `mcp_home` and deploy.
2. `CLAUDE_CONFIG_DIR=<mcp_home> claude mcp add --scope user --transport http elevenlabs https://api.elevenlabs.io/v1/mcp-creative`
3. `CLAUDE_CONFIG_DIR=<mcp_home> claude mcp login elevenlabs --no-browser`: open the URL, paste the redirect URL back.
4. `faro mcp list` shows the account signed in. A task then sends `"mcp": [{"name": "elevenlabs"}]` and requests a Claude model (or a role defaulting to one): any other candidate CLI is refused at intake.
