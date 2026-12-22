import { isNullableString, isRecord, isValidDate } from "./contracts/shared";
import { requestJson } from "./client";
import { apiFetch } from "./transport";

/** Whether the credentials shared by every Pluggy connection are saved. They are write-only. */
export function getPluggyConfigured(signal?: AbortSignal): Promise<boolean> {
  return requestJson(
    "/api/settings/pluggy",
    { method: "GET", headers: { Accept: "application/json" }, signal },
    (value) => (value as { configured?: unknown } | null)?.configured === true,
    200,
  );
}

/** Throws the server's own sentence as the message, or an empty one when it gave none. */
async function putSettings(path: string, body: object): Promise<unknown> {
  const response = await apiFetch(path, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  }).catch(() => {
    throw new Error("");
  });
  if (response.ok) return response.json().catch(() => null);
  const problem = (await response.json().catch(() => null)) as { detail?: string; title?: string } | null;
  throw new Error(problem?.detail || problem?.title || "");
}

export const savePluggyCredentials = (clientId: string, clientSecret: string) =>
  putSettings("/api/settings/pluggy", { pluggy_client_id: clientId, pluggy_client_secret: clientSecret });

/**
 * Also registers the Flash connection when there is none; only then is the label used.
 * Resolves to whether the start date saved before was lost.
 */
export async function saveFlashSession(input: { session: string; start_date: string; label?: string }): Promise<boolean> {
  const saved = await putSettings("/api/settings/flash", input);
  return isRecord(saved) && saved.start_date_lost === true;
}

/** A benefit found in the Flash statement; Flash does not send its name. */
export interface FlashAccount {
  id: string;
  name: string;
  company: string;
  balance: string | null;
  last_movement: string;
  selected: boolean;
  imported: boolean;
}

function parseFlashAccounts(value: unknown): FlashAccount[] {
  if (!Array.isArray(value)) throw new TypeError("Contas da Flash inválidas.");
  return value.map((item: unknown) => {
    if (
      !isRecord(item) ||
      typeof item.id !== "string" ||
      typeof item.name !== "string" ||
      typeof item.company !== "string" ||
      !isNullableString(item.balance) ||
      !isValidDate(item.last_movement) ||
      typeof item.selected !== "boolean" ||
      typeof item.imported !== "boolean"
    ) {
      throw new TypeError("Contas da Flash inválidas.");
    }
    const { id, name, company, balance, last_movement, selected, imported } = item;
    return { id, name, company, balance, last_movement, selected, imported };
  });
}

export function listFlashAccounts(signal?: AbortSignal): Promise<FlashAccount[]> {
  return requestJson(
    "/api/settings/flash/accounts",
    { method: "GET", headers: { Accept: "application/json" }, signal },
    parseFlashAccounts,
    200,
  );
}

export const saveFlashAccounts = (accounts: Pick<FlashAccount, "id" | "name" | "selected">[]) =>
  putSettings("/api/settings/flash/accounts", { accounts });
