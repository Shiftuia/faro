#!/usr/bin/env python3
"""Sanitize a recorded `claude -p --output-format stream-json` stdout for testdata/claude.

usage: python3 -I scripts/sanitize-claude-fixture.py <in.jsonl> <out.jsonl> <session-uuid> <fixture-uuid>
Drops machine-specific init fields, provider and proxy identifiers, and replaces ids with stable
fixture ids; keeps event order and typed fields. No regular expressions (repository rule).
"""
import json
import sys

DROP_INIT = {"tools", "mcp_servers", "slash_commands", "terminal_slash_commands", "skills",
             "agents", "plugins", "memory_paths", "additional_directories"}
HEX = "0123456789abcdef"
DASHES = (8, 13, 18, 23)


def is_uuid(s):
    if len(s) != 36:
        return False
    for i, c in enumerate(s):
        if i in DASHES:
            if c != "-":
                return False
        elif c not in HEX:
            return False
    return True


def main():
    src, dst, sid, fake = sys.argv[1:5]
    ids = {}

    def alias(old, make):
        if old not in ids:
            ids[old] = make(len(ids) + 1)
        return ids[old]

    def clean(v):
        if isinstance(v, dict):
            return {clean(k): clean(x) for k, x in v.items() if k != "x-litellm-model-name"}
        if isinstance(v, list):
            return [clean(x) for x in v]
        if not isinstance(v, str):
            return v
        if v == sid:
            return fake
        if is_uuid(v) and v != fake:
            return alias(v, lambda n: "00000000-0000-4000-8000-%012x" % (n + 16))
        if v.startswith("msg_bdrk_") or v.startswith("msg_01"):
            return alias(v, lambda n: "msg_fixture_%02d" % n)
        if v.startswith("toolu_bdrk_") or v.startswith("toolu_01"):
            return alias(v, lambda n: "toolu_fixture_%02d" % n)
        for prefix in ("/private/tmp/", "/tmp/"):
            at = v.find(prefix)
            if at >= 0 and v.find("/cwd", at) > at:
                end = v.find("/cwd", at) + len("/cwd")
                v = v[:at] + "/work" + v[end:]
        return v.replace(sid, fake)

    with open(src) as fi, open(dst, "w") as fo:
        for line in fi:
            o = json.loads(line)
            if o.get("type") == "system" and o.get("subtype") == "init":
                for k in DROP_INIT & o.keys():
                    o[k] = []
                for k in ("cwd", "original_cwd"):
                    if k in o:
                        o[k] = "/work"
                if "messaging_socket_path" in o:
                    o["messaging_socket_path"] = "/work/fixture.sock"
            fo.write(json.dumps(clean(o), separators=(",", ":"), ensure_ascii=False) + "\n")


main()
