import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { App } from "../app/App";
import { QueryTestProvider } from "../test/QueryTestProvider";
import { Page } from "../components/layout/Page";
import { Money } from "../components/shared/Money";
import { LinePlot } from "../components/ui/LinePlot";
import { formatRatioPercent } from "./investmentPeriod";
import { formatReportMoney } from "./money";
import { useTranslation } from "../i18n/context";
import { Route, Routes } from "react-router-dom";

function Figures() {
  useTranslation();
  const value = formatReportMoney("123.45", "USD");
  return (
    <>
      <span title={value} aria-label={value}>
        {formatRatioPercent("0.25")}
      </span>
      <Money tone="result" value="123.45" />
      <LinePlot
        label="Saldo"
        dates={["2026-10-22"]}
        height={240}
        formatDate={(day) => day}
        series={[{ key: "cash", label: "Saldo", color: "#123", values: ["123.45"] }]}
        tooltip={() => <p>{value}</p>}
      />
    </>
  );
}

it("masks text, chart, inspector, percentage and accessible figures together", () => {
  const { container } = render(
    <QueryTestProvider>
      <MemoryRouter>
        <Routes>
          <Route element={<App />}>
            <Route index element={<Page title="Hoje"><Figures /></Page>} />
          </Route>
        </Routes>
      </MemoryRouter>
    </QueryTestProvider>,
  );
  expect(container.innerHTML).toContain("123,45");
  expect(screen.getByRole("img", { name: "Saldo" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Ocultar valores" }));
  expect(container.innerHTML).not.toMatch(/123,45|25,00%/);
  expect(screen.queryByRole("img", { name: "Saldo" })).toBeNull();
  expect(screen.queryByRole("combobox")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Mostrar valores" }));
  expect(container.innerHTML).toContain("123,45");
});
