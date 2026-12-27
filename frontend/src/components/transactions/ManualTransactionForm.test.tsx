import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";

import type { Category } from "../../api/contracts";
import { calendar } from "../../presentation/calendar";
import { ManualTransactionFields } from "./ManualTransactionForm";

vi.mock("../../hooks/useAccounts", () => ({ useAccounts: () => ({ accounts: [], isLoading: false }) }));

it("names the transaction's category after it was deactivated", () => {
  const category: Category = {
    id: "old-category", name: "Categoria antiga", kind: "expense", is_active: false,
    icon: "tag", color: "#123456", created_at: "", updated_at: "",
  };
  render(
    <ManualTransactionFields
      draft={{ accountId: "", description: "Compra", direction: "outflow", amount: "10.00", date: calendar("2026-10-10"), categoryId: category.id }}
      onChange={vi.fn()}
      categories={[category]}
      isEditing
    />,
  );
  expect(screen.getByText("Despesa: Categoria antiga")).toBeInTheDocument();
});
