// Browser smoke for the actual settings page and Nuxt UI. Vite builds to an
// isolated directory. Playwright fulfills every request, without a web server.
import assert from "node:assert/strict";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { build } from "vite";
import vue from "@vitejs/plugin-vue";
import ui from "@nuxt/ui/vite";
import { chromium } from "playwright";

const scratch = await mkdtemp(resolve("agent-grants-browser-"));
const dist = join(scratch, "dist");
let browser;
try {
  await writeFile(join(scratch, "index.html"),
    '<!doctype html><html lang="zh"><meta name="viewport" content="width=device-width,initial-scale=1"><div id="app"></div><script type="module" src="./entry.js"></script></html>');
  await writeFile(join(scratch, "Root.vue"), `<script setup>
import Agents from "~/pages/settings/ai/agents.vue"
</script>
<template><UApp><Agents /></UApp></template>`);
  await writeFile(join(scratch, "entry.js"), `
    import { createApp, ref } from "vue"
    import ui from "@nuxt/ui/vue-plugin"
    import { createI18n } from "vue-i18n"
    import zh from "../i18n/locales/zh.json"
    import Root from "./Root.vue"
    import "../app/assets/css/main.css"
    const i18n = createI18n({ locale: "zh", legacy: false, messages: { zh } })
    window.useI18n = () => i18n.global
    window.useLocalePath = () => (p) => p
    window.useState = (_, fn) => ref(fn())
    createApp(Root).use(ui).use(i18n).mount("#app")
  `);
  await writeFile(join(scratch, "fixtures.js"), `
    export const useEnvStore = () => ({currentEnv: "dev"})
    export const useAgentTeamService = () => ({listTeams: async () => ({items: []})})
    export const useMetadataGovernanceService = () => ({
      listDictionaries: async () => ({items: [{uuid:"test",namespace:"corex.agent.category"}]}),
      listDictionaryItems: async () => ({items: []}),
    })
    export const useApiClient = () => ({
      get: async path => (await fetch(path)).json(),
      patch: async (path, data) => (await fetch(path, {method:"PATCH",body:JSON.stringify(data)})).json(),
    })
  `);
  const mock = join(scratch, "fixtures.js");
  await build({
    root: scratch,
    publicDir: false,
    configFile: false,
    logLevel: "error",
    resolve: {alias: {
      "~/composables/api/index": mock, "~/stores/envStore": mock,
      "~/composables/api/services/agentTeamService": mock,
      "~/composables/api/services/metadataGovernanceService": mock,
      "~": resolve("app"),
    }},
    plugins: [vue(), ui({ dts: false, autoImport: { imports: ["vue"] } })],
    build: {outDir: dist, minify: false},
  });
  browser = await chromium.launch({headless: true});
  for (const width of [1440, 390]) {
    const page = await browser.newPage({viewport: {width, height: 900}, serviceWorkers: "block"});
    const errors = [], saves = [];
    page.setDefaultTimeout(6000);
    page.on("pageerror", error => errors.push(error.message));
    const agent = {id: 3, uuid: "agent-3", key: "craft", name: "打样", ownerPluginId: "com.example.craft", status: "active"};
    const capability = op => ({
      capability_uuid: "uuid-" + op, capability_id: "craft." + op, permission_code: "craft.item:" + op,
      plugin_id: agent.ownerPluginId, display_name: op, tenant_enabled: true, agent_usable: true,
    });
    let grantRead = 0;
    await page.route("**/*", async route => {
      const req = route.request();
      const url = new URL(req.url());
      if (url.origin !== "https://test.invalid") return route.abort();
      const path = url.pathname;
      if (path === "/") return route.fulfill({path: join(dist, "index.html")});
      if (path.startsWith("/assets/")) return route.fulfill({path: join(dist, path)});
      if (path.startsWith("/admin/agents")) {
        let items = [];
        if (path === "/admin/agents") items = [agent];
        else if (path.endsWith("/grantable-capabilities")) items = [capability("read"), capability("write")];
        else if (path === "/admin/agents/agent-3/grants") {
          if (req.method() === "PATCH") saves.push(req.postDataJSON());
          else if (++grantRead === 2) return route.fulfill({json:{code:503,message:"grant-read-failed"}});
          else if (grantRead === 1) items = [
            {...capability("read"), agent_uuid:agent.uuid,status:"enabled"},
            {...capability("write"), agent_uuid:"wrong",status:"enabled"},
          ];
        } else errors.push("Unexpected API " + path);
        return route.fulfill({json:{code:200,data:{items}}});
      }
      return route.fulfill({json:{icons:{}}});
    });
    try {
      await page.goto("https://test.invalid/");
      const open = page.getByRole("button", {name:"配置权限"});
      await open.click();
      const dialog = page.getByRole("dialog");
      const tabs = dialog.getByRole("tab");
      const read = dialog.locator('[aria-label="craft.item:read"]');
      const write = dialog.locator('[aria-label="craft.item:write"]');
      const save = dialog.getByRole("button", {name:"保存",exact:true});
      await read.waitFor();
      assert.equal(await tabs.first().getAttribute("aria-selected"), "true");
      assert.equal(await read.getAttribute("aria-checked"), "true");
      assert.equal(await write.getAttribute("aria-checked"), "false");
      assert.ok(await save.isDisabled());
      await write.click();
      await tabs.last().click();
      await write.waitFor({state:"hidden"});
      await tabs.first().click();
      await write.waitFor();
      assert.equal(await write.getAttribute("aria-checked"), "true");
      assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1), "horizontal dialog overflow");
      await write.click();
      await read.focus();
      await page.keyboard.press("Space");
      await save.click();
      await dialog.waitFor({state:"hidden"});
      assert.deepEqual(saves,[{grants:[{capability_uuid:"uuid-read",permission_code:"craft.item:read",enabled:false}]}]);
      await open.click();
      await dialog.getByText("grant-read-failed").waitFor();
      assert.ok(await save.isDisabled());
      await page.keyboard.press("Escape");
      await dialog.waitFor({state:"hidden"});
      await open.click();
      await read.waitFor();
      assert.equal(await read.getAttribute("aria-checked"), "false");
      assert.equal(await write.getAttribute("aria-checked"), "false");
      assert.equal(grantRead,3);
      assert.equal(saves.length,1);
      assert.deepEqual(errors,[]);
      console.log("PASS", await browser.version(), width, "default, tabs, keyboard, save, error and reopen");
    } catch (error) {
      console.error("Failed viewport",width,errors,(await page.locator("body").innerText()).slice(0,900));
      throw error;
    } finally {
      await page.close();
    }
  }
} finally {
  await browser?.close();
  await rm(scratch, {recursive:true,force:true});
}
