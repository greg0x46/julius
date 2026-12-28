import { fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, expect, it, vi } from "vitest";
import * as categoryHook from "../../hooks/useCategoryBreakdown";
import * as todayHook from "../../hooks/useToday";
import { calendar } from "../../presentation/calendar";
import { sumDecimals } from "../../presentation/decimal";
import { togglePrivacy } from "../../presentation/privacy";
import { SpendingByCategoryCard } from "./SpendingByCategoryCard";

vi.mock("../../hooks/useCategoryBreakdown");
vi.mock("../../hooks/useToday");
let historyStart = "2025-01-01";
vi.mock("../../hooks/useTimelineDataRange", () => ({
  useTimelineDataRange: () => ({ range: { from: historyStart, to: "2026-12-31" }, isLoading: false, error: null, refetch: vi.fn() }),
}));

const march = { from: "2026-03-01", to: "2026-03-31" };

type Amounts = Record<string, string>;

function read(amounts: Amounts, data: object = {}, query: object = {}) {
  return {
    data: {
      date_from: "", date_to: "", classification: "outflow", currency_code: "BRL",
      total: sumDecimals(Object.values(amounts)),
      items: Object.entries(amounts).map(([name, amount]) => ({ category_id: name, category_name: name, category_icon: "", category_color: "", amount, source: "real" })),
      ...data,
    },
    isLoading: false, isFetching: false, error: null, refetch: vi.fn(), ...query,
  };
}

function show(current: object, previous: object) {
  vi.mocked(categoryHook.useCategoryBreakdown).mockImplementation(
    (period) => (period.from === "2026-02-01" ? previous : current) as ReturnType<typeof categoryHook.useCategoryBreakdown>,
  );
  return render(<MemoryRouter><SpendingByCategoryCard period={march} /></MemoryRouter>);
}

const rows = () => within(screen.getByRole("list", { name: "Categorias de saídas" })).getAllByRole("listitem");

beforeEach(() => {
  historyStart = "2025-01-01";
  vi.mocked(categoryHook.useCategoryBreakdown).mockReset();
  vi.mocked(todayHook.useToday).mockReturnValue(calendar("2026-04-10"));
});

it("lists every category with its change, and one that is gone last", () => {
  show(
    read({ Moradia: "100.00", Mercado: "50.00", Compras: "40.00", A: "9.00", B: "8.00", C: "7.00", D: "6.00", E: "5.00" }),
    read({ Moradia: "101.00", Mercado: "90.00", A: "3.00", Lazer: "30.00" }),
  );
  const list = rows();
  expect(list).toHaveLength(9);
  expect(list[0]).toHaveTextContent(/≈praticamente igual antes R\$\s101,00$/);
  expect(list[1]).toHaveTextContent(/↓caiu R\$\s40,00 -44% antes R\$\s90,00$/);
  expect(list[2]).toHaveTextContent(/nova$/);
  expect(list[3]).toHaveTextContent(/↑subiu R\$\s6,00 \+200%/);
  expect(list[8]).toHaveTextContent(/^LazerR\$\s0,000,0%↓caiu R\$\s30,00/);
  expect(within(list[8]).getByRole("link")).toHaveAttribute("href", expect.stringContaining("date_from=2026-02-01"));
  expect(screen.getByText("Variação em relação a 01/02/2026 – 28/02/2026")).toBeInTheDocument();
});

it("drops the change when one refetch fails, keeps the categories and retries only that read", () => {
  const current = read({ Mercado: "20.00" });
  const previous = read({ Mercado: "50.00" }, {}, { error: new Error("offline") });
  show(current, previous);
  expect(screen.getByText(/Não foi possível carregar a comparação/)).toBeInTheDocument();
  expect(rows()[0]).not.toHaveTextContent("caiu");
  fireEvent.click(screen.getByRole("button", { name: "Tentar novamente" }));
  expect(previous.refetch).toHaveBeenCalledOnce();
  expect(current.refetch).not.toHaveBeenCalled();
});

it("never subtracts across reference currencies", () => {
  show(read({ Mercado: "20.00" }, { currency_code: "USD" }), read({ Mercado: "50.00" }));
  expect(screen.getByText(/Não foi possível carregar a comparação/)).toBeInTheDocument();
});

