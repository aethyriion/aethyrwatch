#!/usr/bin/env python3
"""Opens the page in headless Chromium at four widths, with the status address working, offline, slow, down and wrong.

Usage: tests/test_page.py [folder for screenshots]
Needs playwright for Python, and chromium in PATH: nix shell --impure --expr 'with import <nixpkgs> {}; python3.withPackages (p: [p.playwright])'
It serves public/ on 127.0.0.1 with the headers of _headers, so the real content security policy applies.
"""
import functools
import http.server
import json
import re
import shutil
import sys
import threading
from pathlib import Path

from playwright.sync_api import sync_playwright

PUBLIC = Path(__file__).resolve().parents[1] / "public"
SHOTS = Path(sys.argv[1]) if sys.argv[1:] else None
WIDTHS = {1440: 900, 768: 1024, 390: 844, 360: 740}
STATUS = re.search(r'name="status-url" content="([^"]+)"', (PUBLIC / "index.html").read_text())[1]
GOOD = {"name": "Chicago", "live": True, "players": 37, "matches": 4, "version": "a41f2c9", "updated": "2026-12-25T18:00:00Z"}
DASH = "–"
failed = 0


def ok(what, good, detail=""):
    global failed
    failed += not good
    if not good:
        print("FAIL", what, detail)


def header_rules():
    rules, current = [], None
    for line in (PUBLIC / "_headers").read_text().splitlines():
        if line.startswith("/"):
            current = (line.strip(), [])
            rules.append(current)
        elif line.strip():
            current[1].append([part.strip() for part in line.split(":", 1)])
    return rules


class Handler(http.server.SimpleHTTPRequestHandler):
    def end_headers(self):
        for pattern, headers in header_rules():
            if self.path.startswith(pattern.rstrip("*")):
                for name, value in headers:
                    self.send_header(name, value.replace("; upgrade-insecure-requests", ""))
        super().end_headers()

    def send_error(self, code, message=None, explain=None):
        body = (PUBLIC / "404.html").read_bytes()
        self.send_response(code)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


def answer(body, code=200):
    def handle(route):
        route.fulfill(status=code, body=body if isinstance(body, str) else json.dumps(body), headers={"Access-Control-Allow-Origin": "*"}, content_type="application/json")
    return handle


CONTRAST = """() => {
  const rgb = (c) => { const m = c.match(/[\\d.]+/g).map(Number); return { c: m.slice(0, 3), a: m[3] ?? 1 }; };
  const over = (top, under) => top.c.map((v, i) => v * top.a + under[i] * (1 - top.a));
  const lum = (c) => { const [r, g, b] = c.map((v) => { v /= 255; return v <= .03928 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4; }); return .2126 * r + .7152 * g + .0722 * b; };
  const out = [];
  const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (walk.nextNode()) {
    const el = walk.currentNode.parentElement;
    if (!walk.currentNode.textContent.trim() || !el.checkVisibility() || el.closest('.hidden,.skip')) continue;
    const layers = [];
    for (let e = el; e; e = e.parentElement) layers.unshift(rgb(getComputedStyle(e).backgroundColor));
    // Behind the first screen is the picture. Its lightest part that text may cover is #3a1430 (brand/ART-LIST.md).
    const start = el.closest('.hero') ? [58, 20, 48] : [10, 14, 20];
    const back = layers.filter((l) => l.a > 0 && !(el.closest('.hero') && l.a === 1 && l.c.join() === '10,14,20')).reduce((under, l) => over(l, under), start);
    const a = lum(over(rgb(getComputedStyle(el).color), back)), b = lum(back);
    out.push([(Math.max(a, b) + .05) / (Math.min(a, b) + .05), walk.currentNode.textContent.trim().slice(0, 30)]);
  }
  return out.sort((x, y) => x[0] - y[0])[0];
}"""


