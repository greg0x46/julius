import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as homePeriodBounds from "../../hooks/useHomePeriodBounds";
import * as timelineHook from "../../hooks/useTimeline";
import { ApiError } from "../../api/problems";
import { PeriodBalanceCard } from "./PeriodBalanceCard";

vi.mock("../../hooks/useHomePeriodBounds");
vi.mock("../../hooks/useTimeline");

const period = { from: "2026-10-01", to: "2026-10-31" };

type Flow = { income: string; expense: string; result: string };
const nothing: Flow = { income: "0", expense: "0", result: "0" };

function mockTotals(realized: Flow, currencyCode = "BRL", projected: Flow = nothing) {
  vi.mocked(homePeriodBounds.useHomePeriodBounds).mockReturnValue({
    bounds: period,
    wholePeriod: false,
    isLoading: false,
    error: null,
    refetch: vi.fn(),
  } as unknown as ReturnType<typeof homePeriodBounds.useHomePeriodBounds>);
  vi.mocked(timelineHook.useTimeline).mockReturnValue({
    valuation: { currency_code: currencyCode },
 currencyCode,
 base: null,
    // The window total is deliberately different: it must never be shown.
    periodTotals: { income: "9", expense: "9", result: "9", realized, projected },
    simulation: null,
    scenarioImpacts: [],
    isLoading: false,
    error: null,
    refetch: vi.fn(),
  } as unknown as ReturnType<typeof timelineHook.useTimeline>);
}

function renderCard() {
  return render(
    <MemoryRouter>
      <PeriodBalanceCard period={period} />
    </MemoryRouter>,
  );
}

describe("PeriodBalanceCard", () => {
  beforeEach(() => vi.clearAllMocks());

  it("leads with the realized result and adds nothing when nothing is planned", () => {
    mockTotals({ income: "14160.00", expense: "16961.07", result: "-2801.07" });
    renderCard();

    expect(screen.getByText("Resultado do período")).toBeVisible();
    expect(screen.getByText("-R$ 2.801,07")).toBeVisible();
    expect(screen.queryByText(/Ainda previsto/)).toBeNull();
  });

  it("keeps planned amounts apart from the realized figures", () => {
    mockTotals({ income: "300.00", expense: "100.00", result: "200.00" }, "BRL", { income: "50.00", expense: "0", result: "50.00" });
    renderCard();

    expect(screen.getByText("+R$ 200,00")).toBeVisible();
    expect(screen.getByRole("link", { name: /Entradas: R\$\s300,00/ })).toBeVisible();
    const note = screen.getByText(/Ainda previsto/);
    expect(note).toHaveTextContent("Ainda previsto: Entradas +R$ 50,00");
    expect(note).not.toHaveTextContent("Saídas");
  });

  it("says when the active goal's contribution is left out of the planned amounts", () => {
    mockTotals(nothing);
    const current = timelineHook.useTimeline({ referenceDate: "2026-10-01", from: "2026-10-01", to: "2026-10-31" });
    vi.mocked(timelineHook.useTimeline).mockReturnValue({
      ...current,
      base: { goal_contribution_unavailable: true },
    } as unknown as ReturnType<typeof timelineHook.useTimeline>);
    renderCard();

    expect(screen.getByText(/O aporte da meta ativa ficou fora/)).toBeVisible();
  });

  it("does not call a period with only planned amounts empty", () => {
    mockTotals(nothing, "BRL", { income: "50.00", expense: "20.00", result: "30.00" });
    renderCard();

    expect(screen.queryByText("Nenhuma movimentação no período")).toBeNull();
    expect(screen.getByText(/Ainda previsto/)).toHaveTextContent("Entradas +R$ 50,00 · Saídas -R$ 20,00");
  });

  it("keeps entradas and saídas as links to the matching transactions", () => {
    mockTotals({ income: "14160.00", expense: "16961.07", result: "-2801.07" });
    renderCard();

    const inflow = screen.getByRole("link", { name: /Entradas: R\$\s14\.160,00/ });
    const outflow = screen.getByRole("link", { name: /Saídas: R\$\s16\.961,07/ });
    expect(inflow).toHaveAttribute("href", expect.stringContaining("classification=inflow"));
    expect(outflow).toHaveAttribute("href", expect.stringContaining("classification=outflow"));
    expect(inflow).toHaveTextContent("+R$ 14.160,00");
    // An ordinary outflow carries its minus but is not painted as an error.
    expect(outflow).toHaveTextContent("-R$ 16.961,07");
  });

  it("does not sign a period with no movement", () => {
    mockTotals({ income: "0.00", expense: "0.00", result: "0.00" });
    renderCard();

    expect(screen.getByText("Nenhuma movimentação no período")).toBeVisible();
    expect(screen.queryByText("+R$ 0,00")).toBeNull();
    expect(screen.queryByText("-R$ 0,00")).toBeNull();
  });
  it("labels converted totals and accessible links in the response currency", () => {
    mockTotals({ income: "200", expense: "100", result: "100" }, "USD");
    renderCard();
    expect(screen.getByRole("link", { name: /Entradas: USD\s200,00/ })).toHaveTextContent("+USD 200,00");
    expect(screen.getByText("+USD 100,00")).toBeVisible();
    expect(screen.queryByText(/R\$/)).toBeNull();
  });

});

it("states missing historical rates without showing a zero period total", () => {
  mockTotals({ income: "0.00", expense: "0.00", result: "0.00" });
  vi.mocked(timelineHook.useTimeline).mockReturnValue({ valuation: {}, currencyCode: "BRL", base: null, periodTotals: null, simulation: null, scenarioImpacts: [], isLoading: false, refetch: vi.fn(), error: new ApiError("response", "Faltam cotações históricas para o relatório.", { type: "/problems/reporting-fx-unavailable", title: "Total indisponível", status: 503 }) });
  renderCard();
  expect(screen.getByText("Faltam cotações históricas para o relatório.")).toBeVisible();
  expect(screen.queryByText("R$ 0,00")).not.toBeInTheDocument();
});
