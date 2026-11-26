#!/usr/bin/env python3
"""Validate faro contracts, example documents, work-type declarations and the DDL.

Usage: python3 -I scripts/validate_contracts.py [repo_root]
Needs: python3 with `jsonschema` (>= 4.18, `referencing`) and `PyYAML`. Read-only; exits 1 on any failure.

Checks:
  1. every contracts/*.json is a valid draft 2020-12 schema; every $ref resolves;
  2. contracts/examples/*.json: each instance validates (valid=true) or is rejected (valid=false);
  3. config/work-types/*.json validate against work-type.v1 and pass the loader graph rules;
  4. schemas marked x-faro-agent-facing stay inside the claude --json-schema / codex --output-schema subset;
  5. inlined copies (manual_action, report ⊇ research) equal their source;
  6. db/migrations/0001_init.sql loads into an empty SQLite DB, and every `CHECK (col IN (...))` matches the
     enum its `-- enum:` marker names;
  7. db/queries/*.sql: every sqlc query has a `-- name:` header and compiles (EXPLAIN) against that schema;
  8. contracts/api.v1.yaml: every $ref points at an existing schema location.
"""
import json
import pathlib
import re
import sqlite3
import sys

import yaml
from jsonschema import Draft202012Validator
from referencing import Registry, Resource
from referencing.jsonschema import DRAFT202012

ROOT = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else ".").resolve()
CONTRACTS = ROOT / "contracts"
FAILS = []


def fail(msg):
    FAILS.append(msg)
    print("FAIL", msg)


def ok(msg):
    print("ok  ", msg)


# ---------------------------------------------------------------- 1. schemas
schemas = {}
for p in sorted(CONTRACTS.glob("*.json")):
    doc = json.loads(p.read_text())
    schemas[p.name] = doc
    try:
        Draft202012Validator.check_schema(doc)
    except Exception as e:  # noqa: BLE001
        fail(f"{p.name}: not a valid 2020-12 schema: {e.message if hasattr(e, 'message') else e}")
        continue
    sid = doc.get("$id", "")
    if sid != "faro/" + p.name[: -len(".json")]:
        fail(f"{p.name}: $id {sid!r} != faro/{p.name[:-5]}")

resources = []
for name, doc in schemas.items():
    res = Resource.from_contents(doc, default_specification=DRAFT202012)
    resources += [(doc["$id"], res), ("faro/" + name, res)]
registry = Registry().with_resources(resources)


def validator_for(ref):
    """ref: '<$id>' or '<$id>#/<pointer>'."""
    return Draft202012Validator({"$ref": ref}, registry=registry, format_checker=Draft202012Validator.FORMAT_CHECKER)


# resolve every $ref once
def walk(node, path=""):
    if isinstance(node, dict):
        for k, v in node.items():
            yield path, k, v
            yield from walk(v, f"{path}/{k}")
    elif isinstance(node, list):
        for i, v in enumerate(node):
            yield from walk(v, f"{path}/{i}")


ref_count = 0
for name, doc in schemas.items():
    resolver = registry.resolver(base_uri=doc["$id"])
    for path, k, v in walk(doc):
        if k == "$ref":
            ref_count += 1
            try:
                resolver.lookup(v)
            except Exception as e:  # noqa: BLE001
                fail(f"{name}{path}: $ref {v} does not resolve ({e})")
ok(f"{len(schemas)} schemas checked against the 2020-12 meta-schema; {ref_count} $refs resolved")

# ---------------------------------------------------------------- 2. examples
n_ex = 0
for p in sorted((CONTRACTS / "examples").glob("*.json")):
    ex = json.loads(p.read_text())
    errs = sorted(validator_for(ex["schema"]).iter_errors(ex["instance"]), key=lambda e: list(e.path))
    n_ex += 1
    if ex["valid"] and errs:
        fail(f"examples/{p.name}: expected valid, got: " + "; ".join(f"{list(e.path)} {e.message[:160]}" for e in errs[:3]))
    elif not ex["valid"] and not errs:
        fail(f"examples/{p.name}: expected rejection ({ex.get('why')}), but it validated")
    else:
        print(f"ok   examples/{p.name}: {'valid' if ex['valid'] else 'rejected as expected: ' + errs[0].message[:100]}")
