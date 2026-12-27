import { useQuery } from "@tanstack/react-query";

import type { SyncRun } from "../api/contracts";
import { listSyncRuns } from "../api/syncRuns";
import { queryKeys } from "../api/queryKeys";
import { isFinalStatus } from "../presentation/syncStatus";

export type SyncRunListState =
  | { kind: "loading" }
  | { kind: "ready"; runs: SyncRun[] }
  | { kind: "empty" }
  | { kind: "unavailable" };

export function useSyncRunList() {
  const query = useQuery({
    queryKey: queryKeys.syncRunsList,
    queryFn: ({ signal }) => listSyncRuns(signal),
    refetchInterval: ({ state }) =>
      state.data?.some((run) => !isFinalStatus(run.status)) ? 3000 : false,
  });
  const state: SyncRunListState = query.isPending
    ? { kind: "loading" }
    : query.data === undefined // a failed poll keeps the runs already loaded
      ? { kind: "unavailable" }
      : query.data.length === 0
        ? { kind: "empty" }
        : { kind: "ready", runs: query.data };
  const retry = () => void query.refetch();

  return { state, retry };
}
