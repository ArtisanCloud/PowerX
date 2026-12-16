import { expect, test, type Page } from "@playwright/test";

async function checkTerminal(page: Page, mode: "light" | "dark") {
  const panel = page.getByTestId("home-terminal");
  await expect(page.locator("html")).toHaveAttribute("data-theme", mode);
  await expect(panel).toBeVisible();
  const brand = panel.getByRole("img", { name: "PowerX" });
  if (mode === "dark") {
    await expect(brand).toHaveCSS("filter", /invert\(1\)/);
  } else {
    await expect(brand).not.toHaveCSS("filter", /invert\(1\)/);
  }

  // Wait for the transition to reach the theme palette, including on a live OS change.
  const surface = mode === "light" ? "rgb(255, 255, 255)" : "rgb(18, 24, 38)";
  const card = mode === "light" ? surface : "rgb(31, 41, 55)";
  await expect(panel).toHaveCSS("background-color", surface);
  const badges = panel.getByText(/THINKING|PROCESSING|AGENT_READY|LEARNING/);
  await expect(badges).toHaveCount(4);
  for (const badge of await badges.all()) {
    await expect(badge).toHaveCSS("background-color", card);
  }
  // Read all edges in one frame, even if the panel is still sliding into view.
  const { bounds, boxes } = await badges.evaluateAll((nodes) => {
    const edges = (node: Element) => {
      const { left, right } = node.getBoundingClientRect();
      return { left, right };
    };
    return {
      bounds: edges(nodes[0].closest('[data-testid="home-terminal"]')!),
      boxes: nodes.map(edges),
    };
  });
  expect(boxes).toHaveLength(4);
  for (const box of boxes) {
    expect(box.left).toBeGreaterThanOrEqual(bounds.left);
    expect(box.right).toBeLessThanOrEqual(bounds.right);
  }
  for (const i of [0, 2]) {
    expect(boxes[i].right).toBeLessThanOrEqual(boxes[i + 1].left);
  }
}

test.beforeEach(async ({ page }) => {
  await page.route("**/api/**", route => route.fulfill({
    json: { code: 200, data: { configured: true, install_status: "installed" } },
  }));
});

test("saved light mode overrides dark OS on the root page", async ({ page }) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.addInitScript(() => localStorage.setItem("powerx-color-mode", "light"));
  await page.goto("/");
  await checkTerminal(page, "light");
  await page.getByRole("button", { name: /开始使用/ }).click();
  await expect(page).toHaveURL(/\/users\/login\?redirect=\/home/);
});

test("narrow home follows system changes without a reload", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 740 });
  await page.addInitScript(() => localStorage.setItem("powerx-color-mode", "system"));
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/home");
  await checkTerminal(page, "light");
  await page.emulateMedia({ colorScheme: "dark" });
  await checkTerminal(page, "dark");
  await page.emulateMedia({ colorScheme: "light" });
  await checkTerminal(page, "light");
});

for (const width of [390, 1440]) {
  test(`footer theme selection persists after reload at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: "dark" });
    await page.goto("/home");
    const switcher = page.getByRole("contentinfo").getByRole("button", { name: "切换主题" });
    await switcher.click();
    await page.getByRole("menuitemcheckbox", { name: "浅色" }).click();
    await checkTerminal(page, "light");
    await page.reload();
    await checkTerminal(page, "light");
    await expect(switcher).toHaveText("浅色");
    await switcher.click();
    await page.getByRole("menuitemcheckbox", { name: "深色" }).click();
    await checkTerminal(page, "dark");
  });
}
