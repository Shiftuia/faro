#!/usr/bin/env python3
"""Validate faro contracts, examples, work-type declarations, migrations and queries. Uses no regular expressions.

Usage: python3 -I scripts/validate_contracts.py [repo_root]
Needs: python3 with `jsonschema` (>= 4.18, `referencing`) and `PyYAML`. Read-only; exits 1 on any failure.
Temporary design-time tooling: Go tests replace it in Ф3 (AGENTS.md, ADR-0003).

Checks:
  1. contracts/*.json and contracts/next/*.json are valid draft 2020-12 schemas; $id = faro/<file stem>; no regex keyword
     (`pattern`, `patternProperties`) anywhere under contracts/ or config/;
  2. contracts/next/vocabulary.json applies cleanly phase by phase (F4..F6); every phase's schemas pass the meta-schema
     and every $ref resolves;
  3. examples (contracts/examples: Ф3; contracts/next/examples: their phase) validate or are rejected as declared;
     formats date-time, uuid, uri, date, hostname are checked structurally;
  4. work-type declarations (config/work-types: Ф3; config/work-types/next: their phase) pass the schema and the
     loader graph rules of their phase;
  5. schemas marked x-faro-agent-facing stay inside the claude --json-schema / codex --output-schema subset;
  6. inlined copies (manual_action, report ⊇ research) equal their source;
  7. db/migrations/*.sql: every Up part loads in order into an empty SQLite DB; every enum-like `IN (...)` list has an
     `-- enum:` marker, and each marked list equals the schema enum at the migration's phase; JSON columns name a schema;
  8. db/queries/*.sql compile against the Ф3 schema, db/queries/next/*.sql against the final one;
  9. contracts/api.v1.yaml: every $ref points at an existing schema location;
 10. hostres pin: faro's hostres mirror types agree with ~/dev/hostres/contracts/v1 (when that checkout exists).
"""
import copy
import datetime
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
PHASES = ["F3", "F4", "F5", "F6"]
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


@FORMATS.checks("date", raises=ValueError)
def _date(s):
    return not isinstance(s, str) or (len(s) == 10 and bool(datetime.date.fromisoformat(s)))


@FORMATS.checks("uuid", raises=ValueError)
def _uuid(s):
    if not isinstance(s, str):
        return True
    return len(s) == 36 and str(uuid.UUID(s)) == s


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
    labels = s.split(".")
    return 0 < len(s) <= 253 and all(0 < len(l) <= 63 and l[0] != "-" and l[-1] != "-" and all(c.isalnum() or c == "-" for c in l) for l in labels)


# ---------------------------------------------------------------- 1. live and next schemas
def load_dir(d):
    out = {}
    for p in sorted(d.glob("*.json")):
        if p.name == "vocabulary.json":
            continue
        out[p.name] = json.loads(p.read_text())
    return out


live = load_dir(CONTRACTS)
nxt = load_dir(CONTRACTS / "next")
for where, docs in (("", live), ("next/", nxt)):
    for name, doc in docs.items():
        try:
            Draft202012Validator.check_schema(doc)
        except Exception as e:  # noqa: BLE001
            fail(f"{where}{name}: not a valid 2020-12 schema: {getattr(e, 'message', e)}")
        if doc.get("$id") != "faro/" + name[: -len(".json")]:
            fail(f"{where}{name}: $id {doc.get('$id')!r} != faro/{name[:-5]}")
        if where and doc.get("x-faro-phase") not in PHASES[1:]:
            fail(f"next/{name}: x-faro-phase missing or not a later phase")

n_regex = 0
for base in (CONTRACTS, ROOT / "config"):
    for p in sorted(base.rglob("*.json")):
        for path, k, v in walk(json.loads(p.read_text())):
            if k in ("pattern", "patternProperties") and isinstance(v, (str, dict)):
                n_regex += 1
                fail(f"{p.relative_to(ROOT)}{path}: regex keyword {k} (NFR-19)")
ok(f"{len(live)} live + {len(nxt)} next schemas checked against the 2020-12 meta-schema; regex keywords: {n_regex}")

