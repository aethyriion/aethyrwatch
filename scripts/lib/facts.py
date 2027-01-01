"""What a server version needs from everything around it, read from its source as text. Nothing of the source is run.

A fact that cannot be found where it is expected is None: "could not tell". It is never guessed.
"""

import hashlib
import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def _text(path):
    try:
        return path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return None


def _one(path, pattern):
    """The single match of pattern in the file. None, and also two different matches, mean that we cannot tell."""
    found = set(re.findall(pattern, _text(path) or "", re.M))
    return found.pop() if len(found) == 1 else None


def _number(path, name):
    value = _one(path, rf"^\s*(?:const\s+)?{name}\s*=\s*(\d+)\b")
    return None if value is None else int(value)


def _digest(paths, root):
    h = hashlib.sha256()
    for path in sorted(paths):
        h.update(f"{path.relative_to(root)}\0".encode() + hashlib.sha256(path.read_bytes()).digest())
    return h.hexdigest()[:16]


def _go(folder):
    return [p for p in folder.rglob("*.go") if not p.name.endswith("_test.go")] if folder.is_dir() else []


def acts_used():
    """The admin acts the agent may pass on or uses itself."""
    policy = _text(ROOT / "agent/internal/policy/policy.go") or ""
    acts = re.findall(r'^\t"([a-z.-]+)":\s+\{(?:Moderator|Admin),', policy, re.M)
    if not acts:
        raise SystemExit("agent/internal/policy/policy.go: no acts found; scripts/lib/facts.py must learn its new form")
    return sorted(acts)


def switches_used():
    policy = _text(ROOT / "agent/internal/policy/policy.go") or ""
    redact = _text(ROOT / "agent/internal/redact/redact.go") or ""
    return sorted(set(re.findall(r'"(OW174_[A-Z_]+)"', policy + redact)))


def read(server):
    server = Path(server)
    code = server / "internal"

    kinds = {}
    for path in _go(code / "signon"):
        for name, number in re.findall(r"^\s*(?:const\s+)?(kind[A-Z]\w*)(?:\s+byte)?\s*=\s*(\d+)", _text(path) or "", re.M):
            kinds[name] = int(number)
    signon = _go(code / "signon")
    sign_in = {
        "magic": _one(code / "signon/signon.go", r'^\s*magic\s*=\s*"([^"]+)"'),
        "protocol": _number(code / "signon/signon.go", "CurrentServerProtocol"),
        "kinds": kinds or None,
        "code": _digest(signon, server) if signon else None,
    }

    # What datapack.Manifest writes in pack.json, and which graph files gamedata.Find takes.
    decoder = _number(code / "game/gamedata/gamedata.go", "DecoderVersion")
    older = _one(code / "game/gamedata/gamedata.go", r"range \[\.\.\.\]int\{DecoderVersion((?:, \d+)*)\}")
    bodies = _one(code / "game/stu/graphmap/roster.go", r'^const ExtraBodiesFile = "([^"/]+)"')
    inputs = server / "data" / bodies if bodies else None
    pack = {
        "format": _number(code / "game/datapack/datapack.go", "Format"),
        "decoders": None if decoder is None or older is None else [decoder] + [int(n) for n in re.findall(r"\d+", older)],
        "inputs": hashlib.sha256(inputs.read_bytes()).hexdigest()[:8] if inputs and inputs.is_file() else None,
        "rig": _number(code / "game/datapack/datapack.go", "RigVersion"),
        "collision": _number(code / "game/collision/cache.go", "CacheVersion"),
        "navigation": _number(code / "game/nav/pack.go", "Version"),
        "profile": _number(code / "clientprofile/clientprofile.go", "FormatVersion"),
        "build": _number(code / "replays/stream.go", "ClientBuild"),
    }

    protocol = _text(server / "docs/ADMIN-PROTOCOL.md")
    # Each act's description in the source: from its name to the next one, or to the end of the list.
    declared = {}
    for path in _go(code / "app"):
        for name, about in re.findall(r'^\tact\("([a-z.-]+)"(.*?)(?=^\tact\(|^\}|\Z)', _text(path) or "", re.M | re.S):
            declared[name] = about
    acts = {}
    for name in acts_used():
        section = re.search(rf"^### `{re.escape(name)}`.*?(?=^##|\Z)", protocol or "", re.M | re.S)
        if not declared:
            acts[name] = None
        elif name not in declared:
            acts[name] = "gone"
        else:
            # The server's page leaves some acts out. Their description says at least which arguments they take.
            acts[name] = hashlib.sha256((section[0] if section else declared[name]).encode()).hexdigest()[:12]

    entry = _text(server / "cmd/openwatch/docker_entry.go")
    everything = "\n".join(_text(p) or "" for p in _go(code) + _go(server / "cmd"))
    switches = {name: None if entry is None else f'getenv("{name}")' in entry
                for name in ("SOURCE_URL", "BIND", "PACK", "MAX_RAM")}
    for name in ["OPENWATCH_CLIENT_PROFILE", *switches_used()]:
        switches[name] = f'"{name}"' in everything if everything else None

    # Texts of the server the agent looks for (agent/internal/status/log.go, operation.go, host/docker.go).
    texts = {text: text in everything if everything else None
             for text in ("took longer than a tick", "is refused:", "set, but not kept for the next start", "password-stdin", "__docker-entry")}

    return {
        "sign_in": sign_in,
        "pack": pack,
        "acts": acts,
        "ports": {
            "lobby": _number(code / "signon/signon.go", "DefaultLobbyPort"),
            "sign_in": _number(code / "signon/signon.go", "DefaultPort"),
            "replays": _number(code / "app/replays.go", "DefaultReplayPort"),
            "game": _number(code / "app/app.go", "DefaultGamePort"),
            "voice_xmpp": _number(code / "voiceserver/server.go", "DefaultXMPPPort"),
            "voice_http": _number(code / "voiceserver/server.go", "DefaultHTTPPort"),
            "voice_media": _number(code / "voiceserver/server.go", "DefaultMediaFirst"),
        },
        "switches": switches,
        "texts": texts,
        "licence": _digest([p for p in [server / "LICENSE", server / "NOTICE", *(server / "LICENSES").glob("*")] if p.is_file()], server)
        if (server / "LICENSE").is_file() and (server / "NOTICE").is_file() else None,
        "dockerfile": hashlib.sha256((server / "docker/Dockerfile").read_bytes()).hexdigest()[:16]
        if (server / "docker/Dockerfile").is_file() else None,
    }


