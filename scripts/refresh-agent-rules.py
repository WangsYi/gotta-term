#!/usr/bin/env python3
"""Refresh the bundled herdr agent-detection rules.

The navigator names the agent running in a pane and says what it is doing.
That judgement is not ours to invent: herdr ships it as data, one TOML per
agent under https://herdr.dev/agent-detection/, and its core keeps a local
copy fresh (herdr::detect::manifest_update writes
%LOCALAPPDATA%\\herdr\\agent-detection\\remote\\). Gotta's own agent list
reads the same rules, so a person sees one answer in both products.

This script is how the bundle stays current: run it before a release (the
build script does), commit both halves, and rebuild.

    scripts/refresh-agent-rules.py             # fetch the live feed
    scripts/refresh-agent-rules.py --from DIR  # use what a core already cached

It writes two things, and only one of them is read by the program:

    internal/agentrules/rules/*.toml   the fetched files, verbatim, so a
                                       reviewer sees exactly what upstream
                                       wrote and a diff reads like upstream's
    internal/agentrules/rules.json     the same rules as JSON, which is what
                                       the binary embeds — never hand-edit
                                       this, run the script

The JSON half exists so the shipped binary needs no TOML parser: Go reads
encoding/json, and the TOML is parsed here, where python's tomllib already
knows the grammar and can refuse a malformed file.
"""

import argparse
import datetime
import hashlib
import json
import pathlib
import re
import sys
import tomllib
import urllib.error
import urllib.request

BASE = "https://herdr.dev/agent-detection"
OUT = pathlib.Path(__file__).resolve().parent.parent / "internal" / "agentrules"
UA = "gotta-agent-rules/1"

# The regions the Go engine can actually see. A rule over a region we do
# not implement must never match, so it is dropped here rather than
# silently evaluated against the wrong text — and listed, so a person
# refreshing the bundle can tell that the engine is missing coverage.
SUPPORTED = re.compile(
    r"^(whole_recent|bottom_non_empty_lines\(\d+\)|top_non_empty_lines\(\d+\)"
    r"|after_last_horizontal_rule|osc_title|osc_progress"
    r"|prompt_box_body|last_non_empty_above_prompt_box"
    r"|after_last_prompt_marker|before_current_prompt_marker"
    r"|whole_recent_without_current_prompt_marker)$"
)


def fetch(url: str) -> bytes:
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    with urllib.request.urlopen(req, timeout=45) as r:
        return r.read()


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--from", dest="src", help="a directory of rules to use instead of fetching")
    ap.add_argument("--rebuild", action="store_true", help="rebuild rules.json from committed rules/*.toml")
    args = ap.parse_args()

    rules_dir = OUT / "rules"
    in_place = False
    if args.rebuild:
        src = rules_dir
        entries = [{"id": tomllib.loads(p.read_text(encoding="utf-8"))["id"], "path": p.name} for p in sorted(src.glob("*.toml"))]
        index = {"schema_version": 1, "agents": entries}
        read = lambda name: (src / name).read_bytes()
        source = f"{BASE} (rebuilt locally)"
        in_place = True
    elif args.src:
        src = pathlib.Path(args.src)
        idx_path = src / "index.toml"
        if idx_path.exists():
            index = tomllib.loads(idx_path.read_text(encoding="utf-8"))
        else:
            entries = [{"id": tomllib.loads(p.read_text(encoding="utf-8"))["id"], "path": p.name} for p in sorted(src.glob("*.toml"))]
            index = {"schema_version": 1, "agents": entries}
        read = lambda name: (src / name).read_bytes()
        source = f"local:{src}"
        in_place = src.resolve() == rules_dir.resolve()
    else:
        index = tomllib.loads(fetch(f"{BASE}/index.toml").decode("utf-8"))
        read = lambda name: fetch(f"{BASE}/{name}")
        source = BASE

    # Every file is read before the tree is touched. The feed had been dying
    # halfway (an SSL reset on the way to the third agent) with the wipe
    # already done and rules.json not yet written: the bundle sat as half a
    # bundle, and only a build log line said so.
    pending, agents, skipped = [], [], []
    for entry in index["agents"]:
        aid, path = entry["id"], entry["path"]
        raw = read(path)
        doc = tomllib.loads(raw.decode("utf-8"))
        if doc.get("id") != aid:
            sys.exit(f"{path}: its id is {doc.get('id')!r}, the index says {aid!r}")
        keep = []
        for rule in doc.get("rules", []):
            if not SUPPORTED.match(rule.get("region", "")):
                skipped.append(f"{aid}/{rule.get('id')}@{rule.get('region')}")
                continue
            keep.append(rule)
        if not keep:
            skipped.append(f"{aid}: every rule is over an unsupported region")
        agents.append(
            {
                "id": aid,
                "file": path,
                "version": doc.get("version", ""),
                "min_engine_version": doc.get("min_engine_version", 1),
                "aliases": doc.get("aliases", []),
                "sha256": hashlib.sha256(raw).hexdigest(),
                "rules": keep,
            }
        )
        pending.append((path, raw))

    if not in_place:
        rules_dir.mkdir(parents=True, exist_ok=True)
        for old in rules_dir.glob("*.toml"):
            old.unlink()  # an agent upstream dropped must not linger in the bundle
        for path, raw in pending:
            (rules_dir / path).write_bytes(raw)

    agents.sort(key=lambda a: a["id"])
    doc = {
        "source": source,
        "schema_version": index.get("schema_version", 1),
        "fetched_at": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
        "agents": agents,
    }
    (OUT / "rules.json").write_text(
        json.dumps(doc, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n",
        encoding="utf-8",
    )

    n = sum(len(a["rules"]) for a in agents)
    print(f"{len(agents)} agents, {n} rules bundled from {source}")
    for a in agents:
        print(f"  {a['id']:<10} {a['version']:<14} {len(a['rules']):>3} rules")
    if skipped:
        print(f"{len(skipped)} rules dropped for an unsupported region (the engine cannot see them):")
        for s in skipped:
            print(f"  - {s}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
