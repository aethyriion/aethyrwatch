"""What must never be committed: game data, private keys, secrets. Used by scripts/guard and scripts/import-openwatch."""

import re
import subprocess

# From an install or made from one (server/internal/game/datapack), and programs.
NAMES = re.compile(
    r"(^|/)(pack\.json(\..*)?|graphs-[^/]*\.json\.gz|models-[^/]*\.json\.gz|client_profile[^/]*\.json|admin\.json|kubeconfig[^/]*|"
    r"[^/]*\.(col|nav|exe|dll|pdb|sys|msi|tact|idx|tfstate|tfstate\..*|tfplan|kubeconfig|pat|p12|pfx|age|tar|tgz|zip|7z|qcow2))$", re.I)
# release/pack.json is ours: the name and the versions of a published pack, not the pack.
NAMES_OK = {"release/pack.json"}
PLAIN_VALUES = re.compile(r"(^|/)(\.env(\..*)?|[^/]*\.tfvars(\.json)?)$")
PLAIN_VALUES_OK = re.compile(r"(\.example|(^|/)release\.auto\.tfvars)$")

# Upstream's tests hold throwaway keys. A new one in a later version stops the import until a person has read it and added it here.
KEYS_OK = {
    "server/internal/app/network_test.go",
    "server/internal/sshtunnel/sshtunnel_test.go",
    "server/internal/signon/fallback_test.go",
}
SECRETS = {
    "a private key": re.compile(rb"-----BEGIN [A-Z ]*PRIVATE KEY-----"),
    "an age private key": re.compile(rb"AGE-SECRET-KEY-(PQ-)?1[0-9A-Z]{20}"),
    "a GitHub token": re.compile(rb"\b(gh[pousr]_[A-Za-z0-9]{30}|github_pat_[A-Za-z0-9_]{30})"),
    "an AWS-style access key": re.compile(rb"\bAKIA[0-9A-Z]{16}\b"),
    "a Grafana token": re.compile(rb"\bglsa_[A-Za-z0-9]{20}"),
    "a Discord webhook": re.compile(rb"\bdiscord(app)?\.com/api/(v\d+/)?webhooks/\d{15,}/[\w-]{20}"),
}
PROGRAM = (b"MZ", b"\x7fELF")
MAX = 5 << 20  # nothing here is bigger; the data pack is

KIND_SECRET = re.compile(rb"^kind:\s*[\"']?Secret\b", re.M)
MARKER = re.compile(rb"<(gen|hex|base64|input):[^>]+>")


NOREPLY = re.compile(r"(\d+\+)?[A-Za-z0-9][A-Za-z0-9-]*(\[bot\])?@users\.noreply\.github\.com", re.I)


def identity(folder):
    """What is wrong with the names that git would write into a commit in folder, or None. Commits are public for good."""
    for who in ("AUTHOR", "COMMITTER"):
        done = subprocess.run(["git", "-C", str(folder), "var", f"GIT_{who}_IDENT"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        address = re.search(r"<([^<>]*)> \d+ [+-]\d{4}$", done.stdout.strip())
        if done.returncode or not address or not NOREPLY.fullmatch(address[1]):
            return (f"git's {who.lower()} address is not a noreply one of GitHub. Set it for this clone: "
                    "git config user.email <id>+<name>@users.noreply.github.com, and user.name to the GitHub name")


AGE = re.compile(rb"\bage1[0-9a-z]{50,}\b")


def recipients(settings):
    """The public keys in .sops.yaml."""
    return set(AGE.findall(settings))


def problems(path, content, keys=None):
    """path as it is (or would be) in the repository. keys: who must be able to read what sops encrypts, and nobody else."""
    out = []
    if NAMES.search(path) and path not in NAMES_OK:
        out.append("a name of game data, a program, an archive or a private file")
    if PLAIN_VALUES.search(path) and not PLAIN_VALUES_OK.search(path):
        out.append("a file of values that may be secret")
    if len(content) > MAX:
        out.append(f"larger than {MAX >> 20} MB")
    if content.startswith(PROGRAM[1]) or content.startswith(PROGRAM[0]) and b"This program" in content[:512]:
        out.append("a program")
    for what, pattern in SECRETS.items():
        if pattern.search(content) and not (what == "a private key" and path in KEYS_OK):
            out.append(f"holds {what}")
    if path.endswith((".yaml", ".yml", ".json")) and not path.startswith("server/"):
        if ".sops." in path.rsplit("/", 1)[-1][1:]:  # .sops.yaml itself is sops' settings
            if b"ENC[AES256_GCM," not in content or b"mac: ENC[" not in content and b'"mac": "ENC[' not in content:
                out.append("is named as encrypted by sops, but is not")
            out += _clear(content)
            if keys is not None and (found := set(re.findall(rb"^\s*(?:- )?recipient: (\S+)$", content, re.M))) != keys:
                out.append(f"is encrypted for {len(found)} keys that are not the {len(keys)} in .sops.yaml: run sops updatekeys on it")
        elif path.endswith((".template.yaml", ".template.yml")):
            out += _template(content)
        elif KIND_SECRET.search(content) and re.search(rb"^(stringData|data):", content, re.M):
            out.append("a Kubernetes Secret in the clear: use scripts/secrets-init")
    return out


def _clear(content):
    """A Secret that sops encrypted has nothing readable in data or stringData, comments included."""
    out, inside = [], False
    for line in content.splitlines():
        if re.match(rb"^\S", line):
            inside = re.match(rb"^(stringData|data):", line) is not None
            if inside and not re.fullmatch(rb"(stringData|data):\s*", line):
                out.append("has its values in a form that this cannot check: one line for each")
        elif inside and line.strip() and not re.fullmatch(rb"\s+(#|[\w.-]+: )ENC\[AES256_GCM,[^\]]+\](\s+#ENC\[AES256_GCM,[^\]]+\])?", line):
            out.append(f"has a value in the clear: {line.split(b':')[0].strip()[:60].decode(errors='replace')}")
    return out


def _template(content):
    """A template of a Secret has only markers for its values."""
    out, inside = [], False
    for line in content.splitlines():
        if re.match(rb"^\S", line):
            inside = re.match(rb"^(stringData|data):\s*$", line) is not None
        elif inside and line.strip() and not line.strip().startswith(b"#"):
            value = line.split(b":", 1)[-1].split(b" #")[0].strip()
            if value not in (b"|", b"|-") and not MARKER.search(value) and not line.strip().endswith(b"# public"):
                out.append(f"a template with a value of its own: {line.split(b':')[0].strip().decode(errors='replace')}")
    return out
