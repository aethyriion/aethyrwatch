"""The check of the maintainers' signatures, against a node made here. Run by scripts/validate."""
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).parent))
import radicle  # noqa: E402

ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
WHO = ["-c", "user.name=t", "-c", "user.email=t@users.noreply.github.com", "-c", "commit.gpgSign=false", "-c", "tag.gpgSign=false"]


class Node(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        self.node = self.tmp / f"{radicle.REPOSITORY}.git"
        subprocess.run(["git", "init", "-q", "--bare", self.node], check=True)
        self.one, self.two = self.key("one"), self.key("two")
        kept = radicle.NODES, radicle.MAINTAINERS, radicle.GIT
        self.addCleanup(lambda: (setattr(radicle, "NODES", kept[0]), setattr(radicle, "MAINTAINERS", kept[1]), setattr(radicle, "GIT", kept[2])))
        radicle.NODES, radicle.MAINTAINERS = [f"file://{self.tmp}"], {self.one: "one", self.two: "two"}
        radicle.GIT = [a.replace("protocol.https", "protocol.file") for a in radicle.GIT]
        self.first = self.commit("first")
        self.second = self.commit("second", self.first)
        self.aside = self.commit("aside", self.first)

    def key(self, name):
        path = self.tmp / name
        subprocess.run(["openssl", "genpkey", "-algorithm", "ed25519", "-out", path], check=True, stderr=subprocess.DEVNULL)
        raw = subprocess.run(["openssl", "pkey", "-in", path, "-pubout", "-outform", "DER"], check=True, stdout=subprocess.PIPE).stdout[-32:]
        value, text = int.from_bytes(b"\xed\x01" + raw, "big"), ""
        while value:
            value, rest = divmod(value, 58)
            text = ALPHABET[rest] + text
        path.rename(self.tmp / f"z{text}")
        return f"z{text}"

    def git(self, *args, **options):
        return subprocess.run(["git", *WHO, "--git-dir", str(self.node), *args], check=True, stdout=subprocess.PIPE, **options).stdout.decode().strip()

    def tree(self, files):
        lines = [f"100644 blob {self.git('hash-object', '-w', '--stdin', input=content)}\t{name}\n" for name, content in files.items()]
        return self.git("mktree", input="".join(lines).encode())

    def commit(self, text, *parents):
        return self.git("commit-tree", self.tree({"file": text.encode()}), "-m", text, *(a for p in parents for a in ("-p", p)))

    def publish(self, who, refs, signer=None, shown=None):
        """who signs refs; the node shows `shown`, which an honest one takes from the same list."""
        message = "".join(f"{h} {r}\n" for r, h in sorted(refs.items())).encode()
        (self.tmp / "message").write_bytes(message)
        signature = subprocess.run(["openssl", "pkeyutl", "-sign", "-inkey", self.tmp / (signer or who), "-rawin", "-in", self.tmp / "message"],
                                   check=True, stdout=subprocess.PIPE).stdout
        refs = {**(shown or refs), "refs/rad/sigrefs": self.git("commit-tree", self.tree({"refs": message, "signature": signature}), "-m", "s")}
        for ref, h in refs.items():
            self.git("update-ref", f"refs/namespaces/{who}/{ref}", h)

    def fetch(self):
        return radicle.fetch(self.tmp / "copy")

    def test_signed_versions_on_a_main(self):
        self.git("tag", "-a", "-m", "x", "made", self.second)
        self.publish(self.one, {"refs/heads/main": self.second, "refs/tags/v1.0.1": self.git("rev-parse", "refs/tags/made"), "refs/tags/beside": self.first,
                                "refs/tags/v1.0.2": self.aside})
        self.publish(self.two, {"refs/heads/main": self.first, "refs/tags/v1.0.0": self.first})
        self.assertEqual(self.fetch(), {"v1.0.0": self.first, "v1.0.1": self.second})  # v1.0.2 is on nobody's main

    def refused(self, why):
        with self.assertRaisesRegex(radicle.Refused, why):
            self.fetch()

    def test_somebody_else_signed(self):
        good = {"refs/heads/main": self.first}
        self.publish(self.one, good, signer=self.two)
        self.publish(self.two, good)
        self.refused("does not have their signature")

    def test_the_node_shows_another_tag(self):
        good = {"refs/heads/main": self.second, "refs/tags/v1.0.0": self.first}
        self.publish(self.one, good, shown={**good, "refs/tags/v1.0.0": self.second})
        self.publish(self.two, good)
        self.refused("is not what one signed")

    def test_two_sources_for_one_version(self):
        self.publish(self.one, {"refs/heads/main": self.second, "refs/tags/v1.0.0": self.first})
        self.publish(self.two, {"refs/heads/main": self.second, "refs/tags/v1.0.0": self.second})
        self.refused("different sources")

    def test_a_link_is_refused(self):
        link = self.git("mktree", input=f"120000 blob {self.git('hash-object', '-w', '--stdin', input=b'/etc')}\tlink\n".encode())
        commit = self.git("commit-tree", link, "-m", "link")
        with self.assertRaisesRegex(radicle.Refused, "not a plain file"):
            radicle.files(self.node, commit)


if __name__ == "__main__":
    unittest.main()
