import { expect, test } from "./fixtures";

test.use({ synthetic: true });

test("the active goal is the one on Home and its contribution is an upcoming payment", async ({ page }, info) => {
  await page.goto("/metas");
  // The largest target: never the one Home would pick on its own.
  const headings = page.locator(".goal-card h2");
  await expect(headings.first()).toBeVisible();
  const name = await headings.last().innerText();
  const card = page.getByRole("region", { name, exact: true });

  await page.getByRole("button", { name: `Ações de ${name}` }).click();
  await page.getByText("Editar meta", { exact: true }).click();
  const form = page.getByRole("dialog", { name: "Editar meta" });
  await form.getByLabel("Dia do aporte").click();
  await page.screenshot({ path: info.outputPath("form.png") });
  await page.getByRole("option", { name: "Último dia do mês" }).click();
  await form.getByRole("button", { name: "Salvar" }).click();
  await expect(form).toBeHidden();

  await page.getByRole("button", { name: `Ações de ${name}` }).click();
  await page.getByText("Tornar ativa", { exact: true }).click();
  await expect(card.getByText("Ativa", { exact: true })).toBeVisible();
  await page.screenshot({ path: info.outputPath("metas.png"), fullPage: true });

  await page.goto("/");
  await expect(page.getByText(`Meta · ${name}`)).toBeVisible();
  await expect(page.getByText(`Aporte: ${name}`)).toBeVisible();
  await page.screenshot({ path: info.outputPath("hoje.png"), fullPage: true });
});
