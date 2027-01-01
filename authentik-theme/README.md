# The look of the staff's sign-in

Authentik's own pages with our CSS, for Authentik **2026.11.1**, the version in `cluster/authentik`. No template is changed. The design is in Figma, page "Sign-in".

| Path | What it is |
|---|---|
| `theme.css` | All styles, and the texts that differ from Authentik's |
| `40-theme.template.yaml` | The brand, and three flows of our own: sign-in, signed out, before OTF |
| `build` | Puts the CSS into the template. Run it after a change and commit the result; CI runs `build --check` |
| `blueprints/40-theme.yaml` | Made by `build`. The only file that Authentik reads |
| `assets/` | Pictures and fonts that the CSS names, and the fonts' licences |
| `tests/test_theme.py` | Walks through every page of a real Authentik, on throwaway containers that listen on 127.0.0.1 only |

The CSS cannot contain `<`, `>` or `&`: Authentik escapes them, and the rule would break. `build` refuses them.

## What the cluster has to do

1. Add `blueprints/40-theme.yaml` to the ConfigMap with the blueprints, for the worker. Authentik applies it again when it changes.
2. Mount these files from `assets/` in the **server** at `/web/dist/assets/aethyrwatch`, read-only: `lockup.svg`, `favicon.svg`, `backdrop.svg`, `backdrop-phone.svg`, `unbounded-600.woff2`, `manrope.woff2`, `cascadia-mono.woff2`. They are served at `/static/dist/assets/aethyrwatch/`. A new file there needs a line in the ConfigMap.
3. In the blueprint with the providers, name our flows, and apply this blueprint first (`metaapplyblueprint`, name `aethyrwatch-theme`):
   - every provider: `invalidation_flow: !Find [authentik_flows.flow, [slug, aethyrwatch-signed-out]]`. Else Authentik's own title shows.
   - only `otf`: `authorization_flow: !Find [authentik_flows.flow, [slug, aethyrwatch-otf-consent]]`. Else the page before OTF never shows.
4. By hand, once, because no blueprint can: Admin interface, System, Settings, set **Avatars** to `initials`. The default asks gravatar.com for a picture of every person.

The sign-in flow uses Authentik's own MFA stage, so `20-mfa.yaml` works for it unchanged. The default sign-in flow still exists at its address, with the same MFA stage.

Why our own flows: Authentik applies its default blueprints again after an upgrade, in no fixed order with ours, and would put its titles and fields back.

## When something changes

- **A new Authentik version**: change it in `cluster/`, run the test, look at the screenshots. The CSS names parts of Authentik's pages, and those may move.
- **OTF's scopes**: the text before OTF says what OTF sees. It is in `theme.css`, "The page before OTF".
- **Another language**: people with another browser language get Authentik's own texts in our look.
- **A theme that locks you out**: a recovery link opens Authentik without custom CSS.

The test: `tests/test_theme.py <folder for screenshots>`. It needs docker, Chromium and playwright for Python.
