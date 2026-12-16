"use client";

import { useEffect, useState } from "react";

import { scheduledPostClient } from "../api/client";
import { describeApiError } from "../errors";
import type { PostAttempt } from "../gen/lemmyscheduler/v1/scheduled_post_pb";
import { attemptOutcomeLabel } from "../attempts";
import { formatScheduledAt } from "../time";

const LOAD_TIMEOUT_MS = 10_000;

type State = { phase: "loading" } | { phase: "error"; error: string } | { phase: "ready"; attempts: PostAttempt[] };

// Read-only publish history. `reloadKey` changes when the post changes state,
// which refetches the list; the old list stays visible until the new one loads.
export function AttemptHistory({ postId, reloadKey }: { postId: bigint; reloadKey: unknown }) {
  const [state, setState] = useState<State>({ phase: "loading" });

  useEffect(() => {
    const controller = new AbortController();
    scheduledPostClient
      .listPostAttempts({ id: postId }, { timeoutMs: LOAD_TIMEOUT_MS, signal: controller.signal })
      .then((res) => setState({ phase: "ready", attempts: res.attempts }))
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          setState({ phase: "error", error: describeApiError(err) });
        }
      });
    return () => controller.abort();
  }, [postId, reloadKey]);

  return (
    <section className="attempts">
      <h2>Attempts</h2>
      {state.phase === "loading" && (
        <p className="muted" role="status">
          Loading attempts…
        </p>
      )}
      {state.phase === "error" && (
        <p className="state state-error" role="alert">
          Couldn&apos;t load the attempts: {state.error}
        </p>
      )}
      {state.phase === "ready" && state.attempts.length === 0 && <p className="muted">No attempts yet.</p>}
      {state.phase === "ready" && state.attempts.length > 0 && (
        <ul className="attempt-list">
          {state.attempts.map((attempt) => (
            <li key={String(attempt.id)}>
              <strong>{attemptOutcomeLabel(attempt.outcome)}</strong> · started {formatScheduledAt(attempt.startedAt)}
              {attempt.finishedAt && <> · finished {formatScheduledAt(attempt.finishedAt)}</>}
              {attempt.message && <div className="muted">{attempt.message}</div>}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
