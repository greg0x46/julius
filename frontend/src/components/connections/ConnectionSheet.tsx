import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import {
  getPluggyConfigured,
  listFlashAccounts,
  saveFlashAccounts,
  saveFlashSession,
  savePluggyCredentials,
  type FlashAccount,
} from "../../api/connectionSettings";
import type { DataSource } from "../../api/contracts";
import { createDataSource, updateDataSource } from "../../api/dataSources";
import { invalidateAfterAccountRename, invalidateDataSources, queryKeys } from "../../api/queryKeys";
import { useTranslation } from "../../i18n/context";
import type { MessageKey } from "../../i18n/messages";
import { FormDrawer } from "../forms/FormDrawer";
import { FormField } from "../forms/FormField";
import { useFeedback } from "../shared/useFeedback";
import { Alert, Input, Typography } from "../ui";
import { connectionErrorMessage } from "./connectionErrorMessage";
import { FlashAccountFields } from "./FlashAccountFields";
import { FlashFields } from "./FlashFields";
import { PluggyCredentialFields } from "./PluggyCredentialFields";
import { providerNames, type Provider } from "./providers";

/** What the sheet is doing: adding (with the provider maybe already chosen) or editing one connection. */
export type ConnectionTarget = { source: DataSource } | { source: null; provider: Provider | null };

const providerOptions: { provider: Provider; description: MessageKey }[] = [
  { provider: "pluggy", description: "pluggyProviderDescription" },
  { provider: "flash", description: "flashProviderDescription" },
];

/**
 * Creates or edits one connection. What a provider needs to sign in (Pluggy's
 * credentials, Flash's session) is part of the connection's own form. The
 * parent remounts it on every opening, so it always starts blank.
 */