# ---------------------------------------------------------------- 2. phases
vocab = json.loads((CONTRACTS / "next" / "vocabulary.json").read_text())


def resolve(docs, ptr, create=False):
    file, _, p = ptr.partition("#")
    node = docs[file]
    parts = [x for x in p.split("/") if x]
    for i, part in enumerate(parts):
        if isinstance(node, list):
            node = node[int(part)]
        elif part in node:
            node = node[part]
        elif create and i == len(parts) - 1:
            node[part] = {}
            node = node[part]
        else:
            raise KeyError(f"{ptr}: no {part!r}")
    return node


PHASE_DOCS = {"F3": live}
cur = copy.deepcopy(live)
for ph in PHASES[1:]:
    spec = vocab["phases"].get(ph, {})
    for f in spec.get("schemas", []):
        name = f.split("/")[-1]
        if name not in nxt:
            fail(f"vocabulary {ph}: schema {f} missing")
        else:
            cur[name] = copy.deepcopy(nxt[name])
    for ptr, add in spec.get("merge", {}).items():
        try:
            node = resolve(cur, ptr, create=True)
        except KeyError as e:
            fail(f"vocabulary {ph} merge: {e}")
            continue
        clash = [k for k in add if k in node and node[k] != add[k] and not ptr.split("#")[1].startswith("/x-faro")]
        if clash:
            fail(f"vocabulary {ph} merge {ptr}: would overwrite {clash}")
        node.update(copy.deepcopy(add))
    for ptr, items in spec.get("append", {}).items():
        try:
            node = resolve(cur, ptr)
        except KeyError as e:
            fail(f"vocabulary {ph} append: {e}")
            continue
        dup = [x for x in items if x in node and not isinstance(x, dict)]
        if dup:
            fail(f"vocabulary {ph} append {ptr}: duplicates {dup}")
        node.extend(copy.deepcopy(items))
    PHASE_DOCS[ph] = copy.deepcopy(cur)
for name in nxt:
    if not any(f.endswith("/" + name) for ph in vocab["phases"].values() for f in ph.get("schemas", [])):
        fail(f"next/{name}: not listed in any vocabulary phase")


def registry_for(docs):
    res = []
    for name, doc in docs.items():
        r = Resource.from_contents(doc, default_specification=DRAFT202012)
        res += [(doc["$id"], r), ("faro/" + name, r)]
    return Registry().with_resources(res)


REG = {ph: registry_for(d) for ph, d in PHASE_DOCS.items()}
for ph, docs in PHASE_DOCS.items():
    n_ref = 0
    for name, doc in docs.items():
        if ph != "F3":
            try:
                Draft202012Validator.check_schema(doc)
            except Exception as e:  # noqa: BLE001
                fail(f"{ph} {name}: invalid after merge: {getattr(e, 'message', e)}")
        resolver = REG[ph].resolver(base_uri=doc["$id"])
        for path, k, v in walk(doc):
            if k == "$ref" and isinstance(v, str):
                n_ref += 1
                try:
                    resolver.lookup(v)
                except Exception as e:  # noqa: BLE001
                    fail(f"{ph} {name}{path}: $ref {v} does not resolve ({e})")
    ok(f"phase {ph}: {len(docs)} schemas, {n_ref} $refs resolve")


def validator_for(ref, ph="F3"):
    return Draft202012Validator({"$ref": ref}, registry=REG[ph], format_checker=FORMATS)


# ---------------------------------------------------------------- 3. examples
def run_examples(d, default_phase):
    n = 0
    for p in sorted(d.glob("*.json")):
        ex = json.loads(p.read_text())
        ph = ex.get("phase", default_phase)
        errs = sorted(validator_for(ex["schema"], ph).iter_errors(ex["instance"]), key=lambda e: list(e.path))
        n += 1
        rel = p.relative_to(CONTRACTS)
        if ex["valid"] and errs:
            fail(f"{rel}: expected valid, got: " + "; ".join(f"{list(e.path)} {e.message[:160]}" for e in errs[:3]))
        elif not ex["valid"] and not errs:
            fail(f"{rel}: expected rejection ({ex.get('why')}), but it validated")
        else:
            print(f"ok   {rel} [{ph}]: {'valid' if ex['valid'] else 'rejected as expected: ' + errs[0].message[:90]}")
    return n


