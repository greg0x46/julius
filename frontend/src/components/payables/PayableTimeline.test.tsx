import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { QueryTestProvider } from "../../test/QueryTestProvider";
import { PayableTimeline } from "./PayableTimeline";

const generateInstallments = vi.hoisted(() => vi.fn());
const allocateRealization = vi.hoisted(() => vi.fn());
const planError = vi.hoisted((): { current: Error | null } => ({ current: null }));
const planTransactions = vi.hoisted((): unknown[] => []);

vi.mock("../../hooks/usePayablePlan", () => ({
  usePayablePlan: () => ({
    plan: planError.current ? null : { id: "plan", transactions: planTransactions, accumulated_deviation: "0.00" },
    isLoading: false,
    error: planError.current,
    isCreating: false,
    isGenerating: false,
    generateInstallments,
    allocateRealization,
  }),
}));

describe("PayableTimeline plan generation", () => {
  it("never sends a fractional installment count", async () => {
    generateInstallments.mockResolvedValue(undefined);
    render(
      <MemoryRouter>
        <PayableTimeline
          payableId="44444444-4444-4444-8444-444444444444"
          kind="debt"
          links={[]}
          search=""
          onSearchChange={vi.fn()}
          candidates={[]}
          isSearching={false}
          isLinking={false}
          onLinkTransaction={vi.fn()}
          onUnlinkTransaction={vi.fn()}
        />
      </MemoryRouter>,
    );
    const input = screen.getByRole("spinbutton", { name: "Número de parcelas" });
    fireEvent.change(input, { target: { value: "6.5" } });
    fireEvent.blur(input);
    await userEvent.click(screen.getByRole("button", { name: "Gerar parcelas" }));
    await waitFor(() => expect(generateInstallments).toHaveBeenCalledOnce());
    expect(Number.isInteger(generateInstallments.mock.calls[0]![0].months)).toBe(true);
  });

  it("says why nothing was generated when the installment count is empty", async () => {
    generateInstallments.mockClear();
    render(
      <MemoryRouter>
        <PayableTimeline
          payableId="44444444-4444-4444-8444-444444444444"
          kind="debt"
          links={[]}
          search=""
          onSearchChange={vi.fn()}
          candidates={[]}
          isSearching={false}
          isLinking={false}
          onLinkTransaction={vi.fn()}
          onUnlinkTransaction={vi.fn()}
        />
      </MemoryRouter>,
    );
    const input = screen.getByRole("spinbutton", { name: "Número de parcelas" });
    await userEvent.clear(input);
    await userEvent.click(screen.getByRole("button", { name: "Gerar parcelas" }));
    expect(await screen.findByText("Informe o número de parcelas.")).toBeInTheDocument();
    expect(generateInstallments).not.toHaveBeenCalled();
  });
});

it("translates plan controls and validation when the language changes", async () => {
  const { I18nProvider } = await import("../../i18n/I18nProvider");
  const { useTranslation } = await import("../../i18n/context");
  function LanguageSwitch() {
    const { setLanguage } = useTranslation();
    return <button onClick={() => setLanguage("en")}>English</button>;
  }
  localStorage.removeItem("julius.language");
  render(<I18nProvider><MemoryRouter><LanguageSwitch /><PayableTimeline payableId="44444444-4444-4444-8444-444444444444" kind="debt" links={[]} search="" onSearchChange={vi.fn()} candidates={[]} isSearching={false} isLinking={false} onLinkTransaction={vi.fn()} onUnlinkTransaction={vi.fn()} /></MemoryRouter></I18nProvider>);
  await userEvent.click(screen.getByRole("button", { name: "English" }));
  expect(screen.getByRole("region", { name: "Timeline" })).toBeVisible();
  const input = screen.getByRole("spinbutton", { name: "Number of installments" });
  await userEvent.clear(input);
  await userEvent.click(screen.getByRole("button", { name: "Generate installments" }));
  expect(screen.getByText("Enter the number of installments.")).toBeVisible();
  localStorage.removeItem("julius.language");
});

it("retries only the allocation when the transaction was already linked", async () => {
  planTransactions.push({
    id: "installment", scenario_id: "plan", description: "Parcela 1/2", amount: "50.00", projected_at: "2026-10-10",
    category: null, status: "projetada", realizations: [],
  });
  onTestFinished(() => void planTransactions.splice(0));
  allocateRealization.mockRejectedValueOnce(new Error("offline")).mockResolvedValue(undefined);
  const onLinkTransaction = vi.fn().mockResolvedValue({
    id: "link", transaction_id: "transaction", linked_amount: "50.00", linked_at: "2026-10-10T12:00:00Z",
  });
  render(
    <MemoryRouter>
      <PayableTimeline
        payableId="44444444-4444-4444-8444-444444444444"
        kind="debt"
        links={[]}
        search=""
        onSearchChange={vi.fn()}
        candidates={[{ id: "transaction", occurred_at: "2026-10-10T12:00:00Z", description: "PIX", account_name: "Conta", effective_money: { value: "-50.00", currency_code: "BRL" } }]}
        isSearching={false}
        isLinking={false}
        onLinkTransaction={onLinkTransaction}
        onUnlinkTransaction={vi.fn()}
      />
    </MemoryRouter>,
  );
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Adicionar pagamento" }));
  const pickers = within(screen.getByRole("dialog")).getAllByRole("combobox");
  await user.click(pickers[0]!);
  await user.click(await screen.findByRole("option", { name: /PIX/ }));
  await user.click(pickers[1]!);
  await user.click(await screen.findByRole("option", { name: /Parcela/ }));
  await user.click(screen.getByRole("button", { name: "Vincular" }));
  await waitFor(() => expect(allocateRealization).toHaveBeenCalledTimes(1));
  await user.click(await screen.findByRole("button", { name: "Vincular" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(allocateRealization).toHaveBeenCalledTimes(2);
  expect(onLinkTransaction).toHaveBeenCalledTimes(1);
});

it("reports a plan that failed to load instead of offering to create another", () => {
  planError.current = new Error("Falha sintética");
  onTestFinished(() => void (planError.current = null));
  render(
    <QueryTestProvider>
      <PayableTimeline
        payableId="44444444-4444-4444-8444-444444444444"
        kind="debt"
        links={[]}
        search=""
        onSearchChange={vi.fn()}
        candidates={[]}
        isSearching={false}
        isLinking={false}
        onLinkTransaction={vi.fn()}
        onUnlinkTransaction={vi.fn()}
      />
    </QueryTestProvider>,
  );
  expect(screen.getByText("Falha sintética")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Tentar novamente" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Criar plano de pagamento" })).not.toBeInTheDocument();
  expect(screen.queryByText("Esta dívida ainda não tem um plano de pagamento.")).not.toBeInTheDocument();
});
