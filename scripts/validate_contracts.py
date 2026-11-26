#!/usr/bin/env python3
"""Validate faro's Ф3 contracts, examples, work-type declarations, migration and queries. Uses no regular expressions.

Usage: python3 -I scripts/validate_contracts.py [repo_root]
Needs: python3 with `jsonschema` (>= 4.18, `referencing`) and `PyYAML`. Read-only; exits 1 on any failure.
Temporary design-time tooling: Go tests replace it in Ф3 step 1 (phase-3-slice.md, ADR-0003).

Checks:
  1. contracts/*.json are valid draft 2020-12 schemas with $id = faro/<file stem>; no regex keyword (`pattern`,
     `patternProperties`) anywhere under contracts/ (vendored hostres included) or config/; no future-phase
     machinery (contracts/next, db/queries/next, config/work-types/next, migrations after 0001);
  2. every $ref resolves;
  3. examples validate or are rejected as declared (a variant is a JSON merge patch over a valid base example);
     formats date-time, uuid, uri, hostname are checked structurally;
  4. work-type declarations pass the schema and the loader graph rules;
  5. schemas marked x-faro-agent-facing stay inside the claude --json-schema / codex --output-schema subset;
  6. db/migrations/0001_init.sql loads into an empty SQLite DB; every enum-like `IN (...)` list carries an `-- enum:`
     marker equal to its schema enum; JSON columns name a schema; Down drops everything;
  7. db/queries/*.sql compile against it;
  8. contracts/api.v1.yaml: every $ref resolves;
  9. hostres pin, both directions: contracts/hostres/v1 equals PIN.json and ~/dev/hostres/contracts/v1; every hostres
     fixture is strict against it; outbound, faro's lease requests are valid pinned requests and faro's narrowed request
     rejects what hostres rejects; inbound, every hostres lease view, wait status and warning event projected by
     ADR-0001 §9 validates against faro's projections, unknown values included.
"""
import copy
import datetime
import hashlib
import json
import os
import pathlib
import sqlite3
import sys
import urllib.parse
import uuid

import yaml
from jsonschema import Draft202012Validator, FormatChecker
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


def walk(node, path=""):
    if isinstance(node, dict):
        for k, v in node.items():
            yield path, k, v
            yield from walk(v, f"{path}/{k}")
    elif isinstance(node, list):
        for i, v in enumerate(node):
            yield from walk(v, f"{path}/{i}")


# ---------------------------------------------------------------- formats (no regex)
FORMATS = FormatChecker(formats=())


@FORMATS.checks("date-time", raises=ValueError)
def _dt(s):
    if not isinstance(s, str):
        return True
    if len(s) < 20 or s[10] != "T" or not s.endswith("Z"):
        return False
    datetime.datetime.fromisoformat(s[:-1] + "+00:00")
    return True


@FORMATS.checks("uuid", raises=ValueError)
def _uuid(s):
    return not isinstance(s, str) or (len(s) == 36 and str(uuid.UUID(s)) == s)


@FORMATS.checks("uri")
def _uri(s):
    if not isinstance(s, str):
        return True
    u = urllib.parse.urlsplit(s)
    return u.scheme in ("unix", "http", "https") and (bool(u.netloc) or u.path.startswith("/"))


@FORMATS.checks("hostname")
def _host(s):
    if not isinstance(s, str):
        return True
    return 0 < len(s) <= 253 and all(0 < len(l) <= 63 and l[0] != "-" and l[-1] != "-" and all(c.isalnum() or c == "-" for c in l)
                                     for l in s.split("."))


# ---------------------------------------------------------------- 1. schemas, regex keywords, no future-phase machinery
live = {p.name: json.loads(p.read_text()) for p in sorted(CONTRACTS.glob("*.json"))}
HV1 = CONTRACTS / "hostres" / "v1"
HOSTRES_DOCS = {p.name: json.loads(p.read_text()) for p in sorted(HV1.glob("*.schema.json"))}
for name, doc in live.items():
    try:
        Draft202012Validator.check_schema(doc)
    except Exception as e:  # noqa: BLE001
        fail(f"{name}: not a valid 2020-12 schema: {getattr(e, 'message', e)}")
    if doc.get("$id") != "faro/" + name[: -len(".json")]:
        fail(f"{name}: $id {doc.get('$id')!r} != faro/{name[:-5]}")
