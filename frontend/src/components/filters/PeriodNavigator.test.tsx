import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { expect, it } from "vitest";
import { PeriodNavigator, type DateRangePreset } from "./PeriodNavigator";

const presets: DateRangePreset[] = [
  { value: "this-month", label: "Este mês", range: () => ["2026-12-01", "2026-12-31"] },
  { value: "all", label: "Todo o período", range: () => [null, null] },
];

function Example() {
  const [range, setRange] = useState(presets[0].range);
  return <PeriodNavigator value={range} presets={presets} onChange={(from, to) => setRange([from, to])} />;
}

const button = (name: string) => screen.getByRole("button", { name });

it("exposes the active shortcut and restores focus after choosing or resetting a period", () => {
  render(<Example />);
  const heading = button("Selecionar período");
  expect(heading).toHaveAccessibleDescription("dezembro de 2026");
  fireEvent.click(heading);
  expect(button("Este mês")).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(button("Todo o período"));
  expect(heading).toHaveFocus();
  expect(heading).toHaveAccessibleDescription("Todo o período");
  expect(button("Período anterior")).toBeDisabled();
  expect(button("Próximo período")).toBeDisabled();
  fireEvent.click(button("Mês atual"));
  expect(heading).toHaveFocus();
  fireEvent.click(button("Mês anterior"));
  expect(heading).toHaveAccessibleDescription("novembro de 2026");
});

it("keeps the picker open for invalid dates and announces the full custom range", () => {
  render(<Example />);
  const heading = button("Selecionar período");
  fireEvent.click(heading);
  fireEvent.change(screen.getByLabelText("Data final"), { target: { value: "2026-11-20" } });
  fireEvent.click(button("Confirmar período"));
  expect(screen.getByRole("alert")).toBeVisible();
  fireEvent.change(screen.getByLabelText("Data inicial"), { target: { value: "2026-10-12" } });
  fireEvent.keyDown(screen.getByLabelText("Data final"), { key: "Enter" });
  expect(heading).toHaveAccessibleDescription("12/10/2026 – 20/11/2026");
  expect(heading).toHaveFocus();
});