export function ConnectionSheet({
  target,
  flashConnected,
  fromFlash,
  onClose,
}: {
  target: ConnectionTarget | null;
  /** Flash has a single connection, so it cannot be added twice. */
  flashConnected: boolean;
  /** Opened by the Flash bookmark, to receive a session. */
  fromFlash: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const feedback = useFeedback();
  const source = target?.source ?? null;
  const [chosen, setChosen] = useState<Provider | null>(target?.source === null ? target.provider : null);
  const provider = source?.provider ?? chosen;

  const [label, setLabel] = useState(source?.label ?? "");
  const [itemId, setItemId] = useState("");
  const [credentials, setCredentials] = useState({ clientId: "", clientSecret: "" });
  const [session, setSession] = useState("");
  const [startDate, setStartDate] = useState("");
  const [validation, setValidation] = useState<string | null>(null);

  const configured = useQuery({
    queryKey: queryKeys.pluggyConfigured,
    queryFn: ({ signal }) => getPluggyConfigured(signal),
    enabled: provider === "pluggy",
  });
  // Always fresh: a sync that ended meanwhile may have found others.
  const flashAccounts = useQuery({
    queryKey: queryKeys.flashAccounts,
    queryFn: ({ signal }) => listFlashAccounts(signal),
    enabled: source !== null && provider === "flash",
    staleTime: 0,
  });
  const [editedAccounts, setEditedAccounts] = useState<Record<string, FlashAccount>>({});
  const accounts = (flashAccounts.data ?? []).map((account) => editedAccounts[account.id] ?? account);
  const accountsChanged = Object.keys(editedAccounts).length > 0;
  const needsCredentials = source === null && configured.data === false;

  const clientId = credentials.clientId.trim();
  const clientSecret = credentials.clientSecret.trim();
  const newCredentials = clientId !== "" || clientSecret !== "";
  const newLabel = label.trim();

  const save = useMutation({
    /** Resolves to whether a saved Flash start date was lost. */
    mutationFn: async (): Promise<boolean> => {
      let startDateLost = false;
      if (provider === "pluggy" && newCredentials) await savePluggyCredentials(clientId, clientSecret);
      if (source === null) {
        if (provider === "flash") {
          startDateLost = await saveFlashSession({ session, start_date: startDate, label: newLabel || undefined });
        } else {
          await createDataSource({ external_item_id: itemId.trim(), label: newLabel || null });
        }
        return startDateLost;
      }
      if (provider === "flash" && session.trim() !== "") {
        startDateLost = await saveFlashSession({ session, start_date: startDate });
      }
      // All of them, so one seen and left unselected is not imported later.
      if (accountsChanged) {
        await saveFlashAccounts(accounts.map(({ id, name, selected }) => ({ id, name: name.trim(), selected })));
      }
      // An untouched nickname is not rewritten: that would freeze the
      // institution's name into a permanent label.
      if (newLabel !== (source.label ?? "")) await updateDataSource(source.id, { label: newLabel });
      return startDateLost;
    },
    onSuccess: (startDateLost) => {
      if (startDateLost) {
        setValidation(t("flashStartDateLost"));
        return;
      }
      onClose();
      feedback.success(source === null ? t("connectionAdded") : t("connectionSaved"));
    },
    // On failure too: the credentials may have been saved before the rest failed.
    onSettled: () => {
      void invalidateDataSources(client);
      if (accountsChanged) void invalidateAfterAccountRename(client);
    },
  });

  const problem = (): string | null => {
    if (provider === "pluggy") {
      if ((needsCredentials || newCredentials) && (clientId === "" || clientSecret === "")) {
        return t("pluggyCredentialsRequired");
      }
      if (source === null && itemId.trim() === "") return t("pluggyItemIdRequired");
    }
    if (provider === "flash" && session.trim() === "" && (source === null || startDate !== "")) {
      return t("flashSessionRequired");
    }
    if (accountsChanged && accounts.some((account) => account.name.trim() === "")) return t("flashAccountNameRequired");
    return null;
  };

  const submit = () => {
    const found = problem();
    setValidation(found);
    if (found === null) save.mutate();
  };

  const fallback = source === null ? t("connectionAddError") : t("connectionUpdateError");
  const nickname = (
    <FormField
      label={source === null ? t("optionalNickname") : t("nickname")}
      htmlFor="connection-label"
      hint={source === null ? undefined : t("nicknameHint")}
    >
      <Input
        id="connection-label"
        value={label}
        placeholder={source?.display_name ?? t("nicknameExample")}
        onChange={(event) => setLabel(event.target.value)}
      />
    </FormField>
  );
  const credentialFields = <PluggyCredentialFields value={credentials} onChange={setCredentials} />;
  const flashFields = (
    <FlashFields
      session={session}
      onSessionChange={setSession}
      startDate={startDate}
      onStartDateChange={setStartDate}
    />
  );

  return (
    <FormDrawer
      title={source === null ? t("newConnection") : t("editConnection")}
      open={target !== null}
      onClose={onClose}
      onSubmit={submit}
      submitting={save.isPending}
      submitDisabled={provider === null || (provider === "pluggy" && source === null && !configured.isSuccess)}
      submitLabel={source === null ? t("add") : undefined}
      error={validation ?? (save.isError ? connectionErrorMessage(save.error, fallback) : null)}
    >
      {source === null && (
        <fieldset className="provider-options">
          <legend className="form-field-label">{t("provider")}</legend>
          {providerOptions.map((option) => {
            const taken = option.provider === "flash" && flashConnected;
            return (
              <label key={option.provider} className="provider-option">
                <input
                  type="radio"
                  name="connection-provider"
                  checked={chosen === option.provider}
                  disabled={taken}
                  onChange={() => {
                    setChosen(option.provider);
                    setValidation(null);
                    save.reset();
                  }}
                />
                <span>
                  <strong>{providerNames[option.provider]}</strong>
                  <span className="connection-hint">{t(taken ? "flashAlreadyConnected" : option.description)}</span>
                </span>
              </label>
            );
          })}
        </fieldset>
      )}

      {source === null && provider === "pluggy" && (
        <>
          {configured.isError && <Alert type="error" message={t("pluggyCheckError")} />}
          {needsCredentials && credentialFields}
          <FormField label="Item ID" htmlFor="connection-item-id" hint={t("pluggyItemHint")}>
            <Input id="connection-item-id" value={itemId} onChange={(event) => setItemId(event.target.value)} />
          </FormField>
        </>
      )}
      {source === null && provider === "flash" && flashFields}
      {provider !== null && nickname}

      {source !== null && provider === "pluggy" && (
        <>
          <div className="connection-technical">
            <span className="form-field-label">Item ID</span>
            <Typography.Text copyable code>
              {source.external_item_id}
            </Typography.Text>
          </div>
          <details className="connection-more">
            <summary>{t("changePluggyCredentials")}</summary>
            {credentialFields}
          </details>
        </>
      )}
      {flashAccounts.isError && <Alert type="error" message={t("flashAccountsLoadError")} />}
      {accounts.length > 0 && (
        <FlashAccountFields
          accounts={accounts}
          onChange={(account) => setEditedAccounts((current) => ({ ...current, [account.id]: account }))}
        />
      )}
      {source !== null && provider === "flash" && (
        <details className="connection-more" open={fromFlash}>
          <summary>{t("renewFlashSession")}</summary>
          {flashFields}
        </details>
      )}
    </FormDrawer>
  );
}