n_regex = 0
for base in (CONTRACTS, ROOT / "config"):
    for p in sorted(base.rglob("*.json")):
        for path, k, v in walk(json.loads(p.read_text())):
            if k in ("pattern", "patternProperties") and isinstance(v, (str, dict)):
                n_regex += 1
                fail(f"{p.relative_to(ROOT)}{path}: regex keyword {k} (NFR-19)")
gone = [d for d in ("contracts/next", "db/queries/next", "config/work-types/next") if (ROOT / d).exists()]
gone += [p.name for p in sorted((ROOT / "db" / "migrations").glob("*.sql")) if not p.name.startswith("0001")]
if gone:
    fail(f"future-phase machinery present (step 06 cut, G-16): {gone}")
ok(f"{len(live)} schemas checked against the 2020-12 meta-schema; regex keywords: {n_regex}; future-phase files: {len(gone)}")


# ---------------------------------------------------------------- 2. refs
def registry():
    res = []
    for name, doc in live.items():
        r = Resource.from_contents(doc, default_specification=DRAFT202012)
        res += [(doc["$id"], r), ("faro/" + name, r)]
    res += [(d["$id"], Resource.from_contents(d, default_specification=DRAFT202012)) for d in HOSTRES_DOCS.values()]
    return Registry().with_resources(res)


REG = registry()
n_ref = 0
for name, doc in live.items():
    resolver = REG.resolver(base_uri=doc["$id"])
    for path, k, v in walk(doc):
        if k == "$ref" and isinstance(v, str):
            n_ref += 1
            try:
                resolver.lookup(v)
            except Exception as e:  # noqa: BLE001
                fail(f"{name}{path}: $ref {v} does not resolve ({e})")
ok(f"{n_ref} $refs resolve")


def validator_for(ref):
    return Draft202012Validator({"$ref": ref}, registry=REG, format_checker=FORMATS)


def resolve(ptr):
    file, _, p = ptr.partition("#")
    node = live[file]
    for part in [x for x in p.split("/") if x]:
        node = node[int(part)] if isinstance(node, list) else node[part]
    return node


# ---------------------------------------------------------------- 3. examples
def merge_patch(target, patch):
    """RFC 7386: objects merge, null deletes, anything else replaces."""
    if not isinstance(patch, dict):
        return copy.deepcopy(patch)
    out = copy.deepcopy(target) if isinstance(target, dict) else {}
    for k, v in patch.items():
        if v is None:
            out.pop(k, None)
        else:
            out[k] = merge_patch(out.get(k), v)
    return out


def example_instance(ex):
    """A variant is {base: <valid example file>, patch: <merge patch>}; the base must itself be a valid example."""
    if "base" not in ex:
        return ex["instance"]
    base = json.loads((CONTRACTS / "examples" / ex["base"]).read_text())
    if not base["valid"] or "base" in base:
        fail(f"examples: base {ex['base']} must be a valid, non-variant example")
    return merge_patch(base["instance"], ex["patch"])


n_ex = 0
for p in sorted((CONTRACTS / "examples").glob("*.json")):
    ex = json.loads(p.read_text())
    ex["instance"] = example_instance(ex)
    errs = sorted(validator_for(ex["schema"]).iter_errors(ex["instance"]), key=lambda e: list(e.path))
    n_ex += 1
    if p.name.endswith(".invalid.json") == ex["valid"]:
        fail(f"examples/{p.name}: file name and `valid` disagree")
    if ex["valid"] and errs:
        fail(f"examples/{p.name}: expected valid, got: " + "; ".join(f"{list(e.path)} {e.message[:160]}" for e in errs[:3]))
    elif not ex["valid"] and not errs:
        fail(f"examples/{p.name}: expected rejection ({ex.get('why')}), but it validated")
    else:
        print(f"ok   examples/{p.name}: {'valid' if ex['valid'] else 'rejected as expected: ' + errs[0].message[:90]}")
