import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";

import type { TransactionItem } from "../../api/contracts";
import * as transactions from "../../api/transactions";
import * as transfers from "../../api/transfers";
import { QueryTestProvider } from "../../test/QueryTestProvider";
import { transactionResult } from "../../test/transactionFixtures";
import { FeedbackProvider } from "../ui";
import { TransactionPanel } from "./TransactionPanel";

vi.mock("../../api/transactions");
vi.mock("../../api/transfers");

function show(item: Partial<TransactionItem>) {
  vi.mocked(transfers.getTransactionTransfer).mockResolvedValue(null);
  vi.mocked(transactions.getTransactionReconciliation).mockResolvedValue({ current: null, options: [] });
  const onDelete = vi.fn();
  render(
    <MemoryRouter>
      <QueryTestProvider>
        <FeedbackProvider>
          <TransactionPanel item={{ ...transactionResult.items[0], ...item }} onClose={vi.fn()} onSaveManual={vi.fn()} onDeleteManual={onDelete} />
        </FeedbackProvider>
      </QueryTestProvider>
    </MemoryRouter>,
  );
  return onDelete;
}

it("lets a file-imported transaction be deleted, not edited", async () => {
  const user = userEvent.setup();
  const onDelete = show({ origin: "synced", source_provider: "file" });
  await user.click(screen.getByRole("button", { name: "Mais ações" }));
  expect(screen.queryByRole("menuitem", { name: "Editar transação" })).toBeNull();
  await user.click(screen.getByRole("menuitem", { name: "Excluir transação" }));
  const dialog = (await screen.findByText(/não volta ao importar o mesmo arquivo/)).closest("dialog, [role=dialog]") as HTMLElement;
  expect(onDelete).not.toHaveBeenCalled();
  await user.click(within(dialog).getByRole("button", { name: "Excluir" }));
  expect(onDelete).toHaveBeenCalledWith(transactionResult.items[0].id);
});

it.each(["pluggy", "flash"] as const)("offers no deletion for a %s transaction", (provider) => {
  show({ origin: "synced", source_provider: provider });
  expect(screen.queryByRole("button", { name: "Mais ações" })).toBeNull();
});
