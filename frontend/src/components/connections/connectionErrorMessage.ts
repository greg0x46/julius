import { ApiError } from "../../api/problems";

/** The server's own sentence when there is one, else the fallback. */
export function connectionErrorMessage(error: unknown, fallback: string): string {
  if (error instanceof ApiError) return error.problem?.detail ?? error.problem?.title ?? fallback;
  return (error instanceof Error && error.message) || fallback;
}
