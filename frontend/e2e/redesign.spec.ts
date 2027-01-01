import { expect, test } from "./fixtures";

test.use({ synthetic: true });

for (const width of [1440, 390]) {
  for (const theme of ["light", "dark"] as const) {
    test(`financial screens at ${width} in ${theme}`, async ({ page }, info) => {
      test.setTimeout(120_000);
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: "reduce" });
      const errors: string[] = [];
      page.on("pageerror", (error) => errors.push(error.message));
      for (const path of [
        "",
        "analise",
        "transacoes",
        "investimentos",
        "investimentos/desempenho",
        "investimentos/alocacao",
      ]) {
        await page.goto("/" + path);
        await expect(page.locator("h1")).toBeVisible();
        await page.waitForLoadState("networkidle");
        await expect(page.locator(".money").first()).toBeVisible();
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
        const panels = page.locator("main .section, main .list-toolbar");
        for (const panel of await panels.all()) {
          const box = await panel.boundingBox();
          if (box) {
            expect(box.x).toBeGreaterThanOrEqual(-1);
            expect(box.x + box.width).toBeLessThanOrEqual(width + 1);
          }
        }
        if (path === "analise") {
          // A complete month: the current one has no spending yet on its first days.
          await page.getByRole("button", { name: "Mês anterior" }).click();
          await expect(page.locator(".category-breakdown-list .category-change").first()).toBeVisible();
          await expect(page.locator(".category-breakdown")).toBeInViewport();
        }
        await page.screenshot({
          path: info.outputPath((path || "hoje").replace("/", "-") + ".png"),
          fullPage: true,
        });
        if (path === "investimentos/desempenho") {
          await page.getByRole("button", { name: /^Sobre este gráfico/ }).click();
          const notes = page.locator(".investment-hint-content");
          await expect(notes).toBeVisible();
          await expect(notes).toHaveCSS("white-space", "normal");
          await page.keyboard.press("Escape");
          await expect(notes).not.toBeVisible();
        }
        if (path === "investimentos") {
          await page.getByRole("button", { name: "Adicionar", exact: true }).click();
          const dialog = page.getByRole("dialog", { name: "Adicionar" });
          await expect(dialog.getByRole("button", { name: /^Nova posição/ })).toBeVisible();
          await page.screenshot({ path: info.outputPath("adicionar.png") });
          await page.keyboard.press("Escape");
          await expect(dialog).not.toBeVisible();
        }
        const tools = page.locator(
          width >= 768 ? ".page-header .display-controls" : ".app-header .display-controls",
        );
        await expect(tools).toBeVisible();
        if (!path) {
          const themeToggle = tools.getByRole("switch", { name: "Tema escuro" });
          await themeToggle.focus();
          await page.keyboard.press("Space");
          await expect(page.locator("html")).toHaveAttribute("data-theme", theme === "light" ? "dark" : "light");
          await themeToggle.click();
          await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
          const preview = page.getByRole("button", { name: "Simular gasto" });
          await preview.click();
          await page.locator(".expense-preview input").fill("15,20");
          await expect(page.locator(".expense-preview output .money")).toHaveCount(3);
          await page.keyboard.press("Escape");
          await expect(preview).toBeFocused();
        }
        const toggle = page.getByRole("button", { name: "Ocultar valores" });
        await toggle.focus();
        await page.keyboard.press("Enter");
        await expect(page.locator("main")).not.toContainText(/R\$\s*[\d.]+,\d\d/);
        await expect(page.locator("main [aria-label*='R$'], main [title*='R$']")).toHaveCount(0);
        await page.getByRole("button", { name: "Mostrar valores" }).click();
      }
      await page.getByRole("link", { name: "Desempenho", exact: true }).click();
      await page.goBack();
      await expect(page).toHaveURL(/investimentos\/alocacao/);
      await page.goForward();
      await expect(page).toHaveURL(/investimentos\/desempenho/);
      expect(errors).toEqual([]);
    });
  }
}
