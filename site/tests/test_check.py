#!/usr/bin/env python3
"""Tests the deploy check on changed copies of the site. Discord and GitHub are never asked. Usage: tests/test_check.py"""
import importlib.machinery
import importlib.util
import io
import json
import shutil
import sys
import tempfile
import unittest
import urllib.error
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

SITE = Path(__file__).resolve().parents[1]
sys.dont_write_bytecode = True
SOURCE = "https://github.com/aethyriion/aethyrwatch"
OURS = json.dumps({"code": "aethyrwatch", "guild": {"id": "1", "name": "AethyrWatch"}}).encode()


class Check(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.public = Path(folder.name) / "site/public"
        shutil.copytree(SITE / "public", self.public)
        shutil.copytree(SITE.parent / "brand", Path(folder.name) / "brand")
        loader = importlib.machinery.SourceFileLoader("check", str(SITE / "check"))
        self.check = importlib.util.module_from_spec(importlib.util.spec_from_loader("check", loader))
        loader.exec_module(self.check)
        self.check.PUBLIC, self.check.TOKENS = self.public, Path(folder.name) / "brand/tokens.css"

    def change(self, name, old, new):
        path = self.public / name
        self.assertIn(old, path.read_text())
        path.write_text(path.read_text().replace(old, new))

    def approve(self):
        """The page as it will be once the texts are approved."""
        self.change("index.html", '<p class="badge draft"><span>Draft, not approved</span></p>', "")

    def run_check(self, *args, discord=OURS, github=SOURCE):
        """Returns (passed, what it said)."""
        out = io.StringIO()

        def answer(request, timeout):
            given = github if request.full_url.startswith("https://github.com/") else discord
            if isinstance(given, Exception):
                raise given
            reply = io.BytesIO(given if isinstance(given, bytes) else b"")
            reply.geturl = lambda: given
            return reply

        with mock.patch.object(sys, "argv", ["check", *args]), mock.patch("urllib.request.urlopen", side_effect=answer) as self.asked:
            with redirect_stdout(out), redirect_stderr(out):
                try:
                    self.check.main()
                except SystemExit as stop:
                    return False, f"{out.getvalue()}{stop}"
        return True, out.getvalue()

    def refused(self, *words, **options):
        passed, said = self.run_check(**options)
        self.assertFalse(passed, said)
        for word in words:
            self.assertIn(word, said)

    def test_approved_page_with_our_server_passes(self):
        self.approve()
        self.assertEqual(self.run_check(), (True, "check: fine\n"))
        asked = [call.args[0].full_url for call in self.asked.call_args_list]
        self.assertEqual(asked, ["https://discord.com/api/v10/invites/aethyrwatch", SOURCE])

    def test_draft_labels(self):
        self.refused("Draft, not approved")
        self.assertTrue(self.run_check("--preview")[0])
        self.asked.assert_not_called()

    def test_values_to_fill_in(self):
        self.approve()
        self.change("index.html", "Run by AethyrWatch.", "Run by [TO FILL IN].")
        self.refused("TO FILL IN")

    def test_invite(self):
        self.approve()
        gone = urllib.error.HTTPError("", 404, "", {}, None)
        busy = urllib.error.HTTPError("", 429, "", {}, None)
        self.refused("leads nowhere", discord=gone)
        self.refused("status 429", discord=busy)
        self.refused("did not say", discord=TimeoutError("timed out"))
        self.refused("did not say", discord=b"<html>")
        self.refused("'Somebody else'", discord=json.dumps({"guild": {"name": "Somebody else"}}).encode())
        self.refused("None", discord=b'{"guild": null}')
        self.refused("None", discord=b"[]")
        self.change("index.html", "https://discord.gg/aethyrwatch", "https://discord.gg.evil.test/aethyrwatch")
        self.refused("not a Discord invite")

    def test_source_must_be_open_to_strangers(self):
        self.approve()
        self.refused("strangers cannot open", github=urllib.error.HTTPError("", 404, "", {}, None))
        self.refused("no answer", github=TimeoutError("timed out"))
        self.refused("leads to", github="https://github.com/login?return_to=x")
        self.change("index.html", f'href="{SOURCE}"', 'href="https://github.com.evil.test/a/b"')
        self.refused("not a GitHub repository")

    def test_other_errors_stop_a_preview_too(self):
        for name, old, new, word in (
            ("index.html", "https://panel.aethyrwatch.gg/api", "https://other.aethyrwatch.gg/api", "connect-src"),
            ("index.html", '<link rel="stylesheet" href="/styles.css">', '<link rel="stylesheet" href="https://cdn.test/a.css">', "another host"),
            ("index.html", 'src="/app.js"', 'src="/gone.js"', "no such file"),
            ("index.html", "<h1 ", '<h1 style="color: red" ', "inline"),
            ("index.html", 'href="#rules"', 'href="#rulez"', "missing part"),
            ("index.html", "Not affiliated", "Affiliated", "disclaimer"),
            ("404.html", "noindex", "index", "noindex"),
            ("_headers", "script-src 'self'", "script-src 'self' 'unsafe-inline'", "weak"),
            ("styles.css", "--aw-magenta: #ff3ea5", "--aw-magenta: #ff0000", "tokens.css"),
        ):
            with self.subTest(word=word, name=name):
                kept = (self.public / name).read_text()
                self.change(name, old, new)
                passed, said = self.run_check("--preview")
                self.assertFalse(passed)
                self.assertIn(word, said)
                (self.public / name).write_text(kept)


unittest.main()