def main():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(Handler, directory=PUBLIC))
    threading.Thread(target=server.serve_forever, daemon=True).start()
    base = f"http://127.0.0.1:{server.server_port}"

    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=shutil.which("chromium"), headless=True)

        def open_page(width, status=None, **options):
            context = browser.new_context(viewport={"width": width, "height": WIDTHS[width]}, **options)
            page = context.new_page()
            page.problems, page.foreign, page.bytes = [], [], {}
            page.on("console", lambda m: page.problems.append(m.text) if m.type == "error" else None)
            page.on("pageerror", lambda e: page.problems.append(str(e)))
            page.on("request", lambda r: page.foreign.append(r.url) if not r.url.startswith(base) else None)
            page.on("requestfinished", lambda r: page.bytes.__setitem__(r.url, r.sizes()["responseBodySize"]))
            if status:
                page.route(STATUS, status)
            page.goto(base, wait_until="load")
            page.evaluate("document.fonts.ready")
            return page

        def values(page):
            return {e.get_attribute("data-status"): e.text_content() for e in page.query_selector_all("[data-status]")}

        def shot(page, name):
            if SHOTS:
                SHOTS.mkdir(parents=True, exist_ok=True)
                page.screenshot(path=SHOTS / f"{name}.png", full_page=True)

        unknown = {"players": DASH, "matches": DASH, "version": DASH, "updated": DASH, "badge": "Status unknown"}
        for width in WIDTHS:
            # Working
            page = open_page(width, answer({"servers": [GOOD]}))  # as the panel lists them; the tests below use its answer for one server
            page.wait_for_selector('[data-state="live"]')
            got = values(page)
            ok(f"{width} live", got == {"name": "Chicago", "badge": "Live", "players": "37", "matches": "4", "version": "a41f2c9", "updated": got["updated"]} and got["updated"].startswith("25 Dec"), got)
            ok(f"{width} no errors", not page.problems, page.problems)
            ok(f"{width} only the status is foreign", set(page.foreign) == {STATUS}, page.foreign)
            ok(f"{width} no sideways scroll", page.evaluate("document.documentElement.scrollWidth <= innerWidth"))
            wide = page.evaluate("[...document.querySelectorAll('main *, header *, footer *')].filter(e => e.checkVisibility() && e.getBoundingClientRect().right > innerWidth + .5).map(e => e.outerHTML.slice(0, 80))")
            ok(f"{width} nothing sticks out", not wide, wide)
            fonts = page.evaluate("[...document.fonts].filter(f => f.status === 'loaded').length")
            ok(f"{width} fonts", fonts == 3, fonts)
            low = page.evaluate(CONTRAST)
            ok(f"{width} contrast", low[0] >= 4.5, low)
            height = page.evaluate("document.querySelector('.status').offsetHeight")
            shot(page, f"page-{width}-live")
            print(f"{width}: live, lowest contrast {low[0]:.1f} ({low[1]!r}), {sum(v for k, v in page.bytes.items() if k.startswith(base))} bytes in {len(page.bytes) - 1} files")

            # Keyboard: everything can be reached, with a visible ring
            stops = []
            for _ in range(40):
                page.keyboard.press("Tab")
                stop = page.evaluate("(() => { const e = document.activeElement; const s = getComputedStyle(e); return e === document.body ? null : [e.textContent.trim() || e.querySelector('img')?.alt, s.outlineStyle, parseFloat(s.outlineWidth)]; })()")
                if stop is None:
                    break
                stops.append(stop)
            ok(f"{width} focus rings", stops and all(s[1] != "none" and s[2] >= 2 for s in stops), stops)
            ok(f"{width} focus reaches the end", stops and "discord" in stops[-1][0], stops)

            if width < 720:
                page.evaluate("scrollTo(0, 0)")
                page.click("summary")
                ok(f"{width} menu opens", page.is_visible(".menu nav a[href='#rules']"))
                if SHOTS:
                    page.screenshot(path=SHOTS / f"page-{width}-menu.png")
                page.keyboard.press("Escape")
                ok(f"{width} menu closes on Escape", not page.is_visible(".menu nav"))
                page.click("summary")
                page.click(".menu nav a[href='#rules']")
                ok(f"{width} menu closes after a choice", not page.is_visible(".menu nav") and page.url.endswith("#rules"))
            page.context.close()

            # Slow: complete at once, with no numbers. The answer comes after 3 seconds
            held = []
            page = open_page(width, lambda route: held.append(route))
            page.wait_for_timeout(3000)
            ok(f"{width} slow, still waiting", values(page) == {**unknown, "name": "Chicago", "badge": "Checking"}, values(page))
            answer(GOOD)(held[0])
            page.wait_for_selector('[data-state="live"]')
            page.context.close()

            # No answer at all: unknown after 8 seconds
            held = []
            page = open_page(width, lambda route: held.append(route))
            ok(f"{width} hanging, at first", values(page) == {**unknown, "name": "Chicago", "badge": "Checking"}, values(page))
            shot(page, f"page-{width}-slow")
            page.wait_for_timeout(8600)
            ok(f"{width} hanging, in the end", values(page) == {**unknown, "name": "Chicago"}, values(page))
            ok(f"{width} the page does not move", page.evaluate("document.querySelector('.status').offsetHeight") == height)
            held[0].abort()
            page.context.close()

            # Down
            page = open_page(width, lambda route: route.abort())
            page.wait_for_selector('[data-state="unknown"]')
            page.wait_for_timeout(200)
            ok(f"{width} down", values(page) == {**unknown, "name": "Chicago"}, values(page))
            shot(page, f"page-{width}-down")
            page.context.close()

        # Answers that are not a status
        for name, handler in {
            "error 503": answer(GOOD, 503), "HTML": answer("<h1>Sign in</h1>"),
            "null": answer("null"), "a list": answer([]), "no servers": answer({"servers": []}), "no live": answer({"players": 5}), "live as text": answer({**GOOD, "live": "yes"}),
        }.items():
            page = open_page(1440, handler)
            page.wait_for_function("document.querySelector('[data-status=badge]').textContent !== 'Checking'")
            ok(name, values(page) == {**unknown, "name": "Chicago"}, values(page))
            page.context.close()

        page = open_page(1440, answer({**GOOD, "live": False}))
        page.wait_for_selector('[data-state="offline"]')
        got = values(page)
        ok("offline", got["badge"] == "Offline" and got["players"] == got["matches"] == DASH and got["version"] == "a41f2c9", got)
        shot(page, "page-1440-offline")
        page.context.close()

        page = open_page(1440, answer({"live": True, "name": "<img src=x onerror=alert(1)>", "players": -1, "matches": "4", "version": "<b>", "updated": "soon"}))
        page.wait_for_selector('[data-state="live"]')
        got = values(page)
        ok("wrong fields are dashes", got == {**unknown, "name": "Chicago", "badge": "Live"}, got)
        page.context.close()

        # A good answer, then a failure: the old numbers must go
        page = open_page(1440, answer(GOOD))
        page.wait_for_selector('[data-state="live"]')
        page.unroute(STATUS)
        page.route(STATUS, lambda route: route.abort())
        page.evaluate("refresh()")
        page.wait_for_selector('[data-state="unknown"]')
        ok("old numbers go", values(page) == {**unknown, "name": "Chicago"}, values(page))
        page.context.close()

        # The link to the source of the running version
        page = open_page(1440, answer(GOOD))
        page.wait_for_selector('[data-state="live"]')
        ok("source link as it is", page.text_content("#source-link") == "Source code")
        page.evaluate("document.querySelector('#source-link').dataset.versionHref = 'https://git.test/tree/{version}'; refresh()")
        page.wait_for_function("document.querySelector('#source-link').textContent === 'Source of a41f2c9'")
        ok("source link of the version", page.get_attribute("#source-link", "href") == "https://git.test/tree/a41f2c9")
        page.context.close()

        # Copy, for two seconds; both buttons; and without permission
        page = open_page(1440, answer(GOOD), permissions=["clipboard-read", "clipboard-write"])
        for button in page.query_selector_all("[data-copy]"):
            button.scroll_into_view_if_needed()
            label, before = button.text_content(), button.bounding_box()
            page.evaluate("navigator.clipboard.writeText('')")
            button.click()
            page.wait_for_timeout(200)
            after = button.bounding_box()
            ok("Copied", button.text_content() == "Copied" and after["width"] > before["width"] - 0.1 and all(abs(after[k] - before[k]) < 0.1 for k in ("x", "y", "height")), (before, after))
            page.wait_for_timeout(1600)
            ok("still Copied", button.text_content() == "Copied")
            page.wait_for_timeout(400)
            ok("back after two seconds", button.text_content() == label)
            ok("said to screen readers, then cleared", page.text_content("#says") == "")
        page.evaluate("Object.defineProperty(navigator, 'clipboard', { value: { writeText: () => Promise.reject(new Error('no')) } })")
        page.click(".button.primary")
        page.wait_for_function("getSelection().toString().trim() === 'play.aethyrwatch.gg'")
        ok("copy refused", page.text_content(".button.primary") == "Selected")
        page.context.close()

        # Without JavaScript, and with reduced motion
        page = open_page(390, java_script_enabled=False)
        ok("no script: complete", values(page) == {**unknown, "name": "Chicago"} and not page.is_visible("[data-copy]"), values(page))
        shot(page, "page-390-no-script")
        page.context.close()
        page = open_page(1440, answer(GOOD), reduced_motion="reduce")
        ok("reduced motion", page.evaluate("getComputedStyle(document.documentElement).scrollBehavior === 'auto' && getComputedStyle(document.querySelector('.button')).transitionDuration === '0s'"))
        page.context.close()

        # A missing page
        for width in WIDTHS:
            page = open_page(width, answer(GOOD))
            page.problems.clear()
            page.goto(f"{base}/nothing/here")
            ok(f"{width} 404", page.text_content("h1") == "Page not found" and page.evaluate("document.documentElement.scrollWidth <= innerWidth"))
            shot(page, f"404-{width}")
            page.context.close()
        browser.close()
    server.shutdown()
    print("FAILED:" if failed else "all passed", failed or "")
    sys.exit(bool(failed))


main()
