"""OpenWatch's own repository on Radicle, read with plain git.

Anybody may run a Radicle node, so a node is not trusted. Each maintainer signs a list of their branches and tags (Ed25519), and git
brings that list along. So a version counts when a maintainer whose key is below signed its tag, and when it is on a main that one of
them signed. All else follows from git's own hashes. A node can hold a version back, but it cannot make one up.
"""
import re
import subprocess
import tempfile
from pathlib import Path

REPOSITORY = "z4S2XbwjZoabBeiEaVqxuB4Ukvbp9"
NODES = ["https://seed.radicle.at"]
# The maintainers, by their Radicle key (did:key:...). A new one is added here by a person who asked OpenWatch, never by a script.
MAINTAINERS = {
    "z6Mkus27yz1j4RU8mziqpoyT7hsHXpBuxWMxvAdVKDXxT2wj": "Logo2K",
    "z6MkjtvFff5YJTkPq79fRb4yBfiPyupgcQBGPznVqSSUW9wB": "OpenWatch-Singapore",
}
VERSION = re.compile(r"v(\d{1,6})\.(\d{1,6})\.(\d{1,6})")
# No clean-up in the background either: it would still write while the temporary folder is being deleted.
GIT = ["git", "-c", "core.hooksPath=/dev/null", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "transfer.fsckObjects=true",
       "-c", "protocol.allow=never", "-c", "protocol.https.allow=always"]


class Refused(Exception):
    """Why nothing is taken from there."""


def number(version):
    found = VERSION.fullmatch(version or "")
    return tuple(map(int, found.groups())) if found else None


def git(folder, *args):
    done = subprocess.run([*GIT, "--git-dir", str(folder), *args], stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=300)
    if done.returncode:
        raise Refused(f"git {args[0]}: {done.stderr.decode(errors='replace').strip()[:300]}")
    return done.stdout


def public_key(name):
    """The 32 bytes in a name such as z6Mk...: base58, after the two bytes that stand for Ed25519."""
    value = 0
    for letter in name[1:]:
        value = value * 58 + "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz".index(letter)
    raw = value.to_bytes(34, "big")
    if name[0] != "z" or raw[:2] != b"\xed\x01":
        raise Refused(f"{name} is no Ed25519 key")
    return raw[2:]


def signed_by(name, message, signature):
    with tempfile.TemporaryDirectory() as tmp:
        key, text, mark = (Path(tmp) / n for n in ("key", "text", "signature"))
        key.write_bytes(bytes.fromhex("302a300506032b6570032100") + public_key(name))
        text.write_bytes(message)
        mark.write_bytes(signature)
        try:
            return not subprocess.run(["openssl", "pkeyutl", "-verify", "-pubin", "-keyform", "DER", "-inkey", key, "-rawin", "-in", text, "-sigfile", mark],
                                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode
        except FileNotFoundError:
            raise Refused("openssl is needed to check the maintainers' signatures") from None


def signed_refs(folder, name):
    """What this maintainer signed: {"refs/tags/v1.2.3": hash, ...}."""
    ref = f"refs/signed/{name}"
    message, signature = (git(folder, "cat-file", "blob", f"{ref}:{part}") for part in ("refs", "signature"))
    if not signed_by(name, message, signature):
        raise Refused(f"the list of {MAINTAINERS[name]} does not have their signature")
    refs = {}
    for line in message.decode("ascii").splitlines():
        if not (found := re.fullmatch(r"([0-9a-f]{40}) (refs/[\x21-\x7e]+)", line)):
            raise Refused(f"the list of {MAINTAINERS[name]} has a line that is no branch or tag")
        refs[found[2]] = found[1]
    return refs


def fetch(folder):
    """Makes folder a bare repository with every signed version. Returns {version: commit}."""
    subprocess.run([*GIT, "init", "--quiet", "--bare", str(folder)], check=True)
    problem = None
    for node in NODES:
        try:
            return _fetch(folder, f"{node}/{REPOSITORY}.git")
        except (Refused, subprocess.TimeoutExpired, UnicodeDecodeError) as e:
            problem = e
    raise Refused(str(problem))


def _fetch(folder, address):
    quiet = ("fetch", "--quiet", "--no-tags", "--no-write-fetch-head", address)
    git(folder, *quiet, *(f"+refs/namespaces/{name}/refs/rad/sigrefs:refs/signed/{name}" for name in MAINTAINERS))
    signed = {name: signed_refs(folder, name) for name in MAINTAINERS}
    wanted = [(name, ref) for name, refs in signed.items() for ref in refs if ref == "refs/heads/main" or VERSION.fullmatch(ref.removeprefix("refs/tags/"))]
    git(folder, *quiet, *(f"+refs/namespaces/{name}/{ref}:refs/from/{name}/{ref}" for name, ref in wanted))

    commits, mains = {}, []
    for name, ref in wanted:
        got = git(folder, "rev-parse", "--verify", f"refs/from/{name}/{ref}").decode().strip()
        if got != signed[name][ref]:
            raise Refused(f"{ref} is not what {MAINTAINERS[name]} signed")
        commit = git(folder, "rev-parse", "--verify", f"{got}^{{commit}}").decode().strip()
        if ref == "refs/heads/main":
            mains.append(commit)
        elif commits.setdefault(ref.removeprefix("refs/tags/"), commit) != commit:
            raise Refused(f"two maintainers signed different sources as {ref.removeprefix('refs/tags/')}")
    there = set(git(folder, "rev-list", *mains).decode().split()) if mains else set()
    return {version: commit for version, commit in commits.items() if commit in there}


def files(folder, commit):
    """[(path, executable, hash, size)] of a commit's source. A link, a submodule and the like are refused."""
    out = []
    for line in git(folder, "ls-tree", "-r", "-l", "-z", commit).split(b"\0"):
        if line:
            head, path = line.split(b"\t", 1)
            mode, _, blob, size = head.decode().split()
            try:
                path = path.decode()
            except UnicodeDecodeError:
                raise Refused(f"a file name that is not UTF-8: {path!r}") from None
            if mode not in ("100644", "100755"):
                raise Refused(f"not a plain file (a link or a submodule): {path!r}")
            out.append((path, mode == "100755", blob, int(size)))
    return out


def subjects(folder, old, new):
    """The first lines of the commits between two versions, newest first, as plain text of one line each."""
    if not old:
        return []
    lines = git(folder, "log", "--format=%s", f"{old}..{new}").decode(errors="replace").splitlines()
    return ["".join(c for c in line if c.isprintable())[:160] for line in lines]