ok(f"{n_ex} example documents")

# ---------------------------------------------------------------- 3. work types
wt_schema = schemas["work-type.v1.json"]
OUTCOMES = wt_schema["x-faro-outcomes"]
CONTRACT_BY_KIND = wt_schema["x-faro-output-contract-by-kind"]
AGENT_KINDS = {"plan", "execute", "review"}
PARAMS_BY_KIND = {"integrate": {"integrate_mode", "repo_scope"}, "deploy": {"repo_scope", "paths_filter"},
                  "verify": {"repo_scope", "verify_mode"}, "deliver": {"deliver_target"}, "gate": {"gate_kind"},
                  "execute": {"read_api"}}


def producible(stage, multi):
    c, prm = stage["output_contract"], stage["params"]
    if c == "faro/gate.v1":
        outs = OUTCOMES[f"{c}#{prm['gate_kind']}"]
    elif c == "faro/integration.v1":
        outs = list(OUTCOMES[f"{c}#{prm['integrate_mode']}"]) + (["partial"] if multi and prm.get("repo_scope") == "all" else [])
    elif c == "faro/delivery.v1":
        t = prm["deliver_target"]
        outs = {"vault": ["delivered", "rejected"], "callback": ["delivered", "rejected"], "none": ["skipped"],
                "from_task": ["delivered", "rejected", "skipped"]}[t]
    else:
        outs = OUTCOMES[c]
    if stage["condition"] != "always":
        outs = list(outs) + ["skipped"]
    return set(outs)


def check_work_type(d, fname):
    errs = []
    stages = {s["id"]: s for s in d["stages"]}
    if len(stages) != len(d["stages"]):
        errs.append("duplicate stage id")
    if d["entry"] not in stages:
        errs.append("entry is not a stage")
    multi = any(k.endswith("-set") for k in d["workspace"]["kinds"])
    seen, edges_by = set(), {}
    for e in d["edges"]:
        if e["from"] not in stages:
            errs.append(f"edge from unknown stage {e['from']}")
            continue
        if (e["from"], e["on"]) in seen:
            errs.append(f"duplicate edge {e['from']}/{e['on']}")
        seen.add((e["from"], e["on"]))
        edges_by.setdefault(e["from"], []).append(e)
        if "stage" in e["to"] and e["to"]["stage"] not in stages:
            errs.append(f"edge to unknown stage {e['to']['stage']}")
        if "gate" in e["to"] and e["to"]["gate"] not in d["gate_kinds"]:
            errs.append(f"edge to gate {e['to']['gate']} not in gate_kinds")
        if e["on"] not in producible(stages[e["from"]], multi):
            errs.append(f"edge {e['from']}/{e['on']}: outcome not producible by the stage")
    for sid, s in stages.items():
        missing = producible(s, multi) - {e["on"] for e in edges_by.get(sid, [])}
        if missing:
            errs.append(f"stage {sid}: no edge for {sorted(missing)}")
        if s["output_contract"] not in CONTRACT_BY_KIND[s["kind"]]:
            errs.append(f"stage {sid}: contract {s['output_contract']} not allowed for kind {s['kind']}")
        bad = set(s["params"]) - PARAMS_BY_KIND.get(s["kind"], set())
        if bad:
            errs.append(f"stage {sid}: params {sorted(bad)} do not belong to kind {s['kind']}")
        if s["kind"] in AGENT_KINDS:
            if s["role"] is None and d["name"] != "micro":
                errs.append(f"stage {sid}: agent stage without role")
            if not s["permissions"]:
                errs.append(f"stage {sid}: agent stage without permissions")
        else:
            if s["permissions"] or s["role"] is not None or s["role_override"]:
                errs.append(f"stage {sid}: faro stage with permissions or role")
        if s["role_override"] and s["kind"] != "execute":
            errs.append(f"stage {sid}: role_override only on execute")
        if s["kind"] == "gate" and s["params"]["gate_kind"] not in d["gate_kinds"]:
            errs.append(f"stage {sid}: gate kind not in gate_kinds")
    # reachability
    reach, todo = set(), [d["entry"]]
    while todo:
        x = todo.pop()
        if x in reach:
            continue
        reach.add(x)
        todo += [e["to"]["stage"] for e in edges_by.get(x, []) if "stage" in e["to"]]
    if reach != set(stages):
        errs.append(f"unreachable stages {sorted(set(stages) - reach)}")
    # terminal outcomes
    ends = {e["to"]["outcome"] for e in d["edges"] if "end" in e["to"]}
    if ends != set(d["terminal_outcomes"]):
        errs.append(f"terminal_outcomes {sorted(d['terminal_outcomes'])} != reachable ends {sorted(ends)}")
    # gates
    if not d["has_gates"] and (d["gate_kinds"] or any("gate" in e["to"] for e in d["edges"])):
        errs.append("has_gates=false but gates are used")
    for g in d["goal_gates"]:
        for st in [g["before"]] + [r["stage"] for r in g["require"]]:
            if st not in stages:
                errs.append(f"goal gate names unknown stage {st}")
    # FR-61: nothing after `landed` reaches an agent stage
    after, todo = set(), [e["to"]["stage"] for e in d["edges"] if e["on"] == "landed" and "stage" in e["to"]]
    while todo:
        x = todo.pop()
        if x in after:
            continue
        after.add(x)
        todo += [e["to"]["stage"] for e in edges_by.get(x, []) if "stage" in e["to"]]
    if any(stages[x]["kind"] in AGENT_KINDS for x in after):
        errs.append(f"path from landed reaches an agent stage: {sorted(after)}")
    if fname != d["name"] + ".json":
        errs.append(f"file name != name {d['name']}")
    return errs


