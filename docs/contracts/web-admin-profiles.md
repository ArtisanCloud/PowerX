# Web Admin profiles v1

PowerX builds its standard Nuxt 4 / Vue 3 admin from `web-admin/`. A sibling repository can supply alternate views for the customer entry. The backend, auth session, tenant context and plugin installation remain owned by the same PowerX instance.

## Source layout

```text
Workspace/
  PowerX/
    backend/
    web-admin/
  example-powerx-admin/
    powerx-admin.json
    preview/accounts.png
    app/layouts/default.vue
    app/pages/settings/users/index.vue
    app/components/brand/PowerXBrand.vue
```

The build discovers a single sibling directory ending in `-powerx-admin` with a manifest. Set `POWERX_ADMIN_OVERLAY_DIR` to select an explicit directory, relative to the PowerX repository or absolute. A missing explicit manifest or multiple candidates fails the build. Use `POWERX_ADMIN_BUILD=ops` for a standalone official ops bundle. Only build trusted source repositories.

A view must match an existing `app/layouts/**/*.vue`, `app/pages/**/*.vue` or `app/components/**/*.vue` path. The standard router owns the URL, page metadata, layout selection and middleware. A customer layout renders the page through its default slot. Override Vue views can import Core components and composables with `~/`. Component boundaries forward attributes, events and slots. A React application requires its own integration boundary. The v1 loader accepts Vue single-file components.

## Manifest

```json
{
  "schemaVersion": 1,
  "id": "example",
  "name": "Example",
  "preview": "preview/accounts.png",
  "menu": {
    "mode": "explicit",
    "groups": [
      { "title": "Accounts", "items": ["role_management", { "id": "user_management", "title": "Members" }] }
    ]
  }
}
```

Group and item arrays define the display order. Items reference a Core menu ID or `plugin:<plugin-id>:<menu-id>`. Plugin manifests should declare stable item IDs. An object can also supply a display title and icon. The frontend selects only visible targets in the backend menu for the current identity. It drops missing items and empty groups. The page guard and login destination use the same result. Menu customization grants no API permissions. Installing a plugin makes its entries eligible when the backend returns them.

## Identify a customer directory in Setup

Under **Domain & HTTPS → Customer admin project directory**, enter the server path and select **Identify directory**. The installer accepts an absolute path inside the configured workspace or a workspace-relative directory name. It reads the repository's `powerx-admin.json` on demand and displays the declared name, menu groups, item count, and optional screenshot. Select **Use** to make it the default, or **Use standard PowerX** to clear the selection. Selecting a profile persists its ID, normalized directory and manifest digest on completion. Setup rechecks the selection before saving and completing. Existing pathless installations remain valid.

The optional `preview` is a repository-relative PNG or JPEG of up to 2 MiB and 8192 pixels per side. The installer reads it inside the repository and serves the image bytes. Profiles without an image display their menu summary. Identification is available only before installation. It never runs project code.

Set `POWERX_ADMIN_WORKSPACE` to the server workspace visible to the backend. For containers, mount each approved customer repository read-only at its host path. For example, set the workspace to `/srv/craft` and mount `/srv/craft/example-powerx-admin:/srv/craft/example-powerx-admin:ro`. Other workspace contents can remain outside the container. A native checkout can also infer the workspace from its checkout root.

The paired build reports `POWERX_ADMIN_PROFILE_ID` and `POWERX_ADMIN_MANIFEST_SHA256`. Pass both to the backend with the customer bundle from that build. Setup compares the manifest's SHA-256 to the backend pin and the fingerprint embedded in the customer bundle. An unshipped or outdated manifest can be identified and previewed. Enabling its pages requires publishing the matching build. Rebuild when changing Vue overrides, including changes that leave the manifest identical.

## Development and release

Run from `PowerX/web-admin`. Development uses `npm run dev`; restart after changing the manifest or adding override files. Use the workspace, profile ID and manifest digest above on the shared backend when testing directory selection.

```sh
npm ci
npm run build:admin-entries
```

The paired build creates `.output-customer` and `.output-ops`, each with its own `server/index.mjs`. Deploy both against the same backend version. Run each on its own port behind a distinct origin. Set upstream, public origin and WS origin for each service according to the deployment. Route API, plugin and WebSocket traffic using the usual PowerX proxy rules. Include both origins in the instance's admin-origin configuration. Use host-scoped session cookies. For example, start the compiled listeners as separate services with the following commands.

```sh
HOST=127.0.0.1 PORT=3100 POWERX_BACKEND=http://127.0.0.1:8080 node .output-customer/server/index.mjs
HOST=127.0.0.1 PORT=3101 POWERX_BACKEND=http://127.0.0.1:8080 node .output-ops/server/index.mjs
```

Complete Setup through the customer entry. The default interface is stored in the instance installation config. Existing installations default to standard. On an installed instance, Root can change the default on the ops entry under System settings → basic settings. This persists an instance-wide override in system settings. Ops always serves standard views and checks the Root-only system endpoint before entering the authenticated UI. Plugin installation uses the existing Root-only API. Serve the original standard build for ops, and leave its entry role set to ops.

For an upgrade, pin the new Core and overlay revisions, rebuild both entries, review changes to overridden files, and exercise each advertised customer menu, plugin iframe, and Root maintenance entry before publishing. Retain the paired UI bundles with their backend and customer revision. The existing official image-upgrade manifest does not independently describe customer overlay builds.

For a dedicated customer hostname on an already configured instance, set
`NUXT_PUBLIC_ADMIN_ENTRY_PINNED=true` on that customer frontend to always use
its bundled profile. The default follows the instance setting. The Ops frontend
always serves the standard view and verifies Root access with the backend.
A menu rule may declare a `fallbackId` for an older installed plugin. Both IDs
are resolved against the visible menu returned for the signed-in account.
