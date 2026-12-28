#!/usr/bin/env python3
"""Refresh the bundled models.dev provider & model catalog.

Gotta lets users add LLM providers and models from a GUI picker without
maintaining a hand-typed list of ten endpoints. models.dev publishes the
canonical open-source registry at https://models.dev/api.json (providers,
base URLs, env keys, wire SDK hints, docs, and model context/output limits).

Run this before a release (scripts/build-release.sh calls it softly):

    scripts/refresh-providers.py            # fetch the live feed
    scripts/refresh-providers.py --from F   # read a local api.json snapshot

It writes:

    internal/agentcfg/providers.json.gz     embedded by internal/agentcfg
"""

import argparse
import datetime
import gzip
import json
import pathlib
import sys
import urllib.request

URL = "https://models.dev/api.json"
OUT = pathlib.Path(__file__).resolve().parent.parent / "internal" / "agentcfg" / "providers.json.gz"
UA = "gotta-provider-catalog/1"

# Providers in models.dev whose default endpoint lives in the SDK package
# rather than in the JSON "api" field.
KNOWN_BASE_URLS = {
    "openai": "https://api.openai.com/v1",
    "anthropic": "https://api.anthropic.com",
    "google": "https://generativelanguage.googleapis.com/v1beta",
    "xai": "https://api.x.ai/v1",
    "groq": "https://api.groq.com/openai/v1",
    "mistral": "https://api.mistral.ai/v1",
    "togetherai": "https://api.together.xyz/v1",
    "cerebras": "https://api.cerebras.ai/v1",
    "deepinfra": "https://api.deepinfra.com/v1/openai",
    "perplexity": "https://api.perplexity.ai",
    "cohere": "https://api.cohere.ai/compatibility/v1",
    "venice": "https://api.venice.ai/api/v1",
    "aihubmix": "https://aihubmix.com/v1",
    "vercel": "https://ai-gateway.vercel.sh/v1",
    "lmstudio": "http://127.0.0.1:1234/v1",
}

# Local/proxy presets that are either absent from models.dev or need explicit
# loopback defaults.
EXTRA_LOCAL = [
    {
        "id": "ollama",
        "name": "Ollama (Local)",
        "base_url": "http://127.0.0.1:11434/v1",
        "api": "openai-completions",
        "env_key": "",
        "doc": "https://ollama.com/docs",
        "featured": True,
        "models": [],
    },
    {
        "id": "vllm",
        "name": "vLLM (Local)",
        "base_url": "http://127.0.0.1:8000/v1",
        "api": "openai-completions",
        "env_key": "",
        "doc": "https://docs.vllm.ai",
        "featured": True,
        "models": [],
    },
    {
        "id": "litellm",
        "name": "LiteLLM / Proxy",
        "base_url": "http://127.0.0.1:4000/v1",
        "api": "openai-completions",
        "env_key": "LITELLM_API_KEY",
        "doc": "https://docs.litellm.ai",
        "featured": True,
        "models": [],
    },
]

# Pinned order for popular global, China, and local providers when the picker
# search box is empty.
FEATURED_ORDER = [
    "openai",
    "anthropic",
    "google",
    "deepseek",
    "openrouter",
    "zhipuai",
    "zhipuai-coding-plan",
    "moonshotai-cn",
    "moonshotai",
    "minimax-cn",
    "minimax",
    "alibaba-cn",
    "alibaba",
    "siliconflow-cn",
    "siliconflow",
    "volcengine",
    "modelscope",
    "xai",
    "groq",
    "mistral",
    "fireworks-ai",
    "togetherai",
    "cerebras",
    "deepinfra",
    "nvidia",
    "huggingface",
    "perplexity",
    "cohere",
    "ollama",
    "lmstudio",
    "vllm",
    "litellm",
]
FEATURED_RANK = {pid: i for i, pid in enumerate(FEATURED_ORDER)}


def map_api(npm: str) -> str:
    npm = (npm or "").strip().lower()
    if npm == "@ai-sdk/openai":
        return "openai-responses"
    if npm in ("@ai-sdk/anthropic", "@ai-sdk/google-vertex/anthropic"):
        return "anthropic-messages"
    if npm == "@ai-sdk/google":
        return "google-generative-ai"
    return "openai-completions"


def fetch(url: str) -> bytes:
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    with urllib.request.urlopen(req, timeout=45) as r:
        return r.read()


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--from", dest="src", help="local api.json snapshot instead of fetching")
    args = ap.parse_args()

    if args.src:
        raw = pathlib.Path(args.src).read_bytes()
        source = f"local:{args.src}"
    else:
        raw = fetch(URL)
        source = URL

    data = json.loads(raw.decode("utf-8"))
    if not isinstance(data, dict) or not data:
        sys.exit("models.dev payload is empty or unexpected")

    providers = []
    seen = set()
    for pid, entry in data.items():
        if not isinstance(entry, dict):
            continue
        pid = str(entry.get("id") or pid).strip()
        if not pid or pid in seen:
            continue
        seen.add(pid)
        base_url = str(entry.get("api") or KNOWN_BASE_URLS.get(pid) or "").strip()
        env_list = entry.get("env") or []
        env_key = str(env_list[0]).strip() if isinstance(env_list, list) and env_list else ""
        models_raw = entry.get("models") or {}
        models = []
        if isinstance(models_raw, dict):
            for mk, mv in models_raw.items():
                if not isinstance(mv, dict):
                    continue
                mid = str(mv.get("id") or mk).strip()
                if not mid:
                    continue
                limit = mv.get("limit") or {}
                modalities = mv.get("modalities") or {}
                inputs = modalities.get("input") or []
                m_obj = {"id": mid}
                name = str(mv.get("name") or "").strip()
                if name and name != mid:
                    m_obj["n"] = name
                ctx = int(limit.get("context") or 0)
                if ctx > 0:
                    m_obj["ctx"] = ctx
                out = int(limit.get("output") or 0)
                if out > 0:
                    m_obj["out"] = out
                if mv.get("reasoning"):
                    m_obj["r"] = True
                if isinstance(inputs, list) and "image" in inputs:
                    m_obj["img"] = True
                models.append(m_obj)
            models.sort(key=lambda m: m["id"].lower())

        p_obj = {
            "id": pid,
            "name": str(entry.get("name") or pid).strip(),
            "api": map_api(entry.get("npm", "")),
        }
        if base_url:
            p_obj["base_url"] = base_url
        if env_key:
            p_obj["env_key"] = env_key
        doc = str(entry.get("doc") or "").strip()
        if doc:
            p_obj["doc"] = doc
        if pid in FEATURED_RANK:
            p_obj["featured"] = True
        if models:
            p_obj["models"] = models
        providers.append(p_obj)

    for extra in EXTRA_LOCAL:
        if extra["id"] not in seen:
            seen.add(extra["id"])
            providers.append(extra)

    providers.sort(
        key=lambda p: (
            0 if p.get("featured") else 1,
            FEATURED_RANK.get(p["id"], 9999),
            p["name"].lower(),
            p["id"].lower(),
        )
    )

    bundle = {
        "source": source,
        "fetched_at": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
        "providers": providers,
    }
    payload = json.dumps(bundle, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    compressed = gzip.compress(payload, compresslevel=9, mtime=0)
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_bytes(compressed)

    total_models = sum(len(p.get("models") or []) for p in providers)
    print(
        f"{len(providers)} providers, {total_models} models bundled from {source} "
        f"-> {OUT.name} ({len(compressed)} bytes gz, {len(payload)} bytes json)"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
