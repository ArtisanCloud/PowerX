import { expect, test } from "@playwright/test";

const tenant = "00000000-0000-4000-8000-000000000001";
const id = "00000000-0000-4000-8000-000000000002";
const bindingID = "00000000-0000-4000-8000-000000000003";
const taskID = "00000000-0000-4000-8000-000000000004";
const asset = "00000000-0000-4000-8000-000000000005";
const native = "provider/unregistered.fixture";
const modelKey = "openai/~px~" + id + "/" + native;
const generate = "openai.images.generations.json.v1",
  json = "openai.images.edits.json.v1",
  multipart = "openai.images.edits.multipart.v1";
const chat = "openai.chat.completions.v1",
  responses = "openai.responses.v1",
  speech = "openai.audio.speech.v1";
const templates = [
  {
    id: generate,
    operation: "text_to_image",
    path: "/images/generations",
    method: "POST",
    content_type: "application/json",
  },
  {
    id: json,
    operation: "image_edit",
    path: "/images/edits",
    method: "POST",
    content_type: "application/json",
    encoding: "data_url",
    image_field: "images",
    item_field: "image_url",
  },
  {
    id: multipart,
    operation: "image_edit",
    path: "/images/edits",
    method: "POST",
    content_type: "multipart/form-data",
    encoding: "binary",
    image_field: "image[]",
    fields: { model: "model", format: "output_format" },
  },
  {
    id: chat,
    operation: "chat",
    path: "/chat/completions",
    method: "POST",
    content_type: "application/json",
    fields: { max_tokens: "max_tokens" },
  },
  {
    id: responses,
    operation: "chat",
    path: "/responses",
    method: "POST",
    content_type: "application/json",
    fields: { max_tokens: "max_output_tokens" },
  },
  {
    id: speech,
    operation: "speech",
    path: "/audio/speech",
    method: "POST",
    content_type: "application/json",
    fields: { format: "response_format" },
  },
];
const limits = {
  max_images: 16,
  max_image_bytes: 5242880,
  max_total_image_bytes: 20971520,
  max_image_pixels: 36000000,
};
const image_options = {
  ...limits,
  input_formats: ["png", "jpeg", "webp"],
  formats: ["png", "jpeg", "webp"],
  sizes: ["1024x1024", "1536x1024"],
  qualities: ["auto", "low", "medium", "high"],
  max_count: 10,
};
const connection_defaults = {
  ...limits,
  name: "",
  gateway_type: "openai",
  enabled: true,
  timeout_seconds: 300,
  max_request_bytes: 33554432,
  allowed_protocols: templates.map((t) => t.id),
};
for (const narrow of [false, true]) {
  test(`connection, explicit capabilities and one paid task via SSE (${narrow ? "mobile" : "desktop"})`, async ({
    page,
  }, info) => {
    test.setTimeout(180000);
    await page.setViewportSize(
      narrow ? { width: 390, height: 844 } : { width: 1440, height: 980 },
    );
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    await page.addInitScript((tenant) => {
      const expiresAt = Date.now() + 3600000;
      const token = `header.${btoa(JSON.stringify({ exp: Math.floor(expiresAt / 1000), tid: tenant }))}.fixture`;
      localStorage.setItem(
        "powerx.session",
        JSON.stringify({
          version: 1,
          status: "active",
          sessionId: "protocol-proof",
          revision: 1,
          accessToken: token,
          refreshToken: "fixture",
          tokenType: "Bearer",
          expiresAt,
          scope: "access",
          tenantUuid: tenant,
        }),
      );
      localStorage.setItem("welcome_guide_completed", "true");
      localStorage.setItem("px_locale", "zh");
    }, tenant);
    let connection: any,
      binding: any,
      discovered = false,
      succeeded = false;
    let priorFailure = false;
    const failedTrial = "35555555-5555-4555-8555-555555555555";
    const submissions: any[] = [],
      writes: string[] = [];
    const otherBindings = new Map<string, unknown>();
    let streams = 0,
      reads = 0,
      refreshes = 0;
    const initial = {
      contract_version: 2,
      status: "queued",
      revision: 1,
      task_uuid: taskID,
      model_key: modelKey,
      capability: "image_generation",
      assets: [],
    };
    await page.routeWebSocket(/\/api\/ws/, (ws) => ws.close());
    await page.route(
      (url) => url.pathname.startsWith("/api/"),
      async (route) => {
        const request = route.request(),
          url = new URL(request.url()),
          path = url.pathname;
        if (path.includes("/_nuxt_icon/")) return route.fallback();
        const method = request.method(),
          body = method === "GET" ? {} : request.postDataJSON();
        let data: any = {};
        if (path.endsWith("/setup/status"))
          data = {
            configured: true,
            requires_login: true,
            install_status: "installed",
          };
        else if (path.endsWith("/me/context"))
          data = {
            is_root: true,
            current_tenant_uuid: tenant,
            current_member_id: 1,
            user: { id: 1, display_name: "协议验收", status: 1, is_root: true },
            members: [
              {
                tenant_uuid: tenant,
                tenant_name: "验收",
                member_id: 1,
                is_admin: true,
              },
            ],
          };
        else if (path.endsWith("/menus"))
          data = {
            menus: [
              {
                id: "ai",
                title: "模型配置",
                path: "/settings/ai",
                visible: true,
                origin: "system",
              },
            ],
          };
        else if (path.endsWith("/agents/providers"))
          data = {
            providers: [
              {
                id: "openai",
                name: "OpenAI",
                auth: {
                  scheme: "bearer",
                  fields: ["api_key", "base_url"],
                  defaults: { base_url: "https://provider.example.invalid/v1" },
                },
              },
            ],
          };
        else if (path.endsWith("/agents/settings/profiles"))
          data = { env: "dev", profiles: [] };
        else if (path.endsWith("/agents/settings/credentials"))
          data = { credentials: [] };
        else if (path.endsWith("/agents/settings/active"))
          data = { profile: null };
        else if (path.endsWith("/agents/models"))
          data = { models: [native], catalog_source: "online", items: [] };
        else if (path.endsWith("/skills/source-policy"))
          data = {
            allowlist: ["builtin", "plugin"],
            effective_source: "default",
          };
        else if (path.endsWith("/settings/connections/probe")) {
          expect(body.api_key).toBe("mock-key");
          data = {
            endpoint_reachable: true,
            api_key_verified: true,
            authentication: "api_key",
          };
        } else if (path.endsWith("/settings/connections")) {
          if (method === "PUT") {
            expect(body).toMatchObject({
              provider: "openai",
              api_key: "mock-key",
              auth_scheme: "bearer",
              primary: true,
              policy: { name: "Fixture gateway" },
            });
            const { api_key, ...safe } = body;
            connection = {
              ...safe,
              has_key: true,
              connection_uuid: id,
              connection_version: "a".repeat(64),
            };
            data = connection;
          } else
            data = {
              connection_defaults,
              templates,
              image_options,
              quota_targets: [],
              connections:
                connection &&
                url.searchParams.get("provider") === connection.provider
                  ? [connection]
                  : [],
            };
        } else if (
          path.endsWith("/settings/model-bindings/check") ||
          (path.endsWith("/settings/model-bindings") && method === "PUT")
        ) {
          if (body.modality === "image")
            expect(body).toMatchObject({
              modality: "image",
              provider: "openai",
              model: native,
              connection_uuid: id,
              policy: {
                protocol: generate,
                edit_protocol: multipart,
                max_images: 3,
              },
            });
          else {
            expect(body).toMatchObject({
              provider: "openai",
              model: native,
              connection_uuid: id,
              version: 0,
            });
            const selected = (
              { llm: responses, vlm: chat, audio_tts: speech } as Record<
                string,
                string
              >
            )[body.modality];
            expect(body.policy).toEqual({ protocol: selected });
            if (body.modality === "audio_tts")
              expect(body.defaults.voice).toBe("fixture-voice");
            if (body.modality === "vlm")
              expect(body.defaults.json_mode).toBe(true);
          }
          expect(body).not.toHaveProperty("api_key");
          data = {
            ...body,
            model_key: modelKey,
            version: 1,
            discovered: true,
            config_digest: "b".repeat(64),
            binding_uuid: bindingID,
            effective: body.policy,
          };
          if (method === "PUT") {
            if (body.modality === "image") binding = data;
            else otherBindings.set(body.modality, data);
          }
        } else if (
          path.endsWith("/settings/model-bindings") ||
          path.endsWith("/settings/model-bindings/refresh")
        ) {
          refreshes++;
          const usage =
            method === "POST"
              ? body.modality
              : url.searchParams.get("modality");
          const current =
            usage === "image" ? binding : otherBindings.get(usage);
          if (method === "POST") {
            discovered = true;
            expect(body).toMatchObject({
              connection_uuid: id,
              modality: "image",
            });
          }
          data = {
            catalog: {
              connection,
              updated_at: discovered ? new Date().toISOString() : "",
              models: discovered
                ? [
                    { id: native, label: native },
                    ...(current
                      ? [{ id: "second/fixture", label: "second/fixture" }]
                      : []),
                  ]
                : [],
              bindings: current ? [current] : [],
            },
            verifications:
              succeeded && usage === "image"
                ? {
                    [bindingID]: [
                      {
                        kind: "image_edit",
                        protocol: multipart,
                        status: "succeeded",
                        verified: true,
                        task_uuid: taskID,
                        upstream_status: 200,
                        latency_ms: 1100,
                        updated_at: new Date().toISOString(),
                      },
                      ...(priorFailure
                        ? [
                            {
                              kind: "text_to_image",
                              protocol: "openai.images.generations.json.v1",
                              status: "failed",
                              verified: false,
                              task_uuid: failedTrial,
                              error_code: "AI_SUBMISSION_OUTCOME_UNKNOWN",
                              latency_ms: 2000,
                              updated_at: new Date().toISOString(),
                            },
                          ]
                        : []),
                    ],
                  }
                : {},
          };
        } else if (path.endsWith("/settings/model-bindings/trials")) {
          submissions.push(body);
          data = initial;
        } else if (path.endsWith("/" + taskID + "/events")) {
          streams++;
          expect(url.search).toBe("");
          expect(request.headers()["last-event-id"]).toBe(taskID + ":1");
          const done = {
            ...initial,
            status: "succeeded",
            revision: 3,
            assets: [{ media_asset_uuid: asset }],
          };
          succeeded = true;
          return route.fulfill({
            status: 200,
            contentType: "text/event-stream",
            body: [
              initial,
              { ...initial, status: "running", revision: 2 },
              done,
            ]
              .map(
                (v) =>
                  "id: " +
                  taskID +
                  ":" +
                  v.revision +
                  "\nevent: status\ndata: " +
                  JSON.stringify(v) +
                  "\n\n",
              )
              .join(""),
          });
        } else if (path.endsWith("/" + taskID)) reads++;
        else if (method !== "GET") writes.push(path);
        return route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({ code: 200, data }),
        });
      },
    );
    await page.goto("/settings/ai?modality=image");
    const by = (id: string) => page.getByTestId(id);
    await expect(by("ai-protocol-workspace")).toBeVisible({ timeout: 90000 });
    if (narrow) {
      const backdrop = page.locator(
        '[class~="fixed"][class~="inset-0"][class~="z-40"][class~="md:hidden"]',
      );
      if (await backdrop.isVisible())
        await backdrop.click({ position: { x: 380, y: 100 } });
    }
    await by("ai-protocol-workspace").click();
    await by("connection-name").fill("Fixture gateway");
    await by("connection-url").fill("https://gateway.example.invalid/v1");
    await by("connection-key").fill("mock-key");
    await by("connection-probe").click();
    await expect(by("protocol-notice")).toContainText("验证通过");
    expect(connection).toBeUndefined();
    await by("connection-save").click();
    await expect(by("protocol-refresh")).toBeEnabled();
    await by("protocol-refresh").click();
    await expect(by("enable-generation")).toBeVisible();
    await by("enable-generation").click();
    await by("enable-edits").click();
    await by("edit-protocol").click();
    await page.getByRole("option", { name: /Multipart/ }).click();
    await by("protocol-tab-limits").click();
    await by("protocol-max_images").fill("3");
    await by("protocol-tab-abilities").click();
    await expect(by("edit-protocol")).toContainText("Multipart");
    const mapping = by("protocol-mapping");
    await mapping.locator("summary").click();
    await expect(mapping).toContainText("format → output_format");
    await expect(mapping).toContainText("image[]");
    await expect(mapping).toContainText("binary");
    await mapping.locator("summary").click();
    await by("protocol-check").click();
    await expect(by("protocol-notice")).toContainText("参数检查通过");
    expect(binding).toBeUndefined();
    await by("protocol-save").click();
    await expect(by("protocol-notice")).toContainText("已保存模型");
    await expect(by("protocol-workspace")).not.toContainText("mock-key");
    await page.screenshot({
      path: info.outputPath("protocol.png"),
      fullPage: true,
    });
    await by("protocol-tab-verification").click();
    await by("trial-kind").click();
    await page.getByRole("option", { name: "单张参考图编辑" }).click();
    await by("trial-files").setInputFiles({
      name: "fixture.png",
      mimeType: "image/png",
      buffer: Buffer.from(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aU1cAAAAASUVORK5CYII=",
        "base64",
      ),
    });
    await by("trial-prompt").fill("蓝色");
    await by("protocol-tab-abilities").click();
    await by("protocol-tab-verification").click();
    await expect(by("trial-prompt")).toHaveValue("蓝色");
    await by("trial-review").click();
    await expect(page.getByRole("dialog")).toContainText("计费");
    expect(submissions).toHaveLength(0);
    await by("trial-confirm").click();
    await expect(page.getByRole("dialog")).toBeHidden();
    await expect(by("trial-progress")).toContainText(asset);
    await expect(by("trial-status-image_edit")).toContainText("HTTP 200");
    await expect(by("trial-status-text_to_image")).toContainText("尚未验证");
    await expect(by("trial-status-multi_reference")).toContainText("尚未验证");
    expect(submissions).toHaveLength(1);
    expect(submissions[0]).toMatchObject({
      binding_uuid: bindingID,
      model_key: modelKey,
      kind: "image_edit",
      confirm_cost: true,
      inputs: [
        { type: "text", content: "蓝色" },
        {
          type: "image_url",
          url: expect.stringMatching(/^data:image\/png;base64,/),
        },
      ],
    });
    expect(streams).toBe(1);
    expect(reads).toBe(0);
    expect(refreshes).toBe(4);
    expect(writes).toEqual([]);
    expect(errors).toEqual([]);
    await page.screenshot({
      path: info.outputPath("trial.png"),
      fullPage: true,
    });
    priorFailure = true;
    await page.getByRole("button", { name: "刷新验证状态" }).click();
    await expect(by("trial-status-text_to_image")).toContainText(
      "避免重复扣费",
    );
    await expect(by("trial-status-text_to_image")).toContainText(failedTrial);
    expect(submissions).toHaveLength(1);
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth + 1,
      ),
    ).toBe(true);
    await by("protocol-tab-limits").click();
    await by("protocol-max_images").fill("2");
    await by("protocol-model").click();
    await page.getByRole("option", { name: "second/fixture" }).click();
    await expect(by("protocol-max_images")).toBeHidden();
    await by("protocol-model").click();
    await page.getByRole("option", { name: native }).click();
    await expect(by("protocol-max_images")).toHaveValue("2");
    // Wait for the select portal to release keyboard focus before editing a different form.
    await expect(page.locator('[role="listbox"]')).toHaveCount(0);
    async function choosePurpose(label: string) {
      await by("protocol-modality").click();
      await page.getByRole("option", { name: label, exact: true }).click();
      await expect(page.locator('[role="listbox"]')).toHaveCount(0);
      await expect(by("protocol-modality")).toBeEnabled();
      await expect(by("protocol-model")).toContainText(native);
    }
    for (const label of ["文本对话", "视觉理解", "语音合成"]) {
      await choosePurpose(label);
      await expect(by("protocol-tab-verification")).toHaveCount(0);
      if (label === "文本对话") {
        await by("text-protocol").click();
        await page
          .getByRole("option", { name: "Responses", exact: true })
          .click();
        await expect(by("text-protocol")).toContainText("Responses");
        await mapping.locator("summary").click();
        await expect(mapping).toContainText("max_tokens → max_output_tokens");
      } else if (label === "视觉理解") {
        await expect(by("text-protocol")).toContainText("Chat Completions");
        await by("protocol-tab-limits").click();
        await page.getByRole("checkbox", { name: "要求 JSON 输出" }).click();
      } else {
        await expect(by("text-protocol")).toContainText("Audio Speech");
        await by("speech-voice").fill("fixture-voice");
      }
      await by("protocol-check").click();
      await expect(by("protocol-notice")).toContainText("参数检查通过");
      await by("protocol-save").click();
      await expect(by("protocol-notice")).toContainText("已保存模型配置");
    }
    expect([...otherBindings.keys()]).toEqual(["llm", "vlm", "audio_tts"]);
    await choosePurpose("图像生成");
    await expect(by("edit-protocol")).toContainText("Multipart");
    await by("protocol-tab-limits").click();
    await expect(by("protocol-max_images")).toHaveValue("2");
    await by("protocol-tab-connection").click();
    await expect(by("connection-auth-scheme")).toBeHidden();
    await expect(by("connection-key")).toHaveValue("");
    await by("connection-url").click();
    await by("connection-url").fill("https://changed.example.invalid/v1");
    await expect(by("connection-url")).toHaveValue(
      "https://changed.example.invalid/v1",
    );
    await expect(by("connection-save")).toBeDisabled();
    await by("connection-key").fill("replacement");
    await expect(by("connection-save")).toBeEnabled();
    await by("protocol-provider").click();
    await page.getByRole("option", { name: "OpenAI Compatible" }).click();
    await expect(by("connection-key")).toHaveValue("");
    await expect(page.locator('[role="listbox"]')).toHaveCount(0);
    await by("connection-key").click();
    await by("connection-key").fill("draft");
    await expect(by("connection-key")).toHaveValue("draft");
    await by("connection-auth-scheme").click();
    await page.getByRole("option", { name: "无鉴权" }).click();
    await expect(by("connection-key")).toBeHidden();
    await expect(
      page.getByText("不会发送 Authorization 请求头。"),
    ).toBeVisible();
    await by("connection-auth-scheme").click();
    await page.getByRole("option", { name: /Bearer/ }).click();
    await expect(by("connection-key")).toHaveValue("");
    expect(submissions).toHaveLength(1);
    expect(errors).toEqual([]);
  });
}
