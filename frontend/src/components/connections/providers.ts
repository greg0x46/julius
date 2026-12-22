import type { DataSource } from "../../api/contracts";

export type Provider = "pluggy" | "flash";

export const providerNames: Record<Provider, string> = { pluggy: "Pluggy", flash: "Flash" };

export function providerName(provider: string): string {
  return providerNames[provider as Provider] ?? provider;
}

/** Flash's item id is a constant, not something to show as a name. */
export function connectionName(source: DataSource): string {
  return source.provider === "flash" && source.name === source.external_item_id ? providerNames.flash : source.name;
}