wt_validator = validator_for("faro/work-type.v1")
wt_files = sorted((ROOT / "config" / "work-types").glob("*.json"))
for p in wt_files:
    d = json.loads(p.read_text())
    errs = [f"{list(e.path)} {e.message[:160]}" for e in wt_validator.iter_errors(d)]
    if not errs:
        errs = check_work_type(d, p.name)
    if errs:
        fail(f"work-types/{p.name}: " + "; ".join(errs))
    else:
        print(f"ok   work-types/{p.name}: schema + graph rules ({len(d['stages'])} stages, {len(d['edges'])} edges)")
ok(f"{len(wt_files)} work-type declarations")

# ---------------------------------------------------------------- 4. agent-facing profile
FORBIDDEN = {"allOf", "oneOf", "not", "if", "then", "else", "dependentRequired", "dependentSchemas", "patternProperties",
             "propertyNames", "unevaluatedProperties", "unevaluatedItems", "prefixItems", "contains", "minContains",
             "maxContains", "minLength", "maxLength", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum",
             "multipleOf", "maxItems", "uniqueItems", "minProperties", "maxProperties", "const", "default",
             "$dynamicRef", "$anchor", "$dynamicAnchor"}
FORMATS = {"date-time", "time", "date", "duration", "email", "hostname", "ipv4", "ipv6", "uuid"}
BAD_PATTERN = re.compile(r"\(\?[=!<]|\\[1-9]|\\b|\\B")


