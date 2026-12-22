import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import * as settingsApi from "../api/connectionSettings";
import type { DataSource, SyncRun } from "../api/contracts";
import * as dataSourcesApi from "../api/dataSources";
import { ApiError } from "../api/problems";
import { QueryTestProvider } from "../test/QueryTestProvider";
import { FLASH_SNIPPET } from "./connections/flashBookmarklet";
import { DataSourceConnections } from "./DataSourceConnections";
import * as compactScreen from "./shared/useCompactScreen";

vi.mock("../api/dataSources");
vi.mock("../api/connectionSettings");

const idleSync = { state: { kind: "idle" as const }, submit: vi.fn(), reset: vi.fn() };

const source = (overrides: Partial<DataSource>): DataSource => ({
  id: "00000000-0000-4000-8000-000000000001",
  provider: "pluggy",
  external_item_id: "item-1",
  display_name: "Banco Sintético",
  label: null,
  name: "Banco Sintético",
  is_active: true,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
  ...overrides,
});
const flashSource = source({
  id: "00000000-0000-4000-8000-000000000002",
  provider: "flash",
  external_item_id: "flash",
  display_name: null,
  name: "flash",
});

beforeEach(() => {
  vi.spyOn(compactScreen, "useCompactScreen").mockReturnValue(false);
  vi.mocked(settingsApi.getPluggyConfigured).mockResolvedValue(true);
  vi.mocked(settingsApi.listFlashAccounts).mockResolvedValue([]);
});
afterEach(() => vi.clearAllMocks());

function setup(sources: DataSource[], { hash = "", runs = [] as SyncRun[] } = {}) {
  vi.mocked(dataSourcesApi.listDataSources).mockResolvedValue(sources);
  render(
    <MemoryRouter initialEntries={[`/configuracoes/conexoes${hash}`]}>
      <QueryTestProvider>
        <DataSourceConnections sync={idleSync} runs={runs} />
      </QueryTestProvider>
    </MemoryRouter>,
  );
  return userEvent.setup();
}

async function openNew(user: ReturnType<typeof userEvent.setup>, provider: RegExp) {
  await user.click(await screen.findByRole("button", { name: "Adicionar conexão" }));
  const sheet = within(await screen.findByRole("dialog"));
  await user.click(sheet.getByRole("radio", { name: provider }));
  return sheet;
}