n_ex = run_examples(CONTRACTS / "examples", "F3") + run_examples(CONTRACTS / "next" / "examples", None)
ok(f"{n_ex} example documents")

# ---------------------------------------------------------------- 4. work types
AGENT_KINDS = {"plan", "execute", "review"}


def gate_options(docs, kind):
    return docs["gate.v1.json"]["x-faro-gate-kinds"][kind]["options"]


def producible(wt_schema, stage):
    c, prm = stage["output_contract"], stage["params"]
    outs = wt_schema["x-faro-outcomes"]
    if c == "faro/integration.v1":
        key = f"{c}#{prm['integrate_mode']}"
    elif c == "faro/delivery.v1":
        key = f"{c}#{prm['deliver_target']}"
    else:
        key = c
    if key not in outs:
        return None
    res = set(outs[key])
    if c == "faro/integration.v1" and prm.get("repo_scope") == "all" and stage.get("_multi"):
        res |= set(outs.get("faro/integration.v1#full+multi", []))
    if stage["condition"] != "always":
        res.add("skipped")
    return res


def check_work_type(d, fname, docs):
    wt = docs["work-type.v1.json"]
    errs, stages = [], {s["id"]: s for s in d["stages"]}
    if len(stages) != len(d["stages"]):
        errs.append("duplicate stage id")
    if d["entry"] not in stages:
        errs.append("entry is not a stage")
    multi = d["workspace"]["many"] is not None and d["workspace"]["one"] is None
    for s in stages.values():
        s["_multi"] = multi
    seen, edges_by, ends = set(), {}, set()
    for e in d["edges"]:
        src = stages.get(e["from"])
        if src is None:
            errs.append(f"edge from unknown stage {e['from']}")
            continue
        if (e["from"], e["on"]) in seen:
            errs.append(f"duplicate edge {e['from']}/{e['on']}")
        seen.add((e["from"], e["on"]))
        edges_by.setdefault(e["from"], []).append(e)
        to = e["to"]
        targets = []
        if "stage" in to:
            targets.append(to)
        if "end" in to:
            ends.add(to["outcome"])
        if "gate" in to:
            g = to["gate"]
            if g not in d["gate_kinds"]:
                errs.append(f"edge to gate {g} not in gate_kinds")
            else:
                declared = {o for o, spec in gate_options(docs, g).items() if spec.get("resume") == "declared"}
                if set(to.get("then", {})) != declared:
                    errs.append(f"edge {e['from']}/{e['on']}: gate {g} `then` {sorted(to.get('then', {}))} != declared options {sorted(declared)}")
                for t in to.get("then", {}).values():
                    targets.append(t)
                    if "end" in t:
                        ends.add(t["outcome"])
        for t in targets:
            if "stage" in t and t["stage"] not in stages:
                errs.append(f"edge to unknown stage {t['stage']}")
        prod = producible(wt, src)
        if prod is None:
            errs.append(f"stage {e['from']}: no outcome list for its contract/mode")
        elif e["on"] not in prod:
            errs.append(f"edge {e['from']}/{e['on']}: outcome not producible")
    for sid, s in stages.items():
        prod = producible(wt, s) or set()
        missing = prod - {e["on"] for e in edges_by.get(sid, [])}
        if missing:
            errs.append(f"stage {sid}: no edge for {sorted(missing)}")
        if s["output_contract"] not in wt["x-faro-output-contract-by-kind"].get(s["kind"], []):
            errs.append(f"stage {sid}: contract {s['output_contract']} not allowed for kind {s['kind']}")
        bad = set(s["params"]) - set(wt["x-faro-params-by-kind"].get(s["kind"], []))
        if bad:
            errs.append(f"stage {sid}: params {sorted(bad)} do not belong to kind {s['kind']}")
        if s["kind"] in AGENT_KINDS:
            if s["role"] is None and d["name"] != "micro":
                errs.append(f"stage {sid}: agent stage without role")
            if not s["permissions"]:
                errs.append(f"stage {sid}: agent stage without permissions")
        elif s["permissions"] or s["role"] is not None or s["role_override"]:
            errs.append(f"stage {sid}: faro stage with permissions or role")
        if s["role_override"] and s["kind"] != "execute":
            errs.append(f"stage {sid}: role_override only on execute")
        s.pop("_multi", None)

    def nexts(x):
        out = []
        for e in edges_by.get(x, []):
            to = e["to"]
            if "stage" in to:
                out.append(to["stage"])
            for t in to.get("then", {}).values():
                if "stage" in t:
                    out.append(t["stage"])
        return out

    reach, todo = set(), [d["entry"]]
    while todo:
        x = todo.pop()
        if x not in reach:
            reach.add(x)
            todo += nexts(x)
    if reach != set(stages):
        errs.append(f"unreachable stages {sorted(set(stages) - reach)}")
    for g in d["gate_kinds"]:
        for spec in gate_options(docs, g).values():
            if spec.get("effect") in ("accept", "fail") and "outcome" in spec:
                ends.add(spec["outcome"])
    if ends != set(d["terminal_outcomes"]):
        errs.append(f"terminal_outcomes {sorted(d['terminal_outcomes'])} != reachable {sorted(ends)}")
    if not d["has_gates"] and (d["gate_kinds"] or any("gate" in e["to"] for e in d["edges"])):
        errs.append("has_gates=false but gates are used")
    for g in d.get("goal_gates", []):
        for st in [g["before"]] + [r["stage"] for r in g["require"]]:
            if st not in stages:
                errs.append(f"goal gate names unknown stage {st}")
    after, todo = set(), [e["to"]["stage"] for e in d["edges"] if e["on"] == "landed" and "stage" in e["to"]]
    todo += [t["stage"] for e in d["edges"] if e["on"] == "landed" for t in e["to"].get("then", {}).values() if "stage" in t]
    while todo:
        x = todo.pop()
        if x not in after:
            after.add(x)
            todo += nexts(x)
    if any(stages[x]["kind"] in AGENT_KINDS for x in after):
        errs.append(f"path from landed reaches an agent stage: {sorted(after)}")
    for a in d["intake"]["aliases"]:
        if d["workspace"][a["repos"]] is None:
            errs.append(f"alias {a['name']}: repo count {a['repos']} not allowed by workspace")
    if fname != d["name"] + ".json":
        errs.append(f"file name != name {d['name']}")
    return errs


