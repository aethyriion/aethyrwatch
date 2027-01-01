#!/usr/bin/env python3
"""Walks through every sign-in page of a real Authentik with this theme, in headless Chromium, on throwaway containers.

Usage: tests/test_theme.py [folder for screenshots]
Needs docker, chromium in PATH, and playwright for Python (see site/tests/test_page.py).
It uses the version and the blueprints of cluster/authentik, so MFA enrolment is on as it is in production. The containers
listen on 127.0.0.1 only and are removed at the end, with their volumes. Every password here is for them alone.
"""
import base64
import hashlib
import hmac
import json
import re
import shutil
import struct
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from contextlib import contextmanager
from pathlib import Path

from playwright.sync_api import Error, sync_playwright

THEME = Path(__file__).resolve().parents[1]
CLUSTER = THEME.parent / "cluster/authentik"
VERSION = re.search(r"^\s+version: ([\d.]+)$", (CLUSTER / "authentik.yaml").read_text(), re.M)[1]
SHOTS = Path(sys.argv[1]) if sys.argv[1:] else None
WIDTHS = {1440: 900, 768: 1024, 390: 844, 360: 740}
PORT = 9137
BASE = f"http://127.0.0.1:{PORT}"
NAME, PASSWORD, TOKEN = "aw-theme-test", "throwaway-Pass1", "throwaway-token"
failed = 0


def ok(what, good, detail=""):
    global failed
    failed += not good
    print("ok  " if good else "FAIL", what, "" if good else detail, flush=True)


def docker(*args, check=True):
    return subprocess.run(["docker", *args], check=check, capture_output=True, text=True).stdout


def down():
    docker("rm", "-fv", *(f"{NAME}-{part}" for part in ("server", "worker", "db")), check=False)
    docker("network", "rm", f"{NAME}-net", check=False)


def up():
    image = f"ghcr.io/goauthentik/server:{VERSION}"
    env = {
        "AUTHENTIK_POSTGRESQL__HOST": f"{NAME}-db", "AUTHENTIK_POSTGRESQL__USER": "authentik", "AUTHENTIK_POSTGRESQL__NAME": "authentik",
        "AUTHENTIK_POSTGRESQL__PASSWORD": PASSWORD, "AUTHENTIK_SECRET_KEY": "throwaway-" * 6, "AUTHENTIK_WEB__BASE_URL": BASE,
        "AUTHENTIK_BOOTSTRAP_PASSWORD": PASSWORD, "AUTHENTIK_BOOTSTRAP_TOKEN": TOKEN, "AUTHENTIK_ERROR_REPORTING__ENABLED": "false",
        "AUTHENTIK_DISABLE_UPDATE_CHECK": "true", "AUTHENTIK_DISABLE_STARTUP_ANALYTICS": "true",
        "PANEL_OIDC_SECRET": "throwaway", "OTF_OIDC_SECRET": "throwaway", "GRAFANA_OIDC_SECRET": "throwaway",
    }
    env = [part for item in env.items() for part in ("-e", "=".join(item))]
    docker("network", "create", f"{NAME}-net")
    docker("run", "-d", "--name", f"{NAME}-db", "--network", f"{NAME}-net", "-e", f"POSTGRES_PASSWORD={PASSWORD}", "-e", "POSTGRES_USER=authentik", "postgres:17-alpine")
    time.sleep(5)
    docker("run", "-d", "--name", f"{NAME}-server", "--network", f"{NAME}-net", "-p", f"127.0.0.1:{PORT}:9000", *env,
           "-v", f"{THEME}/assets:/web/dist/assets/aethyrwatch:ro", image, "server")
    docker("run", "-d", "--name", f"{NAME}-worker", "--network", f"{NAME}-net", *env,
           "-v", f"{CLUSTER}/blueprints:/blueprints/cluster:ro", "-v", f"{THEME}/blueprints:/blueprints/theme:ro", image, "worker")


def api(method, path, body=None):
    request = urllib.request.Request(f"{BASE}/api/v3/{path}", method=method, data=json.dumps(body).encode() if body is not None else None,
                                     headers={"Authorization": f"Bearer {TOKEN}", "Content-Type": "application/json"})
    with urllib.request.urlopen(request, timeout=20) as answer:
        data = answer.read()
    return json.loads(data) if data else None


