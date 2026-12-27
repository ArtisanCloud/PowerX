// @vitest-environment node
// Offline browser fixture. No HTTP server, API calls or user session.
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import { createRequire } from "node:module";
import { expect, it } from "vitest";

const local = createRequire(import.meta.url);
it("checks keyboard, sizing, permission changes and recovery in Chromium", async () => {
  const { chromium } = local("playwright") as typeof import("playwright");
  const { build } = local("esbuild") as typeof import("esbuild");
  const { parse, compileScript } = local("@vue/compiler-sfc") as typeof import("@vue/compiler-sfc");
  const { compile } = local("tailwindcss") as typeof import("tailwindcss");
  const classes: string[] = [];
  const { outputFiles } = await build({
    write: false, bundle: true, platform: "browser",
    stdin: { resolveDir: process.cwd(), contents: [
      'import { createApp, h, reactive, ref, readonly } from "vue";',
      'import MessageItem from "./app/components/agent/MessageItem.vue";',
      'import { plannedBusinessMeta } from "./tests/support/agentBusinessReply";',
      'import { useI18n } from "#imports";',
      'import { user } from "~/stores/user";',
      'Object.assign(window, { ref, readonly, useI18n });',
      'const metadata = plannedBusinessMeta([["productListUnsupported", "checkInput"]]);',
      'const state = window.fixture = reactive({ user, metadata, gaps: [], available: true });',
      'const app = createApp({render:()=>h(MessageItem, { fallbackTraceTenantUuid:"tenant",',
      'fallbackTraceSessionId:8, fallbackTraceMessageId:41, message:{id:"42",role:"assistant",',
      'timestamp:new Date(), content:"PRIVATE", done:true, metadata:state.available ? state.metadata :',
      '{responseEvidenceState:"unavailable"} } })});',
      'app.component("UModal", {props:["open"],render(){return this.open ? h("section", this.$slots.body()) : null}});',
      'app.component("UButton",{render(){return h("button",this.$slots.default?.())}});',
      'for(const key of ["UIcon","UBadge","UAlert"]) app.component(key,{render:()=>null});',
      'app.mount("#app");',
    ].join("\n") },
    alias: { "~": resolve("app") },
    plugins: [{ name: "coverage-fixture", setup(builder) {
      builder.onResolve({ filter: /^~\/stores\/user$/ }, () => ({ path: "user", namespace: "fixture" }));
      builder.onResolve({ filter: /agentTraceService$/ }, () => ({ path: "trace", namespace: "fixture" }));
      builder.onResolve({ filter: /(TraceTimeline|TraceNodeDetails|ThinkBlock|AgentMarkdown)\.vue$/ },
        () => ({ path: "stub", namespace: "fixture" }));
      builder.onLoad({ filter: /^stub$/, namespace: "fixture" }, () => ({ contents: "export default {render:()=>null}" }));
      builder.onLoad({ filter: /^user$/, namespace: "fixture" }, () => ({
        resolveDir: process.cwd(),
        contents: 'import { reactive } from "vue"; export const user=reactive({isRoot:false,currentTenantUuid:"tenant"}); export const useUserStore=()=>user;',
      }));
      builder.onLoad({ filter: /^trace$/, namespace: "fixture" }, () => ({
        contents: 'export const useAgentTraceService=()=>({getReport:async q=>({...q,requirement_gaps:window.fixture.gaps})});',
      }));
      builder.onResolve({ filter: /^#imports$/ }, () => ({ path: "i18n", namespace: "fixture" }));
      builder.onLoad({ filter: /.*/, namespace: "fixture" }, () => ({
        resolveDir: process.cwd(),
        contents: String.raw`import zh from "./i18n/locales/zh.json";
          export const useI18n = () => ({ locale:{value:"zh"}, t: (key, args) => key.split(".").reduce((v,k)=>v[k],zh)
            .replace(/\{(\w+)\}/g,(_,k)=>String(args[k])) });`
      }));
      builder.onLoad({ filter: /\.vue$/ }, async ({ path }) => {
        const { descriptor } = parse(await readFile(path, "utf8"), { filename: path });
        for (const match of descriptor.template!.content.matchAll(/class="([^"]+)"/g)) classes.push(...match[1]!.split(/\s+/));
        return { contents: compileScript(descriptor, { id: path, inlineTemplate: true }).content, loader: "ts" };
      });
    } }],
  });
  const styles = await compile(await readFile(resolve("node_modules/tailwindcss/index.css"), "utf8"));
  const browser = await chromium.launch({ headless: true });
  try {
    for (const width of [1440, 375]) {
      const page = await browser.newPage({ viewport: { width, height: 812 }, offline: true });
      await page.setContent('<meta charset="UTF-8"><main style="padding:16px"><div id="app"></div></main>');
      await page.addStyleTag({ content: styles.build(classes) });
      await page.addScriptTag({ content: outputFiles[0]!.text });
      await page.evaluate(() => {
        const x = (window as any).fixture;
        x.metadata.business_reply.coverage = ["scope", "window", "order", "limit"].map((role, i) => ({
          role, stage: ["ready", "unsupported", "unsupported", "dependency"][i],
          result: "unused", earlier: false, optional: false,
        }));
        x.gaps = [{ number: 4, category: "dependency", requires: [3], affected: 0 }];
      });
      const user = page.locator("[data-coverage]");
      const admin = page.locator("[data-requirement-gaps]");
      expect(await admin.count()).toBe(0);
      expect(await user.locator("li").first().isVisible()).toBe(false);
      await user.locator("summary").focus();
      await page.keyboard.press("Enter");
      expect(await user.locator("li").last().isVisible()).toBe(true);
      const trace = page.getByRole("button", { name: "追踪本轮" });
      expect(await trace.count()).toBe(0);
      await page.evaluate(() => { (window as any).fixture.user.isRoot = true; });
      await trace.click();
      await admin.locator("summary").click();
      expect(await admin.innerText()).toContain("依赖第 3 项");
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      const spacing = await page.evaluate(() => document.querySelector("summary")!.getBoundingClientRect().top - document.querySelector("article")!.getBoundingClientRect().bottom);
      expect(spacing).toBeLessThanOrEqual(16);
      console.log("coverage browser", width, "answer-to-summary px", spacing);
      await page.evaluate(() => { (window as any).fixture.user.isRoot = false; });
      expect(await admin.count()).toBe(0);
      expect(await user.locator("li").last().isVisible()).toBe(true);
      await user.locator("summary").click();
      expect(await user.locator("li").last().isVisible()).toBe(false);
      await page.evaluate(() => { (window as any).fixture.available = false; });
      expect(await user.count()).toBe(0);
      await page.evaluate(() => { (window as any).fixture.available = true; });
      expect(await user.locator("summary").innerText()).toContain("4 项要求");
      expect(await page.locator("main").innerText()).not.toMatch(/PRIVATE|goal_01|sha256/);
      await page.close();
    }
  } finally {
    await browser.close();
  }
}, 30000);