describe("new connection", () => {
  it("opens blank every time and drops the previous error", async () => {
    vi.mocked(dataSourcesApi.createDataSource).mockRejectedValue(new ApiError("transport", "offline"));
    const user = setup([]);
    const sheet = await openNew(user, /Pluggy/);
    await user.type(sheet.getByLabelText("Item ID"), "item-123");
    expect(sheet.queryByLabelText("Client ID")).toBeNull();
    await user.click(sheet.getByRole("button", { name: "Adicionar" }));
    expect(await screen.findByText("Não foi possível adicionar a conexão.")).toBeVisible();

    await user.click(sheet.getByRole("button", { name: "Cancelar" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const again = await openNew(user, /Pluggy/);
    expect(again.getByLabelText("Item ID")).toHaveValue("");
    expect(screen.queryByText("Não foi possível adicionar a conexão.")).toBeNull();
  });

  it("does not add a Pluggy connection while the credentials cannot be checked", async () => {
    vi.mocked(settingsApi.getPluggyConfigured).mockRejectedValue(new ApiError("transport", "offline"));
    const sheet = await openNew(setup([]), /Pluggy/);
    expect(await sheet.findByText(/Não foi possível verificar as credenciais da Pluggy/)).toBeVisible();
    expect(sheet.getByRole("button", { name: "Adicionar" })).toBeDisabled();
  });

  it("asks for the Pluggy credentials when none are saved", async () => {
    vi.mocked(settingsApi.getPluggyConfigured).mockResolvedValue(false);
    vi.mocked(dataSourcesApi.createDataSource).mockResolvedValue(source({}));
    const user = setup([]);
    const sheet = await openNew(user, /Pluggy/);
    await user.type(await sheet.findByLabelText("Client ID"), "synthetic-id");
    await user.type(sheet.getByLabelText("Item ID"), "item-1");
    await user.click(sheet.getByRole("button", { name: "Adicionar" }));
    expect(await screen.findByText("Informe o Client ID e o Client secret.")).toBeVisible();
    expect(settingsApi.savePluggyCredentials).not.toHaveBeenCalled();

    await user.type(sheet.getByLabelText("Client secret"), "synthetic-secret");
    await user.click(sheet.getByRole("button", { name: "Adicionar" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(settingsApi.savePluggyCredentials).toHaveBeenCalledWith("synthetic-id", "synthetic-secret");
    expect(dataSourcesApi.createDataSource).toHaveBeenCalledWith({ external_item_id: "item-1", label: null });
  });

  it("adds Flash with a pasted session and shows the server's reason on failure", async () => {
    vi.mocked(settingsApi.saveFlashSession).mockRejectedValueOnce(new Error("Cole a sessão copiada do site da Flash."));
    const user = setup([]);
    const sheet = await openNew(user, /Flash/);
    await user.click(sheet.getByRole("button", { name: "Adicionar" }));
    expect(await screen.findByText("Conecte sua conta da Flash antes de salvar.")).toBeVisible();

    await user.click(sheet.getByText("Conectar sem o favorito"));
    await user.type(sheet.getByLabelText("Sessão copiada"), "synthetic-session");
    await user.type(sheet.getByLabelText("Importar a partir de (opcional)"), "2026-12-01");
    await user.click(sheet.getByRole("button", { name: "Adicionar" }));
    expect(await screen.findByText("Cole a sessão copiada do site da Flash.")).toBeVisible();
    await user.click(sheet.getByRole("button", { name: "Adicionar" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(settingsApi.saveFlashSession).toHaveBeenLastCalledWith({
      session: "synthetic-session",
      start_date: "2026-12-01",
      label: undefined,
    });
  });

  it("does not offer a second Flash connection", async () => {
    const user = setup([flashSource]);
    await user.click(await screen.findByRole("button", { name: "Adicionar conexão" }));
    expect(await screen.findByRole("radio", { name: /Flash/ })).toBeDisabled();
  });
});

it("copies the token and device key of the last person who signed in", () => {
  const copy = vi.fn();
  vi.stubGlobal("copy", copy);
  const client = "CognitoIdentityServiceProvider.app";
  for (const [key, value] of Object.entries({
    "ana.deviceKey": "device-ana",
    "ana.refreshToken": "token-ana",
    "bia.refreshToken": "token-bia",
    LastAuthUser: "bia",
  })) {
    localStorage.setItem(`${client}.${key}`, value);
  }
  const run = () => {
    (0, eval)(FLASH_SNIPPET);
    return JSON.parse(copy.mock.lastCall?.[0] as string) as object;
  };
  expect(run()).toEqual({ refresh_token: "token-bia" });
  localStorage.setItem(`${client}.LastAuthUser`, "ana");
  expect(run()).toEqual({ refresh_token: "token-ana", device_key: "device-ana" });
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe("editing a connection", () => {
  it("says when the benefits cannot be loaded and when the start date was lost", async () => {
    vi.mocked(settingsApi.listFlashAccounts).mockRejectedValue(new ApiError("transport", "offline"));
    vi.mocked(settingsApi.saveFlashSession).mockResolvedValueOnce(true);
    const user = setup([flashSource]);
    await user.click(await screen.findByRole("button", { name: "Editar Flash" }));
    const sheet = within(await screen.findByRole("dialog"));
    expect(await sheet.findByText(/Não foi possível carregar os benefícios/)).toBeVisible();
    await user.click(sheet.getByText("Renovar sessão da Flash"));
    await user.click(sheet.getByText("Conectar sem o favorito"));
    await user.type(sheet.getByLabelText("Sessão copiada"), "synthetic-session");
    await user.click(sheet.getByRole("button", { name: "Salvar" }));
    expect(await sheet.findByText(/a data inicial se perdeu/)).toBeVisible();
  });

  it("changes only the Pluggy credentials, leaving the nickname alone", async () => {
    const user = setup([source({})]);
    await user.click(await screen.findByRole("button", { name: "Editar Banco Sintético" }));
    const sheet = within(await screen.findByRole("dialog"));
    await user.click(sheet.getByText("Trocar credenciais da Pluggy"));
    await user.type(sheet.getByLabelText("Client ID"), "synthetic-id");
    await user.type(sheet.getByLabelText("Client secret"), "synthetic-secret");
    await user.click(sheet.getByRole("button", { name: "Salvar" }));
    await waitFor(() => expect(settingsApi.savePluggyCredentials).toHaveBeenCalledOnce());
    expect(dataSourcesApi.updateDataSource).not.toHaveBeenCalled();
  });

  it("names the Flash benefits and imports one that was left out", async () => {
    const benefit = { company: "Empresa Exemplo", last_movement: "2026-12-10T15:00:00Z" };
    vi.mocked(settingsApi.listFlashAccounts).mockResolvedValue([
      { ...benefit, id: "e:1", name: "Benefício 1", balance: "10.00", selected: true, imported: true },
      { ...benefit, id: "e:2", name: "Benefício 2", balance: null, selected: false, imported: false },
    ]);
    const user = setup([flashSource]);
    await user.click(await screen.findByRole("button", { name: "Editar Flash" }));
    const sheet = within(await screen.findByRole("dialog"));
    expect(await sheet.findByRole("checkbox", { name: "Importar Benefício 1" })).toBeDisabled();
    expect(sheet.getByText("Saldo desconhecido · último lançamento em 10/12/2026 · Empresa Exemplo")).toBeVisible();
    await user.click(sheet.getByRole("checkbox", { name: "Importar Benefício 2" }));
    const name = sheet.getByLabelText("Nome do benefício 1");
    await user.clear(name);
    await user.click(sheet.getByRole("button", { name: "Salvar" }));
    expect(await sheet.findByText("Dê um nome a cada benefício.")).toBeVisible();
    await user.type(name, "Refeição");
    await user.click(sheet.getByRole("button", { name: "Salvar" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(settingsApi.saveFlashAccounts).toHaveBeenCalledWith([
      { id: "e:1", name: "Refeição", selected: true },
      { id: "e:2", name: "Benefício 2", selected: true },
    ]);
    expect(settingsApi.saveFlashSession).not.toHaveBeenCalled();
  });

  it("receives a renewed session only from the Flash tab that opened it", async () => {
    const opener = { postMessage: vi.fn() };
    vi.stubGlobal("opener", opener);
    window.location.hash = "#flash";
    try {
      const user = setup([flashSource], { hash: "#flash" });
      const sheet = within(await screen.findByRole("dialog"));
      expect(opener.postMessage).toHaveBeenCalledWith("julius-flash-ready", "https://hros.flashapp.com.br");
      const send = (origin: string, session: string) => {
        const event = new MessageEvent("message", { origin, data: { type: "julius-flash-session", session } });
        Object.defineProperty(event, "source", { value: opener });
        act(() => void window.dispatchEvent(event));
      };
      send("https://evil.example", "planted");
      expect(sheet.queryByText("Conta da Flash conectada. Falta só salvar.")).toBeNull();
      send("https://hros.flashapp.com.br", "synthetic-session");
      expect(sheet.getByText("Conta da Flash conectada. Falta só salvar.")).toBeVisible();
      await user.click(sheet.getByRole("button", { name: "Salvar" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(settingsApi.saveFlashSession).toHaveBeenCalledWith({ session: "synthetic-session", start_date: "" });
    } finally {
      window.location.hash = "";
      vi.unstubAllGlobals();
    }
  });
});