def wait_for(what, ready, seconds=300):
    end = time.time() + seconds
    while time.time() < end:
        try:
            result = ready()
            if result:
                return result
        except (OSError, ValueError, KeyError, IndexError):
            pass
        time.sleep(3)
    sys.exit(f"{what}: not ready after {seconds} seconds")


def first(path):
    return api("GET", path)["results"][0]


def blueprints_done():
    states = {b["name"]: b["status"] for b in api("GET", "managed/blueprints/?page_size=100")["results"] if b["path"].startswith(("cluster/", "theme/"))}
    return len(states) == 4 and set(states.values()) == {"successful"}


def totp(secret, at=None):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    digest = hmac.new(key, struct.pack(">Q", int((at or time.time()) // 30)), hashlib.sha1).digest()
    at = digest[-1] & 15
    return f"{(struct.unpack('>I', digest[at:at + 4])[0] & 0x7FFFFFFF) % 1000000:06}"


def fresh_code(secret, used=[None]):
    """A code is good once: wait for the next one when the last was the same."""
    while totp(secret) == used[0]:
        time.sleep(1)
    used[0] = totp(secret)
    return used[0]


# Everything a person can see, in all shadow roots: contrast, and what sticks out
LOOK = """() => {
  const rgb = (c) => { const m = c.match(/[\\d.]+/g).map(Number); return { c: m.slice(0, 3), a: m[3] ?? 1 }; };
  const over = (top, under) => top.c.map((v, i) => v * top.a + under[i] * (1 - top.a));
  const lum = (c) => { const [r, g, b] = c.map((v) => { v /= 255; return v <= .03928 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4; }); return .2126 * r + .7152 * g + .0722 * b; };
  const up = (e) => e.assignedSlot ?? e.parentElement ?? e.getRootNode().host;
  const low = [], wide = [], fonts = new Set(), text = [];
  const see = (el, style, words) => {
    if (!words.trim() || parseFloat(style.fontSize) === 0) return;
    const box = el.getBoundingClientRect();
    if (box.width < 2 || box.height < 2) return;
    const layers = [];
    for (let e = el; e; e = up(e)) layers.unshift(rgb(getComputedStyle(e).backgroundColor));
    const back = layers.filter((l) => l.a > 0).reduce((under, l) => over(l, under), [58, 20, 48]); // the lightest glow behind the card
    const a = lum(over(rgb(style.color), back)), b = lum(back);
    low.push([Math.round((Math.max(a, b) + .05) / (Math.min(a, b) + .05) * 10) / 10, words.trim().slice(0, 40)]);
    fonts.add(style.fontFamily.split(',')[0]);
    text.push(words.trim());
  };
  const visit = (root) => {
    for (const el of root.querySelectorAll('*')) {
      if (el.shadowRoot) visit(el.shadowRoot);
      if (!el.checkVisibility({ visibilityProperty: true }) || ['STYLE', 'SCRIPT', 'OPTION', 'SELECT', 'TITLE'].includes(el.tagName) || el.closest('.sr-only, ak-skip-to-content, svg')) continue;
      const box = el.getBoundingClientRect();
      if (box.width > 1 && box.right > innerWidth + 1) wide.push(el.outerHTML.slice(0, 90));
      const style = getComputedStyle(el);
      see(el, style, [...el.childNodes].filter((n) => n.nodeType === 3).map((n) => n.textContent).join(''));
      for (const pseudo of ['::before', '::after']) {
        const s = getComputedStyle(el, pseudo);
        if (/^"[ -~]{3,}/.test(s.content) && s.display !== 'none') see(el, s, s.content.replace(/^"|"$/g, ''));
      }
    }
  };
  visit(document);
  low.sort((x, y) => x[0] - y[0]);
  const card = document.querySelector('ak-flow-executor')?.shadowRoot?.querySelector('main')?.getBoundingClientRect() ?? document.querySelector('main')?.getBoundingClientRect();
  return { low: low[0], wide, fonts: [...fonts], text: text.join(' | '), scroll: document.documentElement.scrollWidth > innerWidth, card: card && [card.x, card.y, card.width, card.height].map(Math.round) };
}"""
ACTIVE = """() => { let e = document.activeElement; while (e?.shadowRoot?.activeElement) e = e.shadowRoot.activeElement;
  if (!e || e === document.body) return null; const s = getComputedStyle(e);
  return { name: e.getAttribute('aria-label') || e.name || e.innerText || e.tagName, ring: (s.outlineStyle !== 'none' && parseFloat(s.outlineWidth) >= 2) || s.boxShadow.includes('inset') }; }"""


@contextmanager
def stopped_here(page, answers):
    """When the walk stops, says what the page showed."""
    try:
        yield
    except Exception:
        print("before it stopped:", answers[-8:])
        page().wait_for_load_state()
        print("the page was", page().url, page().evaluate(LOOK)["text"], page().problems[-5:])
        if SHOTS:
            page().screenshot(path=SHOTS / "stopped.png")
        raise


def main():
    down()
    up()
    wait_for("Authentik", lambda: urllib.request.urlopen(f"{BASE}/-/health/ready/", timeout=5).status == 200)
    wait_for("blueprints", blueprints_done)
    time.sleep(31)  # every web process keeps the brand for 30 seconds
    print("Authentik", VERSION, "with cluster/authentik/blueprints and this theme")

    # People, and the two flows that the providers in cluster/ have to name
    groups = {g["name"]: g["pk"] for g in api("GET", "core/groups/?page_size=50")["results"]}
    for name, group in (("mira", "admins"), ("noor", "moderators"), ("kai", "admins")):
        user = api("POST", "core/users/", {"username": name, "name": name, "email": f"{name}@example.test", "groups": [groups[group]], "path": "users", "is_active": True})
        api("POST", f"core/users/{user['pk']}/set_password/", {"password": PASSWORD})
    consent = first("flows/instances/?slug=aethyrwatch-otf-consent")["pk"]
    api("PATCH", f"providers/oauth2/{first('providers/oauth2/?name=otf')['pk']}/", {"authorization_flow": consent})
    signed_out = first("flows/instances/?slug=aethyrwatch-signed-out")["pk"]
    api("PATCH", f"providers/oauth2/{first('providers/oauth2/?name=panel')['pk']}/", {"invalidation_flow": signed_out})
    flow = f"{BASE}/if/flow/aethyrwatch-sign-in/"

    page, foreign, answers = None, set(), []
    with sync_playwright() as p, stopped_here(lambda: page, answers):
        browser = p.chromium.launch(executable_path=shutil.which("chromium"), headless=True, args=["--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])

        def new_page(**options):
            nonlocal page
            if page:
                page.context.close()
            context = browser.new_context(viewport={"width": 1440, "height": 900}, **{"locale": "en-US", **options})
            page = context.new_page()
            page.set_default_timeout(20000)
            page.problems = []
            # Nothing may leave this computer
            page.route(lambda url: not url.startswith((BASE, "data:", "blob:")), lambda r: (r.request.is_navigation_request() or foreign.add(r.request.url.split("?")[0]), r.fulfill(status=200, body="elsewhere", content_type="text/plain"))[1])
            page.on("response", lambda r: answers.append((r.status, r.request.method, r.url.split("?")[0])) if "/flows/executor/" in r.url else None)
            page.on("framenavigated", lambda frame: answers.append(("page", frame.url)))
            page.on("console", lambda m: page.problems.append(m.text) if m.type == "error" else None)

        def look(state, words=(), without=(), title=None):
            page.mouse.move(1, 1)
            page.wait_for_timeout(700)
            for width, height in WIDTHS.items():
                page.set_viewport_size({"width": width, "height": height})
                page.wait_for_timeout(250)
                seen = page.evaluate(LOOK)
                problems = [f"sideways scroll"] * seen["scroll"] + [f"sticks out: {w}" for w in seen["wide"]]
                problems += [f"contrast {seen['low']}"] * (seen["low"][0] < 4.5)
                problems += [f"missing: {w}" for w in words if w not in seen["text"]] + [f"should not be there: {w}" for w in without if w in seen["text"]]
                problems += [f"font {f}" for f in seen["fonts"] if f.strip('"') not in ("Unbounded", "Manrope", "Cascadia Mono", "Font Awesome 5 Free")]
                ok(f"{state} {width}: card {seen['card']}, lowest contrast {seen['low'][0]}", not problems, (problems, seen["text"]))
                if SHOTS:
                    SHOTS.mkdir(parents=True, exist_ok=True)
                    page.screenshot(path=SHOTS / f"{state}-{width}.png")
            page.set_viewport_size({"width": 1440, "height": 900})

        def sign_in(name, password=PASSWORD):
            page.fill('input[name="uidField"]', name)
            page.fill('input[name="password"]', password)
            page.click('button[type="submit"]')

        def returns_to(host, act):
            """Does what makes Authentik send the browser back to a tool. The tool is not there, so the page itself fails."""
            with page.expect_request(lambda request: request.url.startswith(f"https://{host}/"), timeout=20000) as caught:
                try:
                    act()
                except Error:
                    pass
            page.wait_for_timeout(500)
            page.goto("about:blank")
            return caught.value.url

        def oidc(app, scope, path):
            query = {"client_id": app, "response_type": "code", "scope": scope, "state": "x", "nonce": "x", "redirect_uri": f"https://{app}.aethyrwatch.gg/{path}"}
            page.goto(f"{BASE}/application/o/authorize/?{urllib.parse.urlencode(query)}")

        # 1 Sign in, by keyboard too
        new_page()
        page.goto(BASE)
        page.wait_for_url("**/if/flow/aethyrwatch-sign-in/**", timeout=20000)
        page.wait_for_selector('input[name="password"]')
        ok("dark for everybody", page.evaluate("document.documentElement.dataset.theme") == "dark")
        look("1-sign-in", ["Sign in to the panel", "Username", "Password", "Sign in", "Staff only. Players sign in from the launcher.", "Not affiliated with Blizzard"], ["Log in", "Powered by"])
        stops = []
        page.focus('input[name="uidField"]')
        for _ in range(3):
            page.wait_for_timeout(250)
            stops.append(page.evaluate(ACTIVE))
            page.keyboard.press("Tab")
        ok("focus is visible on name, password, button", all(s and s["ring"] for s in stops), stops)

        # 2 Wrong password
        sign_in("mira", "wrong")
        page.wait_for_selector(".pf-c-alert.pf-m-danger")
        look("2-wrong-password", ["Failed to authenticate"])

        # First sign-in: choose what to set up (not in the design)
        sign_in("mira")
        page.wait_for_selector('[name="stages"] button')
        look("4a-choose-setup", ["Secure your account"])

        # 4 Set up codes
        page.click('[name="stages"] button:has-text("totp")')
        page.wait_for_selector("qr-code svg")
        look("4-set-up-codes", ["Set up sign-in codes", "mira", "Not you?", "Scan this with your authenticator app, then type the code it shows. Staff cannot skip this step.", "Can't scan it?", "Copy key", "Code", "Continue"], ["Please scan", "Copy TOTP Config"])
        secret = re.search(r"secret=(\w+)", page.input_value('input[name="otp_uri"]'))[1]
        page.context.grant_permissions(["clipboard-read", "clipboard-write"], origin=BASE)
        page.click('.qr-buttons button:visible')
        page.wait_for_timeout(300)
        ok("Copy key copies the key", page.evaluate("navigator.clipboard.readText()") == secret)
        if SHOTS:
            page.locator("qr-code").screenshot(path=SHOTS / "qr.png")
        page.click("#totp-code-input")
        page.keyboard.type("000000")
        page.click('button[name="continue"]')
        page.wait_for_selector(".pf-m-error")
        look("4b-set-up-wrong-code", ["Set up sign-in codes", "Code does not match"])
        page.fill("#totp-code-input", fresh_code(secret))
        page.click('button[name="continue"]')
        page.wait_for_url(lambda url: "/if/user" in url or "/if/flow" not in url, timeout=20000)
        page.wait_for_timeout(2500)
        if SHOTS:
            page.screenshot(path=SHOTS / "user-library.png")

        # 3 Code, first with one device
        new_page()
        page.goto(flow)
        sign_in("mira")
        page.wait_for_selector("#validation-code-input")
        look("3-code-one-device", ["Enter your code", "Code from your authenticator app", "Continue"], ["Use another device", "Authentication code"])
        page.fill("#validation-code-input", "000000")
        page.click('button[name="continue"]')
        page.wait_for_selector(".pf-m-error")
        look("3b-wrong-code", ["Enter your code", "Invalid Token"])
        page.fill("#validation-code-input", fresh_code(secret))
        page.click('button[name="continue"]')
        page.wait_for_url(lambda url: "/if/flow" not in url, timeout=20000)

        # Recovery codes, which a person makes in their settings, are a second device
        page.goto(f"{BASE}/if/flow/default-authenticator-static-setup/")
        page.wait_for_selector(".token-list li")
        look("4c-recovery-codes")
        page.click('button[name="continue"]')
        page.wait_for_timeout(2000)

        # 3 Code, as in the design: a second device
        new_page()
        page.goto(flow)
        sign_in("mira")
        page.wait_for_selector('#validation-code-input, [name="device-challenges"]')
        if page.is_visible('[name="device-challenges"]'):
            look("3a-choose-device", ["Choose a device"])
            page.click('button:has-text("Traditional authenticator")')
        page.wait_for_selector("#validation-code-input")
        page.fill("#validation-code-input", "41820")
        look("3-code", ["Enter your code", "mira", "Not you?", "Code from your authenticator app", "Continue", "Use another device"], ["Select another"])
        page.click("button.pf-m-secondary")
        page.wait_for_selector('[name="device-challenges"]')
        look("3a-choose-device", ["Choose a device"])
        page.click('button:has-text("Recovery keys")')
        page.wait_for_selector("#validation-code-input")
        look("3c-recovery-code", ["Static token"], ["Code from your authenticator app"])
        page.click("button.pf-m-secondary")
        page.click('button:has-text("Traditional authenticator")')
        page.fill("#validation-code-input", fresh_code(secret))
        page.click('button[name="continue"]')
        page.wait_for_url(lambda url: "/if/flow" not in url, timeout=20000)

        # 6 Before OTF
        oidc("otf", "openid profile", "oauth/authentik/callback")
        page.wait_for_selector('button[name="continue"]')
        look("6-before-otf", ["Continue to OTF", "mira", "OTF plans and applies the server infrastructure. It will see your name and staff groups.", "OTF keeps its own look after this page."], ["Application requires"])
        back = returns_to("otf.aethyrwatch.gg", lambda: page.click('button[name="continue"]'))
        ok("OTF gets its code", "code=" in back, back)

        # 5 Signed out of the panel
        returns_to("panel.aethyrwatch.gg", lambda: oidc("panel", "openid profile email", "auth/callback"))
        page.goto(f"{BASE}/application/o/panel/end-session/")
        page.wait_for_selector("#logout")
        look("5-signed-out", ["You are signed out", "You left this tool. You may still be signed in to other AethyrWatch tools.", "Sign in again", "Sign out of everything"], ["Log out of", "Log back", "Go back to overview"])
        ok("Sign in again goes to the panel", page.get_attribute("#logout + a", "href") == "https://panel.aethyrwatch.gg")
        page.click("#logout")
        page.wait_for_selector('input[name="uidField"]', timeout=20000)
        ok("Sign out of everything ends at the sign-in", True)

        # Not in the design: a passkey, a refusal, a flow that is not there, another language
        new_page()
        page.goto(flow)
        sign_in("kai")
        page.wait_for_selector('[name="stages"] button')
        page.click('[name="stages"] button:has-text("webauthn")')
        page.wait_for_selector("ak-stage-authenticator-webauthn")
        look("7-passkey", ["Set up a passkey"])

        new_page()
        page.goto(flow)
        sign_in("noor")
        page.wait_for_selector('[name="stages"] button')
        page.click('[name="stages"] button:has-text("totp")')
        page.wait_for_selector("qr-code svg")
        noor = re.search(r"secret=(\w+)", page.input_value('input[name="otp_uri"]'))[1]
        page.fill("#totp-code-input", totp(noor))
        page.click('button[name="continue"]')
        page.wait_for_url(lambda url: "/if/flow" not in url, timeout=20000)
        oidc("grafana", "openid", "login/generic_oauth")
        page.wait_for_timeout(2500)
        look("8-no-access")
        ok("a moderator does not get into Grafana", page.url.startswith(BASE), page.url)

        new_page(locale="de-DE")
        page.goto(flow)
        page.wait_for_selector('input[name="password"]')
        look("9-german", ["Passwor"], ["Staff only"])

        new_page(reduced_motion="reduce")
        page.goto(flow)
        page.wait_for_selector('input[name="password"]')
        moving = page.evaluate("parseFloat(getComputedStyle(document.querySelector('ak-flow-executor').shadowRoot.querySelector('main')).animationDuration)")
        ok("reduced motion", moving <= 0.001, moving)
        ok("nothing from other hosts", not foreign, foreign)
        browser.close()


try:
    main()
except Exception as error:
    failed += 1
    print("STOPPED:", error)
finally:
    down()
print("FAILED:" if failed else "all passed", failed or "")
sys.exit(bool(failed))
