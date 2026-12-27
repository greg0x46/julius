import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import * as scenariosApi from "../api/scenarios";
import type { Scenario } from "../api/contracts";
import { I18nContext } from "../i18n/context";
import { QueryTestProvider } from "../test/QueryTestProvider";
import { StandaloneScenarioList } from "./scenarios/StandaloneScenarioCard";
import * as compactScreen from "./shared/useCompactScreen";

vi.mock("../api/scenarios");
afterEach(() => vi.clearAllMocks());

describe("StandaloneScenarioList: adding a hypothetical transaction", () => {
  const scenario: Scenario = {
    id: "9b0f0c1e-7f8e-4a43-8f55-3d3f3f3f3f01",
    kind: "standalone",
    name: "Viagem",
    payable_id: null,
    is_active: true,
    is_accounting_source: false,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };

  it("keeps what was typed and says why when the write fails", async () => {
    vi.spyOn(compactScreen, "useCompactScreen").mockReturnValue(false);
    vi.mocked(scenariosApi.getScenario).mockResolvedValue({ ...scenario, transactions: [] } as never);
    vi.mocked(scenariosApi.listScenarioPlannedTransactions).mockResolvedValue([]);
    const onAdd = vi.fn().mockRejectedValue(new Error("Servidor indisponível."));
    const user = userEvent.setup();
    render(
      <QueryTestProvider>
        <StandaloneScenarioList
          scenarios={[scenario]}
          isLoading={false}
          onDeleteScenario={async () => null}
          onAddTransaction={onAdd}
          onDeleteTransaction={async () => undefined}
          onToggleScenario={async () => null}
          onActionError={() => undefined}
        />
      </QueryTestProvider>,
    );

    // A tap on the row expands it.
    await user.click(screen.getByText("Viagem"));
    const form = within(await screen.findByRole("form", { name: "Nova transação hipotética" }));
    await user.click(form.getByLabelText("Descrição"));
    await user.paste("Hotel");
    await user.type(form.getByLabelText("Valor"), "100");
    await user.click(form.getByRole("button", { name: "Adicionar transação" }));

    expect(await form.findByText("Servidor indisponível.")).toBeVisible();
    expect(form.getByLabelText("Descrição")).toHaveValue("Hotel");
    expect(onAdd).toHaveBeenCalledTimes(1);
  });

  it("writes planned dates in the interface language", async () => {
    vi.spyOn(compactScreen, "useCompactScreen").mockReturnValue(false);
    const transactions = [{ id: "hotel", scenario_id: scenario.id, description: "Hotel", amount: "-100.00", projected_at: "2026-04-03", category: null, status: "projetada", realizations: [] }];
    vi.mocked(scenariosApi.getScenario).mockResolvedValue({ ...scenario, transactions } as never);
    vi.mocked(scenariosApi.listScenarioPlannedTransactions).mockResolvedValue(transactions as never);
    render(
      <I18nContext.Provider value={{ language: "en", setLanguage: () => undefined }}>
        <QueryTestProvider>
          <StandaloneScenarioList
            scenarios={[scenario]}
            isLoading={false}
            onDeleteScenario={async () => null}
            onAddTransaction={async () => undefined}
            onDeleteTransaction={async () => undefined}
            onToggleScenario={async () => null}
            onActionError={() => undefined}
          />
        </QueryTestProvider>
      </I18nContext.Provider>,
    );
    await userEvent.click(screen.getByText("Viagem"));
    expect(await screen.findByText("04/03/2026")).toBeInTheDocument();
  });
});