alias_names = {}
n_wt = 0
for d_dir, default in ((ROOT / "config" / "work-types", "F3"), (ROOT / "config" / "work-types" / "next", None)):
    for p in sorted(d_dir.glob("*.json")):
        d = json.loads(p.read_text())
        ph = d.get("phase")
        if default and ph != default:
            fail(f"{p.relative_to(ROOT)}: phase {ph} in the live dir")
            continue
        errs = [f"{list(e.path)} {e.message[:160]}" for e in validator_for("faro/work-type.v1", ph).iter_errors(d)]
        if not errs:
            errs = check_work_type(d, p.name, PHASE_DOCS[ph])
        for a in d.get("intake", {}).get("aliases", []):
            if a["name"] in alias_names:
                errs.append(f"alias {a['name']} also in {alias_names[a['name']]}")
            alias_names[a["name"]] = d["name"]
        n_wt += 1
        if errs:
            fail(f"{p.relative_to(ROOT)}: " + "; ".join(errs))
        else:
            print(f"ok   {p.relative_to(ROOT)} [{ph}]: schema + graph rules ({len(d['stages'])} stages, {len(d['edges'])} edges)")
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
        if isinstance(t, list):
            unions += 1
        if "anyOf" in node:
            unions += 1
            if "type" in node or "properties" in node:
                errs.append(f"{path}: anyOf next to type/properties")
        if t == "object" or (isinstance(t, list) and "object" in t):
            if node.get("additionalProperties") is not False:
                errs.append(f"{path}: object without additionalProperties:false")
            if set(node.get("required", [])) != set(node.get("properties", {})):
                errs.append(f"{path}: required != properties")
        if "minItems" in node and node["minItems"] not in (0, 1):
            errs.append(f"{path}: minItems {node['minItems']}")
        if "format" in node and node["format"] not in FORMAT_OK:
            errs.append(f"{path}: format {node['format']}")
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
    defs = doc.get("$defs", {})
    graph = {k: {v[len("#/$defs/"):] for _, kk, v in walk(d) if kk == "$ref"} for k, d in defs.items()}

    def cyclic(n, stack):
        return n in stack or any(cyclic(m, stack | {n}) for m in graph.get(n, ()))

    if any(cyclic(k, frozenset()) for k in graph):
        errs.append("recursive $defs")
    if unions > 16:
        errs.append(f"{unions} union-typed parameters > 16 (Claude limit)")
    if depth_max > 10:
        errs.append(f"nesting depth {depth_max} > 10 (OpenAI limit)")
    return errs, unions, depth_max


