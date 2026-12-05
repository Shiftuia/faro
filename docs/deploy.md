# Deploying faro

The deployer contract: Ansible knows only host facts; faro owns every tunable's default and its
own images.

1. **Build images.** Read `images/images.toml`. Build `[images.agent]` from its own base and tag
   it. Build every other row FROM the agent image: `--build-arg AGENT_IMAGE=<agent name>@<its
   digest> --pull=never`, tagged `<name>:<faro_version>`. Write each built image's digest into
   `config.toml`'s matching `[images.<key>]`.
2. **Render host facts.** The template holds only `config_version`, `broker`, `server.state_dir`
   (and `http_listen` when set), `hostres.endpoint` and `hostres.tenant_token_file` (and
   `executable` when set), `git`, `harvest.gitleaks`, `owner`, each repo's `id`, `path`, `remote`,
   `live_path`, `agent_skills`, `work_types_dir`, `capacity`, `images` (each row's `cache_env` and
   `private_env` when its toolchain declares them), `roles`, each account's `id`, `cli`,
   `token_file`, `enabled`, `clients`, `notify.target`, `notify.discord`, `notify.agent`,
   `gates.allowed_actors` and `dev` (`git_read_token_file`, `private_module_prefixes`) when dev
   containers fetch a private module. Every other tunable takes `config.v1`'s documented default.
3. **Validate before restart.** Run `<faro_versioned_binary> config validate <rendered path>`.
   `ok` and exit 0 mean the config passed serve's own checks, not that serve will start: another
   daemon may still hold its lock. A nonzero exit stops the release before the restart, with the
   refusal on stderr.
4. **Restart.** `faro_state_dir` (0700) is the only directory Ansible creates; faro creates `data`,
   `run`, `workspace` and `tmp` under it at startup, and `backups` the first time it writes one.
