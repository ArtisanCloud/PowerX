import { writeFile } from "node:fs/promises";
import { test, expect } from "@playwright/test";
import { businessMeta, plannedBusinessMeta, productMeta } from "../../support/agentBusinessReply";

for (const viewport of [
  { width: 1440, height: 1000 },
  { width: 390, height: 844 },
]) {
  test(`separates individual, team and unclassified sessions at ${viewport.width}px`, async ({
    browser,
    baseURL,
  }, info) => {
    const tenant = "f23491d2-b8cd-4107-a17b-301a44168aa6";
    const agentUUID = "ff08c8c4-dc14-4a83-aaf2-9b966e20b8b1";
    const expiresAt = Date.now() + 3_600_000;
    const auth = {
      version: 1,
      sessionId: "agent-browser-fixture",
      revision: 1,
      status: "active",
      accessToken: `header.${Buffer.from(JSON.stringify({ tid: tenant, exp: Math.floor(expiresAt / 1000) })).toString("base64url")}.fixture`,
      refreshToken: "fixture",
      tokenType: "Bearer",
      expiresAt,
      scope: "access",
      tenantUuid: tenant,
    };
    const context = await browser.newContext({
      baseURL,
      viewport,
      locale: "zh-CN",
      timezoneId: "Asia/Shanghai",
      storageState: {
        cookies: [],
        origins: [
          {
            origin: baseURL!,
            localStorage: [
              { name: "welcome_guide_completed", value: "true" },
              { name: "powerx.session", value: JSON.stringify(auth) },
            ],
          },
        ],
      },
    });
    const page = await context.newPage();
    const errors: string[] = [];
    const consoleErrors: string[] = [];
    page.on("pageerror", (error) => {
      errors.push(error.message);
      console.error("PAGE_ERROR", error.message);
    });
    page.on("console", (message) => {
      if (message.type() === "error") {
        consoleErrors.push(message.text());
        console.error("BROWSER_ERROR", message.text());
      }
    });
    const unavailable = plannedBusinessMeta();
    const noVisibleRecord = businessMeta("blocked", "routing.object_denied");
    const empty = plannedBusinessMeta([["empty", "adjustFilters"]], "completed");
    const partial = plannedBusinessMeta([
      ["result", "none", "草稿"], ["spuCodeRequired", "provideInput"], ["unknown", "checkReceipt"],
    ], "partial");
    const latestAt = new Date().toISOString();
    const products = productMeta(23, 10);
    const longName = "超长商品名" + "ABCDE".repeat(45) + "<img src=x>";
    products.business_reply.items[0]!.products.items[9]!.name = longName;
    const turns = [
      { question: "帮我查一下尚未接入的资料", meta: unavailable,
        reply: "这次请求没有执行，我还无法确认结果。你可以先到对应的业务页面查看。" },
      { question: "查一下这件商品的状态", meta: plannedBusinessMeta([["spuCodeRequired", "provideInput"]], "needs_input"),
        reply: "请提供完整的 SPU 编码，我再帮你查商品状态。" },
      { question: "PX-DEMO-0010", meta: plannedBusinessMeta([["result", "none", "已发布"]], "completed"),
        reply: "已发布" },
      { question: "目前我们最新的有多少个商品，给我前十个就行", meta: products,
        reply: "你目前可以查看 23 件商品。" },
      { question: "只要总数", meta: productMeta(12, 1, true), reply: "你目前可以查看 12 件商品。" },
      { question: "有哪些商品？", meta: productMeta(0), reply: "当前可查看的商品有 0 件。" },
      { question: "前 12 件", meta: plannedBusinessMeta([["productListLimit", "checkInput"]]),
        reply: "一次可以列出 1 到 10 件商品。请告诉我你想看几件。" },
    ].map(({ question, meta, reply }, i) => {
      const common = { sessionId: 101, agentId: 8, createdAt: new Date().toISOString() };
      const user = { ...common, id: 215 + i * 2, role: "user", content: question, meta: {} };
      const assistant = { ...common, id: user.id + 1, role: "assistant", content: reply, meta };
      return { user, assistant };
    });
    const first = turns[0]!;
    let submitted = 0;
    const sessions = [
      {
        id: 101,
        sessionType: "agent",
        teamId: 0,
        title: "独立会话记录",
        agentId: 8,
      },
      {
        id: 103,
        sessionType: "team",
        teamId: 3,
        title: "团队甲会话记录",
        agentId: 8,
      },
      {
        id: 104,
        sessionType: "team",
        teamId: 4,
        title: "团队乙会话记录",
        agentId: 8,
      },
      {
        id: 199,
        sessionType: "legacy",
        teamId: 0,
        title: "旧版对话示例",
        agentId: 8,
      },
    ];
    const requests: {
      path: string;
      method: string;
      params: Record<string, string>;
      body?: any;
    }[] = [];
    // Both the event bus and the chat connection probe use synthetic auth here.
    // Keep all sockets in this test context off the running gateway.
    await context.routeWebSocket(/.*/, (socket) => socket.close());
    await context.route("**/api/**", async (route) => {
      const request = route.request(),
        url = new URL(request.url()),
        path = url.pathname;
      if (!path.startsWith("/api/") || path.startsWith("/api/_nuxt_icon/"))
        return route.continue();
      const headers = {
        "access-control-allow-origin": new URL(baseURL!).origin,
        "access-control-allow-credentials": "true",
        "access-control-allow-methods": "GET,POST,PATCH,DELETE,OPTIONS",
        "access-control-allow-headers": "*",
      };
      if (request.method() === "OPTIONS")
        return route.fulfill({ status: 204, headers });
      const body = request.postDataJSON?.();
      requests.push({
        path,
        method: request.method(),
        params: Object.fromEntries(url.searchParams),
        body,
      });
      const json = (data: unknown) =>
        route.fulfill({ headers, json: { code: 200, message: "ok", data } });
      if (path.endsWith("/setup/status"))
        return json({
          configured: true,
          requires_login: true,
          restart_required: false,
          install_status: "installed",
        });
      if (path.endsWith("/user/auth/me/context"))
        return json({
          is_root: true,
          current_tenant_uuid: tenant,
          current_member_id: 1,
          user: {
            id: 1,
            email: "fixture@example.invalid",
            display_name: "Fixture",
            status: 1,
            is_root: true,
          },
          members: [
            {
              tenant_uuid: tenant,
              tenant_name: "Fixture",
              member_id: 1,
              is_admin: true,
            },
          ],
        });
      if (path.endsWith("/admin/menus"))
        return json({
          categories: [
            {
              id: "agent",
              title: "智能体",
              children: [
                {
                  id: "sessions",
                  title: "智能会话",
                  path: "/agent/sessions",
                  origin: "core",
                  visible: true,
                },
                {
                  id: "teams",
                  title: "团队任务",
                  path: "/agent/team-tasks",
                  origin: "core",
                  visible: true,
                },
              ],
            },
          ],
        });
      if (path.endsWith("/admin/agents"))
        return json({
          items: [
            {
              id: 8,
              uuid: agentUUID,
              name: "共用负责人",
              key: "browser.leader",
              status: "active",
              env: "dev",
              source: "core",
              meta: {},
            },
          ],
        });
      if (path.endsWith("/admin/agents/teams"))
        return json({
          items: [3, 4].map((id) => ({
            id,
            tenant_uuid: tenant,
            parent_agent_id: 8,
            team_key: `fixture.${id}`,
            display_name_i18n: { "zh-CN": id === 3 ? "团队甲" : "团队乙" },
            status: "active",
          })),
        });
      if (path.endsWith("/settings/active") || path.endsWith("/ai-setting"))
        return json({ provider: "fixture", model: "fixture", params: {} });
      if (path.endsWith("/agents/sessions")) {
        if (request.method() === "POST") {
          const session = {
            id: 200 + sessions.length,
            title: "未命名会话",
            latestAt,
            agentId: 8,
            sessionType: body.sessionType,
            teamId: body.teamId,
          };
          sessions.push(session);
          return json(session);
        }
        return json({
          items: sessions.filter(
            (s) =>
              s.sessionType === url.searchParams.get("session_type") &&
              (s.sessionType !== "team" ||
                String(s.teamId) === url.searchParams.get("team_id")),
          ).map(session => ({ ...session, latestAt })),
        });
      }
      const messages = path.match(/\/agents\/sessions\/(\d+)\/messages$/);
      if (messages) {
        const session = sessions.find((s) => s.id === Number(messages[1]))!;
        return json({
          items: [
            {
              id: session.id * 2,
              sessionId: session.id,
              agentId: 8,
              role: "user",
              content: `${session.title}的提问`,
              createdAt: new Date().toISOString(),
              meta: {},
            },
            {
              id: session.id * 2 + 1,
              sessionId: session.id,
              agentId: 8,
              role: "assistant",
              content: `${session.title}的回答`,
              createdAt: new Date().toISOString(),
              meta: {},
            },
            ...(session.id === 101 ? [
              { id: 209, sessionId: 101, agentId: 8, role: "user", content: "查一下符合条件的记录", createdAt: latestAt, meta: {} },
              { id: 210, sessionId: 101, agentId: 8, role: "assistant", content: "已核验完成 1 项", createdAt: latestAt, meta: empty },
              { id: 211, sessionId: 101, agentId: 8, role: "user", content: "请分别告诉我这三件事的结果", createdAt: latestAt, meta: {} },
              { id: 212, sessionId: 101, agentId: 8, role: "assistant", content: "已完成分析", createdAt: latestAt, meta: partial },
              { id: 213, sessionId: 101, agentId: 8, role: "user", content: "查询示例商品的状态", createdAt: latestAt, meta: {} },
              { id: 214, sessionId: 101, agentId: 8, role: "assistant", content: "目标 1 · 当前无法执行此操作", createdAt: latestAt, meta: noVisibleRecord },
            ] : []),
            ...(session.id === 101 ? turns.slice(0, submitted).flatMap(t => [t.user, t.assistant]) : []),
          ],
        });
      }
      if (path.endsWith("/agents/stream/sse") && url.searchParams.get("q")) {
        const turn = turns[submitted]!;
        expect(url.searchParams.get("q")).toBe(turn.user.content);
        submitted++;
        const { meta, content } = turn.assistant;
        const success = meta.outcome === "completed";
        const frame = (event: string, data: unknown) =>
          `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
        return route.fulfill({
          headers, contentType: "text/event-stream",
          body: [
            frame("meta", { session_id: "101", user_message_id: String(turn.user.id), assistant_message_id: turn.assistant.id }),
            ...(turn === first ? [frame("agent_run.task_failed", { payload: unavailable.run_state.tasks[1] })] : []),
            frame("final", {
              success, metadata: { ...meta, business_reply: undefined },
              data: { content, response_envelope: meta.response_envelope, business_reply: meta.business_reply },
            }),
            frame("agent_run.ended", { payload: { success } }),
            frame("end", { success }),
          ].join(""),
        });
      }
      if (path.endsWith("/agents/stream/sse"))
        return route.fulfill({
          headers,
          contentType: "text/event-stream",
          body: ': connected\n\nevent: end\ndata: {"success":true}\n\n',
        });
      return json({ items: [], total: 0 });
    });
    try {
      await page.goto("/agent/sessions");
      await expect(page.getByText("启动中…", { exact: true })).toHaveCount(0);
      const skip = page.getByRole("button", { name: "跳过引导", exact: true });
      if (await skip.isVisible()) await skip.click();
      const collapse = page
        .getByRole("complementary")
        .getByRole("button", { name: "收起", exact: true })
        .first();
      const workspace = page.getByTestId("agent-workspace");
      await expect(
        workspace.getByText("独立会话记录", { exact: true }),
      ).toBeVisible({ timeout: 20000 });
      const dismissMobileNav = async () => {
        if (viewport.width >= 768) return;
        await expect(page.getByText("启动中…", { exact: true })).toHaveCount(0);
        const bounds = await collapse.boundingBox();
        if (bounds && bounds.x >= 0) await collapse.click();
        await expect
          .poll(async () => {
            const b = await page.getByRole("complementary").boundingBox();
            return b ? b.x + b.width : 0;
          })
          .toBeLessThanOrEqual(2);
      };
      await dismissMobileNav();
      await expect(
        workspace.getByText("团队甲会话记录", { exact: true }),
      ).toHaveCount(0);
      await workspace.getByText("独立会话记录", { exact: true }).click();
      await expect(
        workspace.getByText("独立会话记录的回答", { exact: true }),
      ).toBeVisible();
      await expect(workspace.getByRole("tab", { name: /当前会话|待确认历史/ })).toHaveCount(0);
      const openHistory = workspace.getByRole("button", { name: "旧版记录", exact: true });
      const draft = workspace.locator("textarea");
      await draft.fill("还没发出去的草稿");
      const chatSearch = workspace.getByPlaceholder("搜索会话");
      await chatSearch.fill("独立");
      await expect(workspace.getByRole("button", { name: "新建会话" })).toBeEnabled();
      expect(requests.filter((r) => r.params.session_type === "legacy")).toHaveLength(0);
      await openHistory.focus();
      await page.keyboard.press("Enter");
      const dialog = page.getByRole("dialog", { name: "旧版记录（只读）" });
      await expect(dialog).toBeVisible();
      await expect(dialog.getByText(/单聊还是团队任务/)).toBeVisible();
      await expect(dialog.getByText("独立会话记录", { exact: true })).toHaveCount(0);
      const historySearch = dialog.getByPlaceholder("搜索会话");
      await historySearch.fill("不存在");
      await expect(dialog.getByText("没有匹配的旧版记录")).toBeVisible();
      await historySearch.fill("对话");
      const older = dialog.getByRole("button", { name: "旧版对话示例", exact: true });
      await older.click();
      await expect(
        dialog.getByText("旧版对话示例的提问", { exact: true }),
      ).toBeVisible();
      await expect(dialog.getByText("旧版对话示例的回答", { exact: true })).toBeVisible();
      await expect(dialog.locator("textarea")).toHaveCount(0);
      await expect(
        dialog.getByRole("button", { name: /新建|清空|重试|重新编辑|删除|发送/ }),
      ).toHaveCount(0);
      const historyRequests = requests.filter((r) => r.params.session_type === "legacy");
      expect(historyRequests.map((r) => r.method)).toEqual(["GET", "GET"]);
      expect(historyRequests[0]?.params.agent_uuid).toBe(agentUUID);
      expect(historyRequests[1]?.path).toMatch(/\/agents\/sessions\/199\/messages$/);
      expect(historyRequests.every((r) => !r.params.team_id)).toBe(true);
      expect(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
      await page.screenshot({ path: info.outputPath(`history-${viewport.width}.png`) });
      if (viewport.width < 768) {
        await dialog.getByRole("button", { name: "返回列表" }).click();
        await expect(older).toBeFocused();
      }
      await expect(historySearch).toHaveValue("对话");
      await page.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      await expect(openHistory).toBeFocused();
      await expect(draft).toHaveValue("还没发出去的草稿");
      await expect(chatSearch).toHaveValue("独立");
      await expect(draft).toBeEnabled();
      await expect(
        workspace.getByText("独立会话记录的回答", { exact: true }),
      ).toBeVisible();
      await draft.clear();
      await chatSearch.clear();
      await page.screenshot({ path: info.outputPath(`chat-${viewport.width}.png`) });
      await workspace
        .getByRole("link", { name: "团队任务", exact: true })
        .click();
      await expect(
        workspace.getByText("团队甲会话记录", { exact: true }),
      ).toBeVisible();
      await expect(
        workspace.getByText("独立会话记录", { exact: true }),
      ).toHaveCount(0);
      await workspace.getByText("团队甲会话记录", { exact: true }).click();
      await expect(
        workspace.getByText("团队甲会话记录的回答", { exact: true }),
      ).toBeVisible();
      await openHistory.click();
      await older.click();
      await expect(dialog.getByText("旧版对话示例的回答", { exact: true })).toBeVisible();
      await dialog.getByRole("button", { name: "关闭", exact: true }).click();
      await expect(dialog).toBeHidden();
      await expect(workspace.getByText("团队甲会话记录的回答", { exact: true })).toBeVisible();
      expect(requests.filter((r) => r.params.session_type === "legacy").every(
        (r) => r.method === "GET" && !r.params.team_id,
      )).toBe(true);
      await workspace
        .getByRole("button", { name: "新建任务", exact: true })
        .click();
      await expect(
        workspace.getByText("未命名会话", { exact: true }),
      ).toBeVisible();
      expect(
        requests
          .filter(
            (r) => r.path.endsWith("/agents/sessions") && r.method === "POST",
          )
          .at(-1)?.body,
      ).toMatchObject({ sessionType: "team", teamId: 3 });
      await page.goto("/agent/team-tasks?team_id=4");
      await expect(
        workspace.getByText("团队乙会话记录", { exact: true }),
      ).toBeVisible();
      await dismissMobileNav();
      await expect(
        workspace.getByText("团队甲会话记录", { exact: true }),
      ).toHaveCount(0);
      await workspace
        .getByRole("button", { name: "新建任务", exact: true })
        .click();
      await expect(
        workspace.getByText("未命名会话", { exact: true }),
      ).toBeVisible();
      await workspace.getByText("团队乙会话记录", { exact: true }).click();
      await expect(workspace.getByText("团队乙会话记录的回答", { exact: true })).toBeVisible();
      if (viewport.width < 768) {
        await workspace.getByRole("button", { name: "收缩面板", exact: true }).click();
        await expect(workspace.getByText("团队乙会话记录的回答", { exact: true })).toBeVisible();
        await workspace.getByRole("button", { name: "展开面板", exact: true }).click();
        await expect(workspace.getByText("团队乙会话记录的回答", { exact: true })).toBeVisible();
        await workspace.getByRole("button", { name: "收缩面板", exact: true }).click();
      }
      const box = await workspace.boundingBox();
      expect(box!.width).toBeGreaterThan(200);
      expect(box!.x + box!.width).toBeLessThanOrEqual(viewport.width + 2);
      await expect(page.getByText("启动中…", { exact: true })).toHaveCount(0);
      const composer = await workspace.locator("textarea").boundingBox();
      expect(composer!.width).toBeGreaterThan(180);
      expect(composer!.x + composer!.width).toBeLessThanOrEqual(
        viewport.width + 2,
      );
      await page.screenshot({
        path: info.outputPath(`workspace-${viewport.width}.png`),
        fullPage: true,
      });

      // The same decision has success=false in the stream and isError=false in history.
      await page.goto("/agent/sessions");
      const personal = workspace.getByText("独立会话记录", { exact: true });
      const openPersonal = async () => {
        await expect(personal).toBeVisible({ timeout: 20000 });
        await dismissMobileNav();
        await personal.click();
        await expect(workspace.getByText("独立会话记录的回答")).toBeVisible();
        await expect(workspace.getByText(/^我没法确认这条记录/)).toBeVisible();
        if (viewport.width < 768)
          await workspace.getByRole("button", { name: "收缩面板", exact: true }).click();
      };
      await openPersonal();
      const emptyReply = workspace.getByText(/^没有找到符合这些条件的记录/);
      const partialReply = workspace.getByText(/^1\. 草稿.*完整的 SPU 编码.*不要重复提交/s);
      await expect(emptyReply).toHaveCount(1);
      await expect(partialReply).toHaveCount(1);
      await partialReply.scrollIntoViewIfNeeded();
      const partialBox = await partialReply.boundingBox();
      expect(partialBox!.x + partialBox!.width).toBeLessThanOrEqual(viewport.width + 2);
      await page.screenshot({ path: info.outputPath(`mixed-${viewport.width}.png`) });
      await draft.fill(first.user.content);
      await draft.press("Control+Enter");
      const answer = workspace.getByText(first.assistant.content, { exact: true });
      for (const phase of ["live", "history"]) {
        if (phase === "history") {
          await page.reload();
          await openPersonal();
        }
        await expect(answer).toBeVisible();
        await expect(answer).toHaveCount(1);
        await expect(emptyReply).toHaveCount(1);
        await expect(partialReply).toHaveCount(1);
        await expect(workspace.getByText(/执行过程|已完成分析|已核验完成|原文报告值|复制追踪信息|目标 1 ·/)).toHaveCount(0);
        await expect(draft).toBeEnabled();
        expect(submitted).toBe(1);
        // History opens at a prior turn. The jump button may already be
        // leaving the DOM if the live reply brought us to the bottom.
        if (phase === "history") await answer.evaluate(el => el.scrollIntoView({ block: "center" }));
        await expect(answer).toBeInViewport({ ratio: 0.99 });
        const rect = await answer.boundingBox();
        expect(rect!.x + rect!.width).toBeLessThanOrEqual(viewport.width + 2);
        await page.screenshot({ path: info.outputPath(`business-${phase}-${viewport.width}.png`) });
      }
      // Exercise the same-session prompt and answer on both viewport sizes.
      // The browser receives only mocked SSE. The Go adapter test verifies the read count.
      // A product row can also say "已发布". Match the standalone reply,
      // so listing four published products doesn't look like four replays.
      const turnReply = (content: string) => content === "已发布"
        ? page.locator("article", { hasText: /^已发布$/ })
        : page.getByText(content, { exact: true });
      const checkList = async (phase: string) => {
        const article = workspace.locator("article").filter({ hasText: turns[3]!.assistant.content });
        await expect(article.locator("li")).toHaveCount(10);
        await expect(article.locator("li").last()).toContainText(longName);
        await expect(article.locator("img, a")).toHaveCount(0);
        await expect(article.getByText("以下 10 件按最近更新时间排列。")).toBeVisible();
        await expect(article.locator("time").first()).toHaveText("更新于 2026-12-20 21:20");
        if (phase === "live") {
          await expect(article.getByText(turns[3]!.assistant.content, { exact: true })).toBeInViewport();
        } else {
          await article.getByText("帆布包", { exact: true }).scrollIntoViewIfNeeded();
        }
        await expect(article.getByText("帆布包", { exact: true })).toBeInViewport();
        const result = await article.evaluate(el => ({
          width: el.clientWidth, scroll: el.scrollWidth, right: el.getBoundingClientRect().right,
        }));
        expect(result.scroll).toBeLessThanOrEqual(result.width + 1);
        expect(result.right).toBeLessThanOrEqual(viewport.width + 2);
        await page.screenshot({ path: info.outputPath(`products-${phase}-${viewport.width}.png`) });
        if (phase === "live") {
          await workspace.getByRole("button", { name: /回到底部|条新消息/ }).click();
          await expect(article.locator("time").last()).toBeInViewport();
        }
      };
      for (const { user, assistant } of turns.slice(1)) {
        await draft.fill(user.content);
        await draft.press("Control+Enter");
        await expect(turnReply(assistant.content)).toBeVisible();
        if (assistant === turns[3]!.assistant) await checkList("live");
        await expect(draft).toBeEnabled();
      }
      await page.reload();
      await openPersonal();
      for (const { assistant } of turns) {
        await expect(turnReply(assistant.content)).toHaveCount(1);
      }
      await checkList("history");
      const last = turnReply(turns[2]!.assistant.content);
      await last.scrollIntoViewIfNeeded();
      await expect(last).toBeInViewport();
      await page.evaluate(() => {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true, value: { writeText: async (text: string) => { document.body.dataset.copied = text; } },
        });
      });
      const row = workspace.locator("div.group").filter({
        has: turnReply(turns[2]!.assistant.content),
      });
      await row.hover();
      await row.getByRole("button", { name: "复制", exact: true }).click();
      await expect(page.locator("body")).toHaveAttribute("data-copied", turns[2]!.assistant.content);
      const listRow = workspace.locator("div.group").filter({ hasText: turns[3]!.assistant.content });
      await listRow.hover();
      await listRow.getByRole("button", { name: "复制", exact: true }).click();
      await expect(page.locator("body")).toHaveAttribute("data-copied", /23 件商品.*10 件.*帆布包.*PX-TEST-109/s);
      await expect(workspace.getByText(/执行过程|已核验完成|复制追踪信息/)).toHaveCount(0);
      const retry = workspace.getByRole("button", { name: "重试", exact: true });
      await expect(retry).toHaveCount(1);
      await expect(workspace.locator("div.group").filter({
        has: page.getByText("独立会话记录的回答", { exact: true }),
      }).getByRole("button", { name: "重试", exact: true })).toHaveCount(1);
      for (const { assistant } of turns) {
        const message = workspace.locator("div.group").filter({
          has: turnReply(assistant.content),
        });
        await expect(message).toHaveCount(1);
        await expect(message.getByRole("button", { name: "重试", exact: true })).toHaveCount(0);
      }
      expect(submitted).toBe(turns.length);
      await page.screenshot({ path: info.outputPath(`continued-${viewport.width}.png`) });
      expect(errors).toEqual([]);
      expect(consoleErrors).toEqual([]);
    } finally {
      await writeFile(
        info.outputPath("browser-diagnostics.json"),
        JSON.stringify(
          {
            url: page.url(),
            errors,
            requests,
            text: await page
              .locator("body")
              .innerText()
              .catch(() => ""),
            html: (await page.content().catch(() => "closed")).slice(-3000),
          },
          null,
          2,
        ),
      );
      await info.attach("browser-diagnostics", {
        body: JSON.stringify(
          {
            url: page.url(),
            errors,
            requests,
            text: await page
              .locator("body")
              .innerText()
              .catch(() => ""),
          },
          null,
          2,
        ),
        contentType: "application/json",
      });
      await context.close();
    }
  });
}