def profile_errors(doc):
    errs, unions, depth_max = [], 0, 0
    if doc.get("type") != "object" or "anyOf" in doc:
        errs.append("root must be type object without anyOf")

    def visit(node, path, depth):
        nonlocal unions, depth_max
        if not isinstance(node, dict):
            return
        depth_max = max(depth_max, depth)
        for k in node:
            if k in FORBIDDEN:
                errs.append(f"{path}: keyword {k}")
        t = node.get("type")
        if isinstance(t, list):
            unions += 1
        if "anyOf" in node:
            unions += 1
            if "type" in node or "properties" in node:
                errs.append(f"{path}: anyOf next to type/properties")
        if t == "object" or (isinstance(t, list) and "object" in t):
            props = node.get("properties", {})
            if node.get("additionalProperties") is not False:
                errs.append(f"{path}: object without additionalProperties:false")
            if set(node.get("required", [])) != set(props):
                errs.append(f"{path}: required != properties")
        if "minItems" in node and node["minItems"] not in (0, 1):
            errs.append(f"{path}: minItems {node['minItems']}")
        if "format" in node and node["format"] not in FORMATS:
            errs.append(f"{path}: format {node['format']}")
        if "pattern" in node and BAD_PATTERN.search(node["pattern"]):
            errs.append(f"{path}: pattern uses lookaround/backref/\\b")
        if "enum" in node and any(isinstance(v, (dict, list)) for v in node["enum"]):
            errs.append(f"{path}: complex enum value")
        if "$ref" in node and not node["$ref"].startswith("#/$defs/"):
            errs.append(f"{path}: non-local $ref {node['$ref']}")
        for k, v in node.items():
            if k in ("properties", "$defs"):
                for pk, pv in v.items():
                    visit(pv, f"{path}/{k}/{pk}", depth + (1 if k == "properties" else 0))
            elif k == "items":
                visit(v, f"{path}/items", depth)
            elif k == "anyOf":
                for i, b in enumerate(v):
                    visit(b, f"{path}/anyOf/{i}", depth)

    visit(doc, "", 0)
    # recursion: $defs reference graph must be acyclic
    defs = doc.get("$defs", {})
    graph = {k: {v[len("#/$defs/"):] for _, kk, v in walk(d) if kk == "$ref"} for k, d in defs.items()}

    def cyclic(n, stack):
        if n in stack:
            return True
        return any(cyclic(m, stack | {n}) for m in graph.get(n, ()))

    if any(cyclic(k, frozenset()) for k in graph):
        errs.append("recursive $defs")
    if unions > 16:
        errs.append(f"{unions} union-typed parameters > 16 (Claude limit)")
    if depth_max > 10:
        errs.append(f"nesting depth {depth_max} > 10 (OpenAI limit)")
    return errs, unions, depth_max


agent_facing = [n for n, d in schemas.items() if d.get("x-faro-agent-facing")]
for n in sorted(agent_facing):
    errs, unions, depth = profile_errors(schemas[n])
    if errs:
        fail(f"{n}: agent-facing profile: " + "; ".join(errs))
    else:
        print(f"ok   {n}: agent-facing profile (unions {unions}/16, depth {depth}/10, optional 0/24)")
ok(f"{len(agent_facing)} agent-facing schemas")

# ---------------------------------------------------------------- 5. inlined copies
strip = lambda d: {k: v for k, v in d.items() if k not in ("$schema", "$id", "title", "description") and not k.startswith("x-")}
ma = strip(schemas["manual-action.v1.json"])
dev_ma = {k: v for k, v in schemas["result.dev.v1.json"]["$defs"]["manual_action"].items() if k != "description"}
if ma != dev_ma:
    fail("result.dev.v1 $defs.manual_action differs from manual-action.v1")
rs, rp = schemas["result.research.v1.json"], schemas["result.report.v1.json"]
for k, v in rs["properties"].items():
    if rp["properties"].get(k) != v:
        fail(f"result.report.v1 property {k} differs from result.research.v1")
if not set(rs["required"]) <= set(rp["required"]) or rs["$defs"] != rp["$defs"]:
    fail("result.report.v1 is not a superset of result.research.v1")
ok("inlined copies match their sources")