ok(f"{n_ex} example documents")

# ---------------------------------------------------------------- 4. work types
WT = live["work-type.v1.json"]


def check_work_type(d, fname):
    errs, stages = [], {s["id"]: s for s in d["stages"]}
    if len(stages) != len(d["stages"]):
        errs.append("duplicate stage id")
    if d["entry"] not in stages:
        errs.append("entry is not a stage")
    seen, nexts, ends = set(), {}, set()
    for e in d["edges"]:
        to, src = e["to"], stages.get(e["from"])
        if sum(v is not None for v in to.values()) != 1:
            errs.append(f"edge {e['from']}/{e['on']}: exactly one of stage, gate, end")
        if src is None:
            errs.append(f"edge from unknown stage {e['from']}")
            continue
        if (e["from"], e["on"]) in seen:
            errs.append(f"duplicate edge {e['from']}/{e['on']}")
        seen.add((e["from"], e["on"]))
        if to["stage"] is not None:
            if to["stage"] not in stages:
                errs.append(f"edge to unknown stage {to['stage']}")
            nexts.setdefault(e["from"], []).append(to["stage"])
        if to["gate"] is not None and to["gate"] not in d["gate_kinds"]:
            errs.append(f"edge to gate {to['gate']} not in gate_kinds")
        if to["end"] is not None:
            ends.add(to["end"])
        if e["on"] not in WT["x-faro-outcomes"].get(src["output_contract"], []):
            errs.append(f"edge {e['from']}/{e['on']}: outcome not producible")
    for sid, s in stages.items():
        missing = set(WT["x-faro-outcomes"].get(s["output_contract"], [])) - {on for f, on in seen if f == sid}
        if missing:
            errs.append(f"stage {sid}: no edge for {sorted(missing)}")
        if s["output_contract"] not in WT["x-faro-output-contract-by-kind"][s["kind"]]:
            errs.append(f"stage {sid}: contract {s['output_contract']} not allowed for kind {s['kind']}")
        if set(s["params"]) - set(WT["x-faro-params-by-kind"][s["kind"]]):
            errs.append(f"stage {sid}: params do not belong to kind {s['kind']}")
        agent = s["kind"] == "execute"
        if agent and (s["role"] is None or not s["permissions"]):
            errs.append(f"stage {sid}: agent stage without role or permissions")
        if not agent and (s["permissions"] or s["role"] is not None or s["role_override"]):
            errs.append(f"stage {sid}: faro stage with permissions or role")
    reach, todo = set(), [d["entry"]]
    while todo:
        x = todo.pop()
        if x not in reach:
            reach.add(x)
            todo += nexts.get(x, [])
    if reach != set(stages):
        errs.append(f"unreachable stages {sorted(set(stages) - reach)}")
    if ends != set(d["terminal_outcomes"]):
        errs.append(f"terminal_outcomes {sorted(d['terminal_outcomes'])} != reachable {sorted(ends)}")
    for a in d["intake"]["aliases"]:
        if d["workspace"][a["repos"]] is None:
            errs.append(f"alias {a['name']}: repo count {a['repos']} not allowed by workspace")
    if fname != d["name"] + ".json":
        errs.append(f"file name != name {d['name']}")
    return errs


alias_names, n_wt = {}, 0
for p in sorted((ROOT / "config" / "work-types").glob("*.json")):
    d = json.loads(p.read_text())
    errs = [f"{list(e.path)} {e.message[:160]}" for e in validator_for("faro/work-type.v1").iter_errors(d)] or check_work_type(d, p.name)
    for a in d.get("intake", {}).get("aliases", []):
        if a["name"] in alias_names:
            errs.append(f"alias {a['name']} also in {alias_names[a['name']]}")
        alias_names[a["name"]] = d["name"]
    n_wt += 1
    if errs:
        fail(f"{p.relative_to(ROOT)}: " + "; ".join(errs))
    else:
        print(f"ok   {p.relative_to(ROOT)}: schema + graph rules ({len(d['stages'])} stages, {len(d['edges'])} edges)")
