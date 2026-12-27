import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import * as syncRunsApi from "../api/syncRuns";
import { syncRun } from "../test/fixtures";
import { QueryTestProvider } from "../test/QueryTestProvider";
import { useSyncRunList } from "./useSyncRunList";

vi.mock("../api/syncRuns");

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
});

afterEach(() => {
  vi.useRealTimers();
});

it("polls while a run is in progress and stops once every run is final", async () => {
  vi.mocked(syncRunsApi.listSyncRuns)
    .mockResolvedValueOnce([syncRun])
    .mockResolvedValue([{ ...syncRun, status: "completed", finished_at: "2026-07-29T12:01:00Z" }]);
  const { result } = renderHook(() => useSyncRunList(), { wrapper: QueryTestProvider });
  await waitFor(() => expect(result.current.state.kind).toBe("ready"));

  await act(() => vi.advanceTimersByTimeAsync(3000));
  await waitFor(() => expect(result.current.state).toMatchObject({ runs: [{ status: "completed" }] }));
  await act(() => vi.advanceTimersByTimeAsync(9000));
  expect(syncRunsApi.listSyncRuns).toHaveBeenCalledTimes(2);
});

it("keeps the history on screen when one poll fails", async () => {
  vi.mocked(syncRunsApi.listSyncRuns)
    .mockReset()
    .mockResolvedValueOnce([syncRun])
    .mockRejectedValue(new Error("synthetic failure"));
  const { result } = renderHook(() => useSyncRunList(), { wrapper: QueryTestProvider });
  await waitFor(() => expect(result.current.state.kind).toBe("ready"));

  await act(() => vi.advanceTimersByTimeAsync(3500));
  expect(vi.mocked(syncRunsApi.listSyncRuns).mock.calls.length).toBeGreaterThan(1);
  expect(result.current.state.kind).toBe("ready");
});