TITLES = {
    "sign_in": "Sign-in protocol (OWS3)",
    "pack": "Data pack format",
    "profile": "Client profile format",
    "build": "Supported game build",
    "acts": "Admin acts the agent uses",
    "ports": "Ports",
    "switches": "Switches we set",
    "texts": "Server texts the agent reads",
    "licence": "LICENSE and NOTICE",
    "dockerfile": "Upstream's Dockerfile",
}


def _flat(value, prefix=""):
    if not isinstance(value, dict):
        return {prefix: value}
    out = {}
    for key, inner in value.items():
        out.update(_flat(inner, f"{prefix} {key}".strip()))
    return out


def compare(old, new):
    """One entry per title: result is same, changed or unknown."""
    old, new = json.loads(json.dumps(old)), json.loads(json.dumps(new))
    for facts in (old, new):  # these two are part of what a pack must match, but people ask for them by name
        facts["profile"], facts["build"] = facts["pack"].pop("profile"), facts["pack"].pop("build")
    result = []
    for key, title in TITLES.items():
        a, b = _flat(old.get(key)), _flat(new.get(key))
        changed, unknown = [], []
        for name in sorted(a.keys() | b.keys()):
            x, y = a.get(name), b.get(name)
            if x is None and y is None and name in a and name in b or (x is None) != (y is None) and name in a and name in b:
                unknown.append(name or "value")
            elif x != y:
                what = "code" if name == "code" else name
                changed.append(f"{what}: {'none' if x is None else x} -> {'none' if y is None else y}".strip(": "))
        state = "changed" if changed else "unknown" if unknown else "same"
        if key == "sign_in" and state == "changed" and len(changed) == 1 and changed[0].startswith("code:"):
            state, changed = "unknown", ["the version numbers are the same, but the code of internal/signon is not: read its diff"]
        detail = "; ".join(changed + ([f"could not tell: {', '.join(unknown)}"] if unknown else []))
        result.append({"key": key, "what": title, "result": state, **({"detail": detail[:600]} if detail else {})})
    return result


def pack_misfit(needs, pack):
    """Why a published pack (release/pack.json) does not fit a server with these needs; None when it does."""
    if not pack.get("sha256"):
        return "no data pack is published yet"
    if None in needs.values():
        return "could not tell what the server needs: " + ", ".join(k for k, v in needs.items() if v is None)
    if pack.get("decoder") not in needs["decoders"]:
        return f"graph data of decoder {pack.get('decoder')}, the server reads {needs['decoders']}"
    for key in ("format", "inputs", "rig", "collision", "navigation", "profile", "build"):
        if pack.get(key) != needs[key]:
            return f"{key} {pack.get(key)}, the server needs {needs[key]}"
    return None
