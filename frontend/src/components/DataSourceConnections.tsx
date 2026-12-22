import { useTranslation } from "../i18n/context";
import { translate, type Language } from "../i18n/messages";
import { Button, Skeleton, Switch } from "./ui";
import { useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";

import type { DataSource, SyncRun } from "../api/contracts";
import { UnavailableState } from "./AsyncState";
import { connectionErrorMessage } from "./connections/connectionErrorMessage";
import { ConnectionSheet, type ConnectionTarget } from "./connections/ConnectionSheet";
import { connectionName, providerName } from "./connections/providers";
import { EmptyState, Section } from "./layout";
import { RecordMenu } from "./shared/RecordMenu";
import { useFeedback } from "./shared/useFeedback";
import type { useCreateSyncRun } from "../hooks/useCreateSyncRun";
import { useDataSources } from "../hooks/useDataSources";
import { useTimezone } from "../hooks/useTimezone";
import { formatOptionalDateTime } from "../presentation/dates";

/** The most recent run of one connection, or null when there is none (yet). */
function latestRunOf(source: DataSource, runs: SyncRun[]): SyncRun | null {
  let latest: SyncRun | null = null;
  for (const run of runs) {
    if (run.source_id !== source.id) continue;
    if (latest === null || new Date(run.started_at) > new Date(latest.started_at)) latest = run;
  }
  return latest;
}

/**
 * The meta line of a connection: its provider, the institution when the user
 * gave it their own name, "Pausada" only when it is (the default is active), and when it
 * last synced. `runs` is undefined while the history is not known, in which
 * case nothing is claimed about the last sync.
 */
function connectionMeta(source: DataSource, runs: SyncRun[] | undefined, timezone: string, language: Language): string {
  const provider = providerName(source.provider);
  const parts = connectionName(source) === provider ? [] : [provider];
  if (source.label && source.display_name && source.display_name !== source.label && source.display_name !== provider) {
    parts.push(source.display_name);
  }
  if (!source.is_active) parts.push(translate(language, "pausedFeminine"));
  if (runs !== undefined) {
    const latest = latestRunOf(source, runs);
    parts.push(latest ? translate(language, latest.status === "failed" ? "lastSyncFailed" : "lastSync").replace("{date}", formatOptionalDateTime(latest.started_at, timezone, language)) : translate(language, "neverSynced"));
  }
  return parts.join(" · ");
}

/**
 * The connections Julius syncs, whatever their provider. A connection is a
 * flat row: tapping its name and meta line opens the edit sheet, the on/off
 * switch and a `···` (Editar, Sincronizar agora) sit at the right edge.
 * Everything a connection needs, credentials included, lives in its sheet.
 */
export function DataSourceConnections({
  sync,
  runs,
}: {
  sync: ReturnType<typeof useCreateSyncRun>;
  /** The sync history, to show each connection's last sync; undefined while unknown. */
  runs?: SyncRun[];
}) {
  const { t, language } = useTranslation();
  const { state, retry, update } = useDataSources();
  const timezone = useTimezone();
  const feedback = useFeedback();
  const navigate = useNavigate();
  const fromFlash = useLocation().hash === "#flash";
  const [opened, setOpened] = useState<ConnectionTarget | null>(null);
  // Remounts the sheet on each opening, so nothing typed before is left in it.
  const [openings, setOpenings] = useState(0);

  const flash = state.kind === "ready" ? state.sources.find((source) => source.provider === "flash") : undefined;
  const loaded = state.kind === "ready" || state.kind === "empty";
  // The Flash bookmark lands here: open its connection, or a new one.
  const target =
    opened ??
    (fromFlash && loaded ? (flash ? { source: flash } : { source: null, provider: "flash" as const }) : null);

  const open = (next: ConnectionTarget) => {
    setOpenings((count) => count + 1);
    setOpened(next);
  };
  const openAdding = () => open({ source: null, provider: null });
  const openEditing = (source: DataSource) => open({ source });
  const close = () => {
    setOpened(null);
    if (fromFlash) void navigate({ hash: "" }, { replace: true });
  };

  const addButton = (
    <Button type="link" onClick={openAdding}>
      {t("addConnection")}
    </Button>
  );

  return (
    <Section title={t("yourConnections")} trailing={state.kind === "ready" ? addButton : undefined}>
      {state.kind === "loading" && (
        <div role="status" aria-label={t("loadingConnections")}>
          <Skeleton active paragraph={{ rows: 2 }} />
        </div>
      )}
      {state.kind === "unavailable" && (
        <UnavailableState onRetry={retry}>
          {t("connectionsUnavailable")}
        </UnavailableState>
      )}
      {state.kind === "empty" && (
        <EmptyState
          title={t("noConnectionsYet")}
          hint={t("noConnectionsHint")}
          action={<Button onClick={openAdding}>{t("addConnection")}</Button>}
        />
      )}
      {state.kind === "ready" && (
        <ul className="connection-list" aria-label={t("yourConnections")}>
          {state.sources.map((source) => (
            <li key={source.id} className="connection-row">
              <button
                type="button"
                className="connection-row-main"
                aria-label={t("editNamed", { name: connectionName(source) })}
                onClick={() => openEditing(source)}
              >
                <span className="connection-row-name">{connectionName(source)}</span>
                <span className="connection-row-meta">{connectionMeta(source, runs, timezone, language)}</span>
              </button>
              <div className="connection-row-controls">
                <Switch
                  aria-label={t("activeConnection", { name: connectionName(source) })}
                  checked={source.is_active}
                  loading={update.isPending && update.variables?.id === source.id}
                  onChange={(checked) =>
                    update.mutate(
                      { id: source.id, changes: { is_active: checked } },
                      {
                        onSuccess: () => feedback.success(checked ? t("connectionEnabled") : t("connectionPaused")),
                        onError: (error) =>
                          feedback.error(connectionErrorMessage(error, t("connectionUpdateError"))),
                      },
                    )
                  }
                />
                <RecordMenu
                  label={t("actionsFor", { name: connectionName(source) })}
                  items={[
                    { key: "edit", label: t("edit"), onClick: () => openEditing(source) },
                    {
                      key: "sync",
                      label: t("syncNow"),
                      disabled: !source.is_active || sync.state.kind === "submitting",
                      onClick: () => void sync.submit(source.id),
                    },
                  ]}
                />
              </div>
            </li>
          ))}
        </ul>
      )}

      <ConnectionSheet
        key={`${openings}-${target?.source?.id ?? (target ? "new" : "closed")}`}
        target={target}
        flashConnected={flash !== undefined}
        fromFlash={fromFlash}
        onClose={close}
      />
    </Section>
  );
}
