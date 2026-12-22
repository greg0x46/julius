import { useTranslation } from "../i18n/context";
import { SettingsPageContainer as PageContainer } from "../components/SettingsPageContainer";
import { Skeleton } from "../components/ui";
import { useNavigate } from "react-router-dom";

import { SyncNowAction, SyncRunNotice } from "../components/CreateSyncRunAction";
import { DataSourceConnections } from "../components/DataSourceConnections";
import { UnavailableState } from "../components/AsyncState";
import { EmptyState, Section } from "../components/layout";
import { SyncRunHistory } from "../components/SyncRunHistory";
import { useCompactScreen } from "../components/shared/useCompactScreen";
import { useCreateSyncRun } from "../hooks/useCreateSyncRun";
import { useSyncRunList } from "../hooks/useSyncRunList";

/**
 * The connections and the history of their syncs. "Sincronizar agora" is the
 * page's one action, in the title row.
 */
export function ConnectionsPage() {
  const { t } = useTranslation();
  const { state, retry } = useSyncRunList();
  const navigate = useNavigate();
  const compact = useCompactScreen();
  const sync = useCreateSyncRun((id) => navigate(`/configuracoes/conexoes/sync-runs/${id}`));

  const knownRuns = state.kind === "ready" ? state.runs : state.kind === "empty" ? [] : undefined;

  return (
    <PageContainer
      title={t("connections")}
      subTitle={t("syncListSubtitle")}
      compactMobileHeader
      extra={<SyncNowAction sync={sync} />}
    >
      <div className="sync-runs-page">
        <SyncRunNotice sync={sync} />
        <DataSourceConnections sync={sync} runs={knownRuns} />
        {/* The table runs edge to edge in its section; a phone's rows keep the section's gutter. */}
        <Section title={t("syncHistory")} flush={state.kind === "ready" && !compact}>
          {state.kind === "loading" && (
            <div role="status" aria-label={t("loadingHistory")}>
              <Skeleton active paragraph={{ rows: 3 }} />
            </div>
          )}
          {state.kind === "empty" && (
            <EmptyState
              title={t("noSyncs")}
              hint={t("noSyncsHint")}
            />
          )}
          {state.kind === "unavailable" && (
            <UnavailableState onRetry={retry}>
              {t("syncHistoryUnavailable")}
            </UnavailableState>
          )}
          {state.kind === "ready" && <SyncRunHistory runs={state.runs} />}
        </Section>
      </div>
    </PageContainer>
  );
}