final = PHASE_DOCS[PHASES[-1]]
agent_facing = sorted(n for n, d in final.items() if d.get("x-faro-agent-facing"))
for n in agent_facing:
    errs, unions, depth = profile_errors(final[n])
    if errs:
        fail(f"{n}: agent-facing profile: " + "; ".join(errs))
    else:
        print(f"ok   {n}: agent-facing profile (unions {unions}/16, depth {depth}/10)")
ok(f"{len(agent_facing)} agent-facing schemas ({', '.join(agent_facing)})")

# ---------------------------------------------------------------- 6. inlined copies
strip = lambda d: {k: v for k, v in d.items() if k not in ("$schema", "$id", "title", "description") and not k.startswith("x-")}
if "manual-action.v1.json" in final and "result.dev.v1.json" in final:
    dev_ma = {k: v for k, v in final["result.dev.v1.json"]["$defs"]["manual_action"].items() if k != "description"}
    if strip(final["manual-action.v1.json"]) != dev_ma:
        fail("result.dev.v1 $defs.manual_action differs from manual-action.v1")
rs, rp = live["result.research.v1.json"], live["result.report.v1.json"]
for k, v in rs["properties"].items():
    if rp["properties"].get(k) != v:
        fail(f"result.report.v1 property {k} differs from result.research.v1")
if not set(rs["required"]) <= set(rp["required"]) or rs["$defs"] != rp["$defs"]:
    fail("result.report.v1 is not a superset of result.research.v1")
ok("inlined copies match their sources")


# ---------------------------------------------------------------- 7. migrations
def enum_values(ptr, ph):
    node = resolve(PHASE_DOCS[ph], ptr)
    while "enum" not in node and "$ref" in node:
        ref = node["$ref"]
        node = resolve(PHASE_DOCS[ph], ref if not ref.startswith("#") else ptr.split("#")[0] + ref)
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
        col = ident_before(text, k)
        start = k + len(" IN (")
        end = text.find(")", start)
        raw = [v.strip() for v in text[start:end].replace("\n", " ").split(",")]
        line_end = text.find("\n", end)
        line = text[end: line_end if line_end != -1 else len(text)]
        m = line.find("-- enum:")
        marker = line[m + len("-- enum:"):].split()[0] if m != -1 else None
        if raw and all(len(v) >= 2 and v[0] == "'" and v[-1] == "'" for v in raw):
            yield col, [v[1:-1] for v in raw], marker, text.count("\n", 0, k) + 1
        k = text.find(" IN (", end)


def goose_up(sql):
    up = sql.split("-- +goose Down")[0]
    return "\n".join(l for l in up.splitlines() if not l.strip().startswith("-- +goose"))