# ---------------------------------------------------------------- 6. DDL
ddl_path = ROOT / "db" / "migrations" / "0001_init.sql"
ddl = ddl_path.read_text()
up = ddl.split("-- +goose Down")[0]
up = "\n".join(l for l in up.splitlines() if not l.strip().startswith("-- +goose"))
con = sqlite3.connect(":memory:")
con.execute("PRAGMA foreign_keys = ON")
try:
    con.executescript(up)
    tables = [r[0] for r in con.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name NOT GLOB 'task_search_*' ORDER BY name")]
    ok(f"DDL loads into :memory: (sqlite {sqlite3.sqlite_version}); {len(tables)} tables")
except sqlite3.Error as e:
    fail(f"DDL does not load: {e}")
    tables = []
if "-- +goose Down" in ddl:
    con2 = sqlite3.connect(":memory:")
    try:
        con2.executescript(up)
        down = "\n".join(l for l in ddl.split("-- +goose Down")[1].splitlines() if not l.strip().startswith("-- +goose"))
        con2.executescript(down)
        left = [r[0] for r in con2.execute("SELECT name FROM sqlite_master WHERE type IN ('table','index','trigger') AND name NOT LIKE 'sqlite_%'")]
        if left:
            fail(f"goose Down leaves objects: {left}")
        else:
            ok("goose Down drops everything")
    except sqlite3.Error as e:
        fail(f"goose Down fails: {e}")


def resolve_enum(ref):
    file, ptr = ref.split("#")
    node = schemas[file]
    for part in ptr.strip("/").split("/"):
        node = node[int(part)] if isinstance(node, list) else node[part]
    while "$ref" in node and "enum" not in node:
        f2, p2 = node["$ref"].split("#") if not node["$ref"].startswith("#") else (file, node["$ref"][1:])
        node = schemas[f2 or file]
        for part in p2.strip("/").split("/"):
            node = node[int(part)] if isinstance(node, list) else node[part]
    return [v for v in node["enum"] if v is not None]


check_re = re.compile(r"CHECK\s*\(\s*(\w+)\s+IN\s*\(\s*('[^)]*)\)\s*\)[ \t]*\)?[ \t]*,?[ \t]*(--[^\n]*)?")
n_checks = 0
for m in check_re.finditer(up):
    i = up.count("\n", 0, m.start()) + 1
    n_checks += 1
    col, vals, rest = m.group(1), [v.strip().strip("'") for v in m.group(2).replace("\n", " ").split(",")], m.group(3) or ""
    mk = re.search(r"--\s*enum:\s*(\S+)", rest)
    if not mk:
        fail(f"0001_init.sql:{i}: CHECK on {col} without `-- enum:` marker")
        continue
    if mk.group(1) == "local":
        continue
    want = resolve_enum(mk.group(1))
    if sorted(vals) != sorted(want):
        fail(f"0001_init.sql:{i}: CHECK {col} {sorted(set(vals) ^ set(want))} differ from {mk.group(1)}")
ok(f"{n_checks} enum CHECKs compared with their schema enums")
json_cols = [l for l in up.splitlines() if re.search(r"\b\w+_json\b\s+TEXT", l)]
for l in json_cols:
    if "schema:" not in l or "json_valid" not in l:
        fail(f"JSON column without `schema:` comment or json_valid CHECK: {l.strip()}")
ok(f"{len(json_cols)} JSON columns name their schema")

# ---------------------------------------------------------------- 7. sqlc queries compile against the schema
n_q = 0
for p in sorted((ROOT / "db" / "queries").glob("*.sql")):
    blocks = re.split(r"^-- name: ", p.read_text(), flags=re.M)[1:]
    for b in blocks:
        header, _, body = b.partition("\n")
        qname, kind = header.split()[:2]
        if kind not in (":one", ":many", ":exec", ":execrows"):
            fail(f"{p.name}: {qname}: bad sqlc kind {kind}")
        sql = re.sub(r"sqlc\.n?arg\((\w+)\)", r":\1", body)
        try:
            con.execute("EXPLAIN " + sql.strip().rstrip(";"), {k: None for k in re.findall(r":(\w+)", sql)})
            n_q += 1
        except sqlite3.Error as e:
            fail(f"{p.name}: {qname}: {e}")
ok(f"{n_q} sqlc queries compile against the schema")

# ---------------------------------------------------------------- 8. OpenAPI refs
api = yaml.safe_load((CONTRACTS / "api.v1.yaml").read_text())
n_api = 0
for path, k, v in walk(api):
    if k == "$ref" and not v.startswith("#"):
        n_api += 1
        file, _, ptr = v.partition("#")
        file = file.removeprefix("./")
        if file not in schemas:
            fail(f"api.v1.yaml{path}: unknown file {file}")
            continue
        try:
            registry.resolver(base_uri="faro/" + file).lookup("#" + ptr if ptr else "")
        except Exception as e:  # noqa: BLE001
            fail(f"api.v1.yaml{path}: {v} does not resolve ({e})")
ok(f"api.v1.yaml: {len(api['paths'])} paths, {n_api} schema refs resolve")

print()
if FAILS:
    print(f"{len(FAILS)} FAILURE(S)")
    sys.exit(1)
print("ALL CHECKS PASSED")
