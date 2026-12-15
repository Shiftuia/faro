# Service catalog entries (task 30096)

Run `go test -count=1 ./acceptance/catalog` anywhere. The suite reads the root `catalog.yaml` and checks it
against what the repo declares elsewhere: rules, never a hand-kept copy of the entry.

| Criterion | Test | Pinned behaviour |
|---|---|---|
| AC-1 | TestCatalogIsAVersion2ListOfCompleteEntries | `catalog.yaml` decodes strictly against the host catalog v2 keys below (an unknown key, `calls` included, fails) as `version: 2` and a non-empty `services` list; names are unique; `path`, `description`, `runs_as` and `last_reviewed` (a `YYYY-MM-DD` date) are set; `status`, `type`, `interface.kind` and a set `interface.audience` hold one of the header's values. |
| AC-1 | TestCatalogDescribesTheRepositorysOwnService | An entry is named `faro-contract.toml`'s `repo_id`. |
| AC-2 | TestEachDescriptionFitsThreeLines | Each description is one to three lines of the file, whatever its YAML style (a lone `\|` or `>` indicator line does not count). |
| AC-2 | TestCallersNameOtherServices | `callers` holds non-empty names or roles, none twice, never the entry itself. |
| AC-2 | TestEachEntryRunsByUnitsOrByComposeProjectAsItsTypeSays | A `systemd-*` entry has `systemd_units` and no `compose_project`; a `docker-compose` entry the reverse. |
| AC-3 | TestEachServiceUnitRunsACommandThisRepoBuilds | Every `systemd_units` item has a systemd unit suffix (`.service`, `.timer`, `.socket`, `.path`, `.target`); a `<stem>.service` unit runs a command this repo builds, `cmd/<stem>/main.go`. |
| AC-3 | TestEachInterfaceSpecIsAFileInThisRepository | `interface.spec_url`, required for `rest-openapi`, is a clean relative path naming a regular file in the repo. |
| AC-3 | TestAnOpenAPIServiceListensWhereItsSpecServes | At least one entry is `rest-openapi`; its spec is an OpenAPI 3 document, `interface.base_url` is one of the spec's `http`/`https` server URLs, `port` is that URL's port, and a set `health_path` is one of the spec's paths. |

## Entry shape

The keys are the host catalog v2 header's, as the task's gate answer gave them; who a service calls is only
ever the callee's `callers`.

```yaml
version: 2
services:
  - name: <service id>
    path: <checkout on the host>
    status: active | paused | archived | decommissioned
    type: docker-compose | systemd-user | systemd-system
    port: <internal listener port, or null>
    host_ports: <published bindings>
    port_access: ...
    domain: ...
    domain_alias: ...
    public_domain: ...
    description: <at most three lines>
    git_remote: ...
    owner: ...
    last_reviewed: <YYYY-MM-DD>
    runs_as: <account>
    schedule_owner: ...
    schedule: ...
    one_shot: <bool>
    health_path: <path of the spec>
    systemd_units: [<unit>, ...]
    compose_project: ...
    interface:
      kind: none | rest | rest-openapi | cli | files
      base_url: <one of the spec's servers>
      spec_url: <path in this repo>
      docs_url: ...
      auth: ...
      writes: ...
      audience: lan | public
    state: [<path>, ...]
    callers: [<service id or role>, ...]
```

What no rule can check (the unit names on the host, `path`, `runs_as`, state paths, callers, the review date
being the task's) is review's: each must match main and the host.