def schema_tables(con):
    return [r[0] for r in con.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
            if not r[0].startswith("task_search_")]


migs = sorted((ROOT / "db" / "migrations").glob("*.sql"))
con = sqlite3.connect(":memory:")
n_checks, n_json, prev_phase, f3_tables = 0, 0, None, None
enum_cols = set()
for p in migs:
    sql = p.read_text()
    ph = next((l.split(":", 1)[1].strip() for l in sql.splitlines() if l.startswith("-- phase:")), None)
    if ph not in PHASES or (prev_phase and PHASES.index(ph) <= PHASES.index(prev_phase)):
        fail(f"{p.name}: missing or out-of-order `-- phase:` header ({ph})")
        continue
    prev_phase = ph
    up = goose_up(sql)
    try:
        con.executescript(up)
    except sqlite3.Error as e:
        fail(f"{p.name}: Up does not load after the previous migrations: {e}")
        continue
    tables = schema_tables(con)
    if ph == "F3":
        f3_tables = list(tables)
    ok(f"{p.name} [{ph}]: Up loads in order (sqlite {sqlite3.sqlite_version}); {len(tables)} tables")
    for col, vals, marker, line in in_lists(up):
        n_checks += 1
        if marker is None:
            fail(f"{p.name}:{line}: IN list on {col} without `-- enum:` marker")
            continue
        enum_cols.add(col)
        if marker == "local":
            continue
        try:
            want = enum_values(marker, ph)
        except (KeyError, IndexError) as e:
            fail(f"{p.name}:{line}: marker {marker} does not resolve at {ph} ({e})")
            continue
        if sorted(vals) != sorted(want):
            fail(f"{p.name}:{line}: {col} {sorted(set(vals) ^ set(want))} differ from {marker} at {ph}")
    for l in up.splitlines():
        if "_json " in l and " TEXT" in l:
            n_json += 1
            if "schema:" not in l or "json_valid" not in l:
                fail(f"{p.name}: JSON column without `schema:` comment or json_valid: {l.strip()}")
ok(f"{n_checks} enum-like IN lists carry a marker and match their schema enum at the migration's phase")
# every column named like an enum column has a CHECK in every table that has it
for t in schema_tables(con):
    cols = con.execute(f"SELECT name FROM pragma_table_info('{t}')").fetchall()
    ddl = con.execute("SELECT sql FROM sqlite_master WHERE name = ?", (t,)).fetchone()[0]
    for (c,) in cols:
        if c in enum_cols and f"{c} IN (" not in ddl:
            fail(f"final schema: {t}.{c} is an enum column elsewhere but has no CHECK here")
ok(f"{n_json} JSON columns name their schema; every enum column has a CHECK")
if con.execute("PRAGMA integrity_check").fetchone()[0] != "ok" or con.execute("PRAGMA foreign_key_check").fetchall():
    fail("final schema: integrity_check or foreign_key_check failed")
con2 = sqlite3.connect(":memory:")
first = migs[0].read_text() if migs else ""
if "-- +goose Down" in first:
    con2.executescript(goose_up(first))
    down = "\n".join(l for l in first.split("-- +goose Down")[1].splitlines() if not l.strip().startswith("-- +goose"))
    con2.executescript(down)
    left = [r[0] for r in con2.execute("SELECT name FROM sqlite_master WHERE type IN ('table','index') AND name NOT LIKE 'sqlite_%'")]
    if left:
        fail(f"0001 Down leaves objects: {left}")
    else:
        ok("0001 Down drops everything; later migrations are forward-only")


# ---------------------------------------------------------------- 8. queries
def sqlc_params(body):
    out, names, k = [], [], 0
    while True:
        j = body.find("sqlc.", k)
        if j == -1:
            out.append(body[k:])
            break
        a = body.find("(", j)
        b = body.find(")", a)
        name = body[a + 1:b]
        out.append(body[k:j] + ":" + name)
        names.append(name)
        k = b + 1
    return "".join(out), names