ok(f"{n_wt} work-type declarations")

# ---------------------------------------------------------------- 5. agent-facing profile
FORBIDDEN = {"allOf", "oneOf", "not", "if", "then", "else", "dependentRequired", "dependentSchemas", "propertyNames",
             "unevaluatedProperties", "unevaluatedItems", "prefixItems", "contains", "minContains", "maxContains", "minLength",
             "maxLength", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf", "maxItems", "uniqueItems",
             "minProperties", "maxProperties", "const", "default", "$dynamicRef", "$anchor", "$dynamicAnchor"}
FORMAT_OK = {"date-time", "time", "date", "duration", "email", "hostname", "ipv4", "ipv6", "uuid"}


def profile_errors(doc):
    errs, unions, depth_max = [], 0, 0
    if doc.get("type") != "object" or "anyOf" in doc:
        errs.append("root must be type object without anyOf")

    def visit(node, path, depth):
        nonlocal unions, depth_max
        if not isinstance(node, dict):
            return
        depth_max = max(depth_max, depth)
        errs.extend(f"{path}: keyword {k}" for k in node if k in FORBIDDEN)
        t = node.get("type")
        unions += isinstance(t, list) + ("anyOf" in node)
        if "anyOf" in node and ("type" in node or "properties" in node):
            errs.append(f"{path}: anyOf next to type/properties")
        if t == "object" or (isinstance(t, list) and "object" in t):
            if node.get("additionalProperties") is not False:
                errs.append(f"{path}: object without additionalProperties:false")
            if set(node.get("required", [])) != set(node.get("properties", {})):
                errs.append(f"{path}: required != properties")
        if node.get("minItems", 0) not in (0, 1):
            errs.append(f"{path}: minItems {node['minItems']}")
        if "format" in node and node["format"] not in FORMAT_OK:
            errs.append(f"{path}: format {node['format']}")
        if any(isinstance(v, (dict, list)) for v in node.get("enum", [])):
            errs.append(f"{path}: complex enum value")
        if "$ref" in node and not node["$ref"].startswith("#/$defs/"):
            errs.append(f"{path}: non-local $ref {node['$ref']}")
        for k, v in node.items():
            if k in ("properties", "$defs"):
                for pk, pv in v.items():
                    visit(pv, f"{path}/{k}/{pk}", depth + (k == "properties"))
            elif k == "items":
                visit(v, f"{path}/items", depth)
            elif k == "anyOf":
                for i, b in enumerate(v):
                    visit(b, f"{path}/anyOf/{i}", depth)

    visit(doc, "", 0)
    if unions > 16:
        errs.append(f"{unions} union-typed parameters > 16 (Claude limit)")
    if depth_max > 10:
        errs.append(f"nesting depth {depth_max} > 10 (OpenAI limit)")
    return errs, unions, depth_max


agent_facing = sorted(n for n, d in live.items() if d.get("x-faro-agent-facing"))
for n in agent_facing:
    errs, unions, depth = profile_errors(live[n])
    if errs:
        fail(f"{n}: agent-facing profile: " + "; ".join(errs))
    else:
        print(f"ok   {n}: agent-facing profile (unions {unions}/16, depth {depth}/10)")
ok(f"{len(agent_facing)} agent-facing schemas ({', '.join(agent_facing)})")


# ---------------------------------------------------------------- 6. migration
def enum_values(ptr):
    node = resolve(ptr)
    while "enum" not in node and "$ref" in node:
        ref = node["$ref"]
        node = resolve(ref if not ref.startswith("#") else ptr.split("#")[0] + ref)
    return [v for v in node["enum"] if v is not None]


def ident_before(text, k):
    j = k
    while j > 0 and text[j - 1] in " \t\n":
        j -= 1
    i = j
    while i > 0 and (text[i - 1].isalnum() or text[i - 1] == "_"):
        i -= 1
    return text[i:j]


