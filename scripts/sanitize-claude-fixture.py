#!/usr/bin/env python3
"""Sanitize a recorded `claude -p --output-format stream-json` stdout for testdata/claude.

usage: python3 -I scripts/sanitize-claude-fixture.py <in.jsonl> <out.jsonl> <session-uuid> <fixture-uuid>
Drops machine-specific init fields, provider/proxy identifiers and ids; keeps event order and typed fields.
"""
import json, re, sys

src, dst, sid, fake = sys.argv[1:5]
DROP_INIT = {"tools", "mcp_servers", "slash_commands", "terminal_slash_commands", "skills", "agents", "plugins", "memory_paths", "additional_directories"}
ids = {}

def stable(prefix, m):
    return ids.setdefault(m.group(0), "%s_fixture_%02d" % (prefix, len(ids) + 1))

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
        msg = o.get("message")
        if isinstance(msg, dict):
            msg.pop("x-litellm-model-name", None)
        text = json.dumps(o, separators=(",", ":"), ensure_ascii=False).replace(sid, fake)
        text = re.sub(r"msg_bdrk_\w+", lambda m: stable("msg", m), text)
        text = re.sub(r"toolu_bdrk_\w+", lambda m: stable("toolu", m), text)
        text = re.sub(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}",
                      lambda m: m.group(0) if m.group(0) == fake else ids.setdefault(m.group(0), "00000000-0000-4000-8000-%012x" % (len(ids) + 16)), text)
        fo.write(text + "\n")