it("names the window whose rate is missing", () => {
  const reporting = { currency_code: "BRL", status: "unavailable", eligible: 1, converted: 0, missing: 1, stale: 0, totals: null };
  show(read({ Mercado: "20.00" }), read({}, { total: null, reporting }));
  expect(screen.getByText(/01\/02\/2026 – 28\/02\/2026: Total indisponível/)).toBeInTheDocument();
  expect(screen.getByText("Faltam cotações históricas para 1 transação.")).toBeInTheDocument();
  expect(rows()).toHaveLength(1);
});

it.each([{}, { Mercado: "5.00" }])("shows a dash when the history starts inside the previous period (%o)", (previous) => {
  historyStart = "2026-02-15";
  show(read({ Mercado: "20.00" }), read(previous as Amounts));
  expect(rows()[0]).toHaveTextContent(/100,0%–Sem informação para comparar$/);
  expect(screen.getByText("Não dá para comparar com 01/02/2026 – 28/02/2026: seu histórico começa em 15/02/2026.")).toBeInTheDocument();
});

it("still lists what was spent before when the period has nothing", () => {
  show(read({}), read({ Mercado: "50.00" }));
  expect(screen.getByText("Nenhuma saída neste período.")).toBeInTheDocument();
  expect(rows()).toHaveLength(1);
  expect(rows()[0]).toHaveTextContent(/^Mercado.*↓caiu R\$\s50,00 -100%/);
});

it("does not call a category paid later in the period a drop", () => {
  vi.mocked(todayHook.useToday).mockReturnValue(calendar("2026-03-10"));
  vi.mocked(categoryHook.useCategoryBreakdown).mockImplementation((period) =>
    (period.from === "2026-02-01" ? read({ Compras: "80.00", Mercado: "50.00" })
      : period.to === "2026-03-10" ? read({ Mercado: "20.00" })
      : read({ Compras: "500.00", Lazer: "90.00", Mercado: "20.00" })) as unknown as ReturnType<typeof categoryHook.useCategoryBreakdown>);
  render(<MemoryRouter><SpendingByCategoryCard period={march} /></MemoryRouter>);
  expect(rows()[0]).toHaveTextContent(/^Compras.*–Sem informação para comparar$/);
  expect(rows()[1]).toHaveTextContent(/^Lazer.*–Sem informação para comparar$/);
  expect(rows()[2]).toHaveTextContent(/^Mercado.*↓caiu/);
});

it("reads an empty previous period inside the history as zero", () => {
  historyStart = "2026-02-01";
  show(read({ Mercado: "20.00" }), read({}));
  expect(rows()[0]).toHaveTextContent(/nova$/);
});

it("colours the arrow by whether the move helps in that direction", () => {
  const { container } = show(read({ Mercado: "20.00", Lazer: "9.00" }), read({ Mercado: "50.00", Lazer: "3.00" }));
  const tones = () => [...container.querySelectorAll(".category-breakdown-list .category-change-symbol")].map((node) => node.getAttribute("data-tone"));
  expect(tones()).toEqual(["good", "watch"]);
  fireEvent.click(screen.getByText("Entradas"));
  expect(tones()).toEqual(["watch", "good"]);
});

it("masks amounts and the direction of the change in privacy mode", () => {
  togglePrivacy();
  try {
    show(read({ Mercado: "20.00" }), read({ Mercado: "50.00" }));
    expect(rows()[0]).toHaveTextContent(/^Mercado••••••••••••$/);
  } finally {
    togglePrivacy();
  }
});

it("follows the inflow tab and cuts a period in progress at today", () => {
  vi.mocked(todayHook.useToday).mockReturnValue(calendar("2026-03-10"));
  show(read({ Mercado: "20.00" }), read({ Mercado: "50.00" }));
  expect(screen.getByText("Variação até 10/03/2026, em relação a 01/02/2026 – 10/02/2026")).toBeInTheDocument();
  fireEvent.click(screen.getByText("Entradas"));
  expect(categoryHook.useCategoryBreakdown).toHaveBeenCalledWith({ from: "2026-03-01", to: "2026-03-10" }, "inflow", true);
  expect(categoryHook.useCategoryBreakdown).toHaveBeenCalledWith({ from: "2026-02-01", to: "2026-02-10" }, "inflow", true);
});

it("compares nothing for the whole period", () => {
  vi.mocked(categoryHook.useCategoryBreakdown).mockReturnValue(read({ Mercado: "20.00" }) as unknown as ReturnType<typeof categoryHook.useCategoryBreakdown>);
  render(<MemoryRouter><SpendingByCategoryCard period={{ from: null, to: null }} /></MemoryRouter>);
  expect(screen.queryByText(/Variação/)).not.toBeInTheDocument();
});