def in_lists(text):
    """Yield (column, [values], marker or None, line number) for every `col IN ('a', ...)` in text."""
    k = text.find(" IN (")
    while k != -1:
        start = k + len(" IN (")
        end = text.find(")", start)
        raw = [v.strip() for v in text[start:end].replace("\n", " ").split(",")]
        line_end = text.find("\n", end)
        line = text[end: line_end if line_end != -1 else len(text)]
        m = line.find("-- enum:")
        marker = line[m + len("-- enum:"):].split()[0] if m != -1 else None
        if raw and all(len(v) >= 2 and v[0] == "'" and v[-1] == "'" for v in raw):
            yield ident_before(text, k), [v[1:-1] for v in raw], marker, text.count("\n", 0, k) + 1
        k = text.find(" IN (", end)


def goose_part(sql, part):
    body = sql.split("-- +goose Down")[0 if part == "up" else 1]
    return "\n".join(l for l in body.splitlines() if not l.strip().startswith("-- +goose"))


MIG = ROOT / "db" / "migrations" / "0001_init.sql"
sql = MIG.read_text()
up = goose_part(sql, "up")
db = sqlite3.connect(":memory:")
db.executescript(up)
tables = [r[0] for r in db.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")]
ok(f"0001_init.sql: Up loads (sqlite {sqlite3.sqlite_version}); {len(tables)} tables: {', '.join(tables)}")
n_checks, n_json, enum_cols = 0, 0, set()
for col, vals, marker, line in in_lists(up):
    n_checks += 1
    if marker is None:
        fail(f"0001:{line}: IN list on {col} without `-- enum:` marker")
        continue
    if marker == "local":
        continue
    enum_cols.add(col)
    try:
        want = enum_values(marker)
    except (KeyError, IndexError) as e:
        fail(f"0001:{line}: marker {marker} does not resolve ({e})")
        continue
    if sorted(vals) != sorted(want):
        fail(f"0001:{line}: {col} {sorted(set(vals) ^ set(want))} differ from {marker}")
for l in up.splitlines():
    if "_json " in l and " TEXT" in l:
        n_json += 1
        if "schema:" not in l or "json_valid" not in l:
            fail(f"0001: JSON column without `schema:` comment or json_valid: {l.strip()}")
for t in tables:
    ddl = db.execute("SELECT sql FROM sqlite_master WHERE name = ?", (t,)).fetchone()[0]
    for (c,) in db.execute(f"SELECT name FROM pragma_table_info('{t}')").fetchall():
        if c in enum_cols and f"{c} IN (" not in ddl:
            fail(f"{t}.{c} is an enum column elsewhere but has no CHECK here")
if db.execute("PRAGMA integrity_check").fetchone()[0] != "ok" or db.execute("PRAGMA foreign_key_check").fetchall():
    fail("integrity_check or foreign_key_check failed")
ok(f"{n_checks} enum-like IN lists carry a marker and match their schema enum; {n_json} JSON columns name their schema")
down = sqlite3.connect(":memory:")
down.executescript(up)
down.executescript(goose_part(sql, "down"))
left = [r[0] for r in down.execute("SELECT name FROM sqlite_master WHERE type IN ('table','index') AND name NOT LIKE 'sqlite_%'")]
if left:
    fail(f"0001 Down leaves objects: {left}")
else:
    ok("0001 Down drops everything")


# ---------------------------------------------------------------- 7. queries
def sqlc_params(body):
    out, names, k = [], [], 0
    while True:
        j = body.find("sqlc.", k)
        if j == -1:
            out.append(body[k:])
            break
        a = body.find("(", j)
        b = body.find(")", a)
        out.append(body[k:j] + ":" + body[a + 1:b])
        names.append(body[a + 1:b])
        k = b + 1
    return "".join(out), names


n_q = 0
for p in sorted((ROOT / "db" / "queries").glob("*.sql")):
    text = p.read_text()
    for b in text.split("\n-- name: ")[1:]:
        header, _, body = b.partition("\n")
        qname, kind = header.split()[:2]
        if kind not in (":one", ":many", ":exec", ":execrows"):
            fail(f"{p.name}: {qname}: bad sqlc kind {kind}")
        q, names = sqlc_params(body)
        try:
            db.execute("EXPLAIN " + q.strip().rstrip(";"), {k: None for k in names})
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
        if file not in live:
            fail(f"api.v1.yaml{path}: unknown file {file}")
            continue
        try:
            REG.resolver(base_uri="faro/" + file).lookup("#" + ptr if ptr else "")
        except Exception as e:  # noqa: BLE001
            fail(f"api.v1.yaml{path}: {v} does not resolve ({e})")
ops = sum(1 for p in api["paths"].values() for m in p if m in ("get", "post", "put", "delete", "patch"))
ok(f"api.v1.yaml: {ops} operations on {len(api['paths'])} paths, {n_api} schema refs resolve")

# ---------------------------------------------------------------- 9. hostres pin, both directions (X-10)
pin = json.loads((CONTRACTS / "hostres" / "PIN.json").read_text())
vend = {p.name for p in HV1.glob("*.json")}
if vend != set(pin["files"]):
    fail(f"hostres pin: vendored files {sorted(vend ^ set(pin['files']))} differ from PIN.json")
for name, sha in pin["files"].items():
    if (HV1 / name).exists() and hashlib.sha256((HV1 / name).read_bytes()).hexdigest() != sha:
        fail(f"hostres pin: contracts/hostres/v1/{name} was edited (sha256 differs from PIN.json)")
HR_ROOT = pathlib.Path(os.environ.get("HOSTRES_ROOT", str(pathlib.Path.home() / "dev/hostres")))
HR_EX = HR_ROOT / "contracts" / "examples"
if (HR_ROOT / "contracts" / "v1").is_dir():
    theirs = {p.name: p.read_bytes() for p in (HR_ROOT / "contracts" / "v1").glob("*.schema.json")}
    drift = sorted(n for n in set(theirs) | vend if n not in theirs or n not in vend or theirs[n] != (HV1 / n).read_bytes())
    if drift:
        fail(f"hostres pin: {HR_ROOT}/contracts/v1 moved past pin {pin['commit'][:7]} ({drift}): re-vendor (ADR-0003 §11)")
    else:
        ok(f"hostres pin: {len(vend)} vendored schemas equal {HR_ROOT}/contracts/v1 (pin {pin['commit'][:7]})")
else:
    print(f"skip hostres checkout compare: {HR_ROOT} not found; vendored pin {pin['commit'][:7]} used")

hc = HOSTRES_DOCS["common.schema.json"]["$defs"]
fc = live["common.v1.json"]["$defs"]
for mine, theirs_ in (("hostres_wait_reason", "wait_reason"), ("hostres_lease_state", "lease_state"), ("hostres_end_reason", "end_reason")):
    if set(fc[mine]["enum"]) - {"unknown"} != set(hc[theirs_]["enum"]) or "unknown" not in fc[mine]["enum"]:
        fail(f"hostres pin: common.v1 {mine} must be hostres {theirs_} + unknown")
if set(fc["hostres_resource"]["enum"]) != set(hc["resource"]["enum"]):
    fail("hostres pin: hostres_resource != hostres resource")
if set(fc["hostres_wait_ms_by_reason"]["properties"]) - {"unknown"} != set(hc["wait_ms_by_reason"]["properties"]):
    fail("hostres pin: hostres_wait_ms_by_reason keys must be hostres wait_ms_by_reason keys + unknown")
if not set(fc["hostres_class"]["enum"]) <= set(hc["class"]["enum"]) or "interactive" in fc["hostres_class"]["enum"]:
    fail("hostres pin: hostres_class must be a subset of hostres class without interactive")
if not set(fc["hostres_gpu"]["enum"]) <= set(hc["gpu"]["enum"]):
    fail("hostres pin: hostres_gpu not a subset of hostres gpu")

HREG = Registry().with_resources([(d["$id"], Resource.from_contents(d, default_specification=DRAFT202012)) for d in HOSTRES_DOCS.values()])


def hostres_validator(name):
    return Draft202012Validator(HOSTRES_DOCS[name], registry=HREG, format_checker=FORMATS)


# outbound 1: every lease request in a valid faro example is a valid pinned hostres lease-request
lr_v = hostres_validator("lease-request.schema.json")
n_out = 0
for p in sorted((CONTRACTS / "examples").glob("*.json")):
    ex = json.loads(p.read_text())
    ex["instance"] = example_instance(ex)
    reqs = [v for _, k, v in walk(ex["instance"]) if k == "lease_request" and isinstance(v, dict)]
    if ex["schema"].endswith("/hostres_lease_request"):
        reqs.append(ex["instance"])
    for r in reqs:
        n_out += 1
        errs = list(lr_v.iter_errors(r))
        if ex["valid"] and errs:
            fail(f"hostres pin (outbound): {p.name}: rejected by the pinned lease-request: {errs[0].message[:120]}")

# inbound projections (runtime rule: unknown fields dropped, unknown daemon-sent enum values → unknown)
WAIT_KEYS = set(hc["wait_ms_by_reason"]["properties"])
USAGE_KEYS = set(HOSTRES_DOCS["usage-summary.schema.json"]["properties"])
KNOWN = {k: set(fc[k]["enum"]) for k in ("hostres_wait_reason", "hostres_lease_state", "hostres_end_reason", "hostres_resource")}


def p_enum(v, k):
    return v if v in KNOWN[k] else "unknown"


def p_ms(m):
    out = {}
    for k, v in (m or {}).items():
        kk = k if k in WAIT_KEYS else "unknown"
        out[kk] = out.get(kk, 0) + v
    return out


def p_usage(u):
    return None if u is None else {k: v for k, v in u.items() if k in USAGE_KEYS}


def p_wait(w):
    return {"position": w["position"], "class_position": w["class_position"], "eligible_wait_ms": w["eligible_wait_ms"],
            "wait_deadline_at": w["wait_deadline_at"], "wait_ms_by_reason": p_ms(w["wait_ms_by_reason"]),
            "reasons": [{"reason": p_enum(r["reason"], "hostres_wait_reason"),
                         "resource": r["resource"] if r["resource"] in KNOWN["hostres_resource"] else None,
                         "short_by": r["short_by"], "blocked_by": r["blocked_by"], "eta_at": r["eta_at"]} for r in w["reasons"]]}


def p_lease(lv):
    er = lv.get("end_reason")
    return {"lease_id": lv["lease_id"], "session_id": lv["session_id"], "rev": lv["rev"], "state": p_enum(lv["state"], "hostres_lease_state"),
            "end_reason": None if er is None else p_enum(er, "hostres_end_reason"), "confirmed": "confirmed_at" in lv,
            "waited_ms": lv.get("waited_ms"), "wait_ms_by_reason": p_ms(lv.get("wait_ms_by_reason")), "usage": p_usage(lv.get("usage"))}


def p_event(e):
    return {"host_id": e["host_id"], "instance_id": e["instance_id"], "event_id": e["event_id"], "seq": e["seq"], "kind": e["kind"],
            "severity": e["severity"], "lease_id": e.get("lease_id")}


FARO = {k: validator_for(f"faro/common.v1#/$defs/{k}") for k in ("hostres_wait", "hostres_lease", "hostres_event_ref")}
counts = {"strict": 0, "hostres_wait": 0, "hostres_lease": 0, "hostres_event_ref": 0, "terminal_with_usage": 0}


def check_projection(kind, obj, where):
    counts[kind] += 1
    errs = list(FARO[kind].iter_errors(obj))
    if errs:
        fail(f"hostres pin (inbound): {where} → {kind}: {list(errs[0].path)} {errs[0].message[:120]}")


if HR_EX.is_dir():
    fixtures = {}
    for sd in sorted(x for x in HR_EX.iterdir() if x.is_dir()):
        schema = sd.name + ".schema.json"
        if schema not in HOSTRES_DOCS:
            fail(f"hostres pin: fixture dir {sd.name} has no vendored schema")
            continue
        v = hostres_validator(schema)
        for p in sorted(sd.glob("*.json")):
            inst = json.loads(p.read_text())
            bad = list(v.iter_errors(inst))
            counts["strict"] += 1
            if p.name.startswith("invalid-") != bool(bad):
                fail(f"hostres pin (strict): {sd.name}/{p.name} {'accepted' if not bad else 'rejected: ' + bad[0].message[:100]} by the vendored schema")
            if not p.name.startswith("invalid-"):
                fixtures.setdefault(sd.name, []).append((p.name, inst))
    # outbound 2: faro's narrowed request accepts hostres's faro fixtures and rejects every invalid hostres request
    fv = validator_for("faro/common.v1#/$defs/hostres_lease_request")
    for p in sorted((HR_EX / "lease-request").glob("*.json")):
        inst = json.loads(p.read_text())
        acc = not list(fv.iter_errors(inst))
        if p.name.startswith("invalid-") and acc:
            fail(f"hostres pin (outbound): faro accepts lease-request/{p.name}, which hostres rejects")
        if p.name.startswith("faro-") and not acc:
            fail(f"hostres pin (outbound): faro rejects hostres fixture lease-request/{p.name}")
        if inst.get("class") == "interactive" and acc:
            fail(f"hostres pin (outbound): faro accepts an interactive request ({p.name})")
    for n, w in fixtures.get("wait-status", []):
        check_projection("hostres_wait", p_wait(w), f"wait-status/{n}")
    for n, lv in fixtures.get("lease", []):
        if "wait" in lv:
            check_projection("hostres_wait", p_wait(lv["wait"]), f"lease/{n}.wait")
        pl = p_lease(lv)
        check_projection("hostres_lease", pl, f"lease/{n}")
        # G-10: every terminal view of a granted lease carries waits and usage, whatever ended it
        if lv["state"] in ("released", "expired", "revoked") and "granted_at" in lv:
            counts["terminal_with_usage"] += 1
            if pl["usage"] is None or pl["waited_ms"] is None:
                fail(f"hostres pin (inbound): lease/{n} is terminal after a grant but lacks usage or waited_ms")
    for n, e in fixtures.get("event", []):
        if e["severity"] in ("warning", "alert"):
            check_projection("hostres_event_ref", p_event(e), f"event/{n}")
    # unknown values: the pin rejects them strictly, the projection keeps them as `unknown`
    if fixtures.get("wait-status") and fixtures.get("lease"):
        w = copy.deepcopy(fixtures["wait-status"][0][1])
        w["reasons"][0]["reason"] = "reason_from_a_later_minor"
        w["wait_ms_by_reason"]["reason_from_a_later_minor"] = 5
        if not list(hostres_validator("wait-status.schema.json").iter_errors(w)):
            fail("hostres pin: an unknown wait reason passes the vendored schema (expected a strict rejection)")
        pw = p_wait(w)
        if pw["reasons"][0]["reason"] != "unknown" or pw["wait_ms_by_reason"].get("unknown", 0) < 5:
            fail("hostres pin: projection did not map an unknown wait reason to unknown")
        check_projection("hostres_wait", pw, "wait-status with an unknown reason")
        lv = copy.deepcopy(fixtures["lease"][0][1])
        lv["state"], lv["future_field"] = "state_from_a_later_minor", 1
        check_projection("hostres_lease", p_lease(lv), "lease view with an unknown state and field")
    ok(f"hostres pin: {counts['strict']} hostres fixtures strict against the pin; outbound {n_out} faro lease requests valid, "
       f"hostres lease-request fixtures accepted/rejected by faro as hostres does; inbound {counts['hostres_wait']} wait, "
       f"{counts['hostres_lease']} lease view ({counts['terminal_with_usage']} terminal with usage), {counts['hostres_event_ref']} event projections")
else:
    print(f"skip hostres fixtures: {HR_EX} not found (outbound check against the vendored pin ran: {n_out} requests)")

print()
if FAILS:
    print(f"{len(FAILS)} FAILURE(S)")
    sys.exit(1)
print("ALL CHECKS PASSED")