def compile_queries(files, db, label):
    n = 0
    for p in files:
        text = p.read_text()
        blocks = text.split("\n-- name: ")
        if not text.startswith("-- name: "):
            blocks = blocks[1:]
        for b in blocks:
            header, _, body = b.removeprefix("-- name: ").partition("\n")
            qname, kind = header.split()[:2]
            if kind not in (":one", ":many", ":exec", ":execrows"):
                fail(f"{p.name}: {qname}: bad sqlc kind {kind}")
            sql, names = sqlc_params(body)
            try:
                db.execute("EXPLAIN " + sql.strip().rstrip(";"), {k: None for k in names})
                n += 1
            except sqlite3.Error as e:
                fail(f"{p.name}: {qname}: {e}")
    ok(f"{n} sqlc queries compile against the {label} schema")


f3db = sqlite3.connect(":memory:")
if migs:
    f3db.executescript(goose_up(migs[0].read_text()))
compile_queries(sorted((ROOT / "db" / "queries").glob("*.sql")), f3db, "Ф3")
compile_queries(sorted((ROOT / "db" / "queries" / "next").glob("*.sql")), con, "final (Ф6)")

# ---------------------------------------------------------------- 9. OpenAPI refs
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
            REG["F3"].resolver(base_uri="faro/" + file).lookup("#" + ptr if ptr else "")
        except Exception as e:  # noqa: BLE001
            fail(f"api.v1.yaml{path}: {v} does not resolve ({e})")
ok(f"api.v1.yaml: {len(api['paths'])} paths, {n_api} schema refs resolve")

# ---------------------------------------------------------------- 10. hostres pin
HOSTRES = pathlib.Path(os.environ.get("HOSTRES_CONTRACTS", str(pathlib.Path.home() / "dev/hostres/contracts/v1")))
if (HOSTRES / "common.schema.json").exists():
    hc = json.loads((HOSTRES / "common.schema.json").read_text())["$defs"]
    fc = live["common.v1.json"]["$defs"]
    pins = [("hostres_wait_reason", "wait_reason", "eq_minus_unknown"), ("hostres_resource", "resource", "eq"),
            ("hostres_class", "class", "subset"), ("hostres_gpu", "gpu", "subset")]
    for mine, theirs, rule in pins:
        a, b = set(fc[mine]["enum"]), set(hc[theirs]["enum"])
        good = {"eq": a == b, "eq_minus_unknown": a - {"unknown"} == b, "subset": a <= b}[rule]
        if not good or (theirs == "class" and "interactive" in a):
            fail(f"hostres pin: common.v1 {mine} {sorted(a)} vs hostres {theirs} {sorted(b)} ({rule})")
    hres = []
    for f in HOSTRES.glob("*.schema.json"):
        d = json.loads(f.read_text())
        r = Resource.from_contents(d, default_specification=DRAFT202012)
        hres.append((d["$id"], r))
    hreg = Registry().with_resources(hres)
    lr = json.loads((HOSTRES / "lease-request.schema.json").read_text())
    hv = Draft202012Validator(lr, registry=hreg, format_checker=FORMATS)
    for p in sorted((CONTRACTS / "examples").glob("hostres.lease-request.*.json")):
        ex = json.loads(p.read_text())
        if not ex["valid"]:
            continue
        req = {k: v for k, v in ex["instance"].items() if not (k == "wait_timeout_s" and v is None)}
        req["request_id"] = "0193a1b2-c3d4-7e5f-8a9b-000000000005"
        errs = list(hv.iter_errors(req))
        if errs:
            fail(f"hostres pin: {p.name} + request_id is not a valid hostres lease-request: {errs[0].message[:160]}")
    for e in hc["end_reason"]["enum"]:
        pass  # pass-through only; faro maps tombstones to lease_lost (ADR-0001 §9)
    ok(f"hostres pin: mirror enums and lease requests agree with {HOSTRES}")
else:
    print(f"skip hostres pin: {HOSTRES} not found")

print()
if FAILS:
    print(f"{len(FAILS)} FAILURE(S)")
    sys.exit(1)
print("ALL CHECKS PASSED")
