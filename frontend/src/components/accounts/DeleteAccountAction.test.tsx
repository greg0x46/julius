import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import * as api from "../../api/accounts";
import type { Account, AccountDeletion } from "../../api/contracts";
import { bankAccount } from "../../test/accountFixtures";
import { QueryTestProvider } from "../../test/QueryTestProvider";
import { FeedbackProvider } from "../ui";
import { DeleteAccountAction } from "./DeleteAccountAction";

vi.mock("../../api/accounts");

const account: Account = { ...bankAccount, name: "Cartão antigo", deletable: true };
const plan: AccountDeletion = { name: "Cartão antigo", transactions: 12, adjustments: 0, transfers: 1, payable_links: 0, reconciliations: 0, blockers: [] };

function show(shown: Account = account) {
  render(
    <MemoryRouter initialEntries={["/contas-e-cartoes/x"]}>
      <QueryTestProvider>
        <FeedbackProvider>
          <Link to="/contas-e-cartoes">Voltar</Link>
          <Routes>
            <Route path="/contas-e-cartoes/x" element={<DeleteAccountAction account={shown} />} />
            <Route path="/contas-e-cartoes" element={<p>Lista de contas</p>} />
          </Routes>
        </FeedbackProvider>
      </QueryTestProvider>
    </MemoryRouter>,
  );
}

describe("deleting an account", () => {
  beforeEach(() => vi.clearAllMocks());

  it("is not offered for an account of an automatic connection", () => {
    show({ ...account, deletable: false });
    expect(screen.queryByRole("button", { name: "Excluir conta" })).toBeNull();
  });

  it("states what goes, deletes only after confirming and leaves the page", async () => {
    vi.mocked(api.getAccountDeletion).mockResolvedValue(plan);
    vi.mocked(api.deleteAccount).mockResolvedValue(undefined);
    const user = userEvent.setup();
    show();
    await user.click(screen.getByRole("button", { name: "Excluir conta" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Cartão antigo");
    expect(dialog).toHaveTextContent("12 transações saem da lista e dos totais.");
    expect(dialog).toHaveTextContent("O saldo sai do patrimônio");
    expect(dialog).toHaveTextContent("1 transferência será desfeita.");
    expect(dialog).not.toHaveTextContent("pagamento");
    expect(api.deleteAccount).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Excluir conta" }));
    expect(await screen.findByText("Lista de contas")).toBeVisible();
    expect(api.deleteAccount).toHaveBeenCalledWith(account.id);
  });

  it("reviews the current account and its links without deleting on cancel", async () => {
    vi.mocked(api.getAccountDeletion).mockResolvedValue({
      ...plan, name: "Conta da viagem", transactions: 1, adjustments: 1,
      transfers: 0, payable_links: 2, reconciliations: 1,
    });
    const user = userEvent.setup();
    show();
    await user.click(screen.getByRole("button", { name: "Excluir conta" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Conta da viagem");
    expect(dialog).toHaveTextContent("1 transação sai");
    expect(dialog).toHaveTextContent("1 ajuste de saldo será removido");
    expect(dialog).toHaveTextContent("2 pagamentos serão desvinculados");
    expect(dialog).toHaveTextContent("1 ocorrência de recorrência será desvinculada");
    expect(dialog).not.toHaveTextContent("transferência");
    expect(dialog).toHaveTextContent("Esta ação não pode ser desfeita.");
    await user.click(within(dialog).getByRole("button", { name: "Cancelar" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(api.deleteAccount).not.toHaveBeenCalled();
  });

  it("shows where each blocking link is undone instead of asking", async () => {
    vi.mocked(api.getAccountDeletion).mockResolvedValue({
      ...plan,
      blockers: [
        { kind: "investment_link", id: "a", name: "Aporte", occurred_at: "2026-09-10T15:00:00Z" },
        { kind: "investment_account", id: "b", name: "Corretora", occurred_at: null },
        { kind: "recurring_commitment", id: "c", name: "Academia", occurred_at: null },
      ],
    });
    const user = userEvent.setup();
    show();
    await user.click(screen.getByRole("button", { name: "Excluir conta" }));
    expect(await screen.findByRole("link", { name: "Aporte" })).toHaveAttribute("href", `/transacoes?period=all&account_ids=${account.id}&description=Aporte`);
    expect(screen.getByRole("link", { name: "Corretora" })).toHaveAttribute("href", "/investimentos");
    expect(screen.getByRole("link", { name: "Academia" })).toHaveAttribute("href", "/recorrencias");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not ask on another page when this one was left while loading", async () => {
    let finish: (value: AccountDeletion) => void = () => undefined;
    vi.mocked(api.getAccountDeletion).mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    const user = userEvent.setup();
    show();
    await user.click(screen.getByRole("button", { name: "Excluir conta" }));
    await user.click(screen.getByRole("link", { name: "Voltar" }));
    expect(await screen.findByText("Lista de contas")).toBeVisible();
    await act(async () => { finish(plan); await new Promise((resolve) => setTimeout(resolve, 50)); });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps the account on screen when the deletion fails", async () => {
    vi.mocked(api.getAccountDeletion).mockResolvedValue(plan);
    vi.mocked(api.deleteAccount).mockRejectedValue(new Error("Tente novamente em instantes."));
    const user = userEvent.setup();
    show();
    await user.click(screen.getByRole("button", { name: "Excluir conta" }));
    await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Excluir conta" }));
    expect(await screen.findByText("Tente novamente em instantes.")).toBeVisible();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByText("Lista de contas")).toBeNull();
  });
});
