"use client";

import Link from "next/link";
import { useCallback, useEffect, useState } from "react";

import { lemmyAccountClient, scheduledPostClient } from "../api/client";
import { describeAccountError } from "../errors";
import type { AccountStatus } from "../gen/lemmyscheduler/v1/lemmy_account_pb";
import { ScheduledPostStatus } from "../gen/lemmyscheduler/v1/scheduled_post_pb";
import { HEALTH_REFRESH_EVENT, healthAlerts, pausedText, requestHealthRefresh, type ReviewSummary } from "../health";

const POLL_MS = 30_000;
const REQUEST_TIMEOUT_MS = 10_000;
const REVIEW_PAGE_SIZE = 50;

type Snapshot = { status?: AccountStatus; review?: ReviewSummary; error?: string };

async function load(): Promise<Snapshot> {
  const options = { timeoutMs: REQUEST_TIMEOUT_MS };
  const [status, review] = await Promise.allSettled([
    lemmyAccountClient.getAccountStatus({}, options),
    scheduledPostClient.listScheduledPosts(
      {
        statuses: [ScheduledPostStatus.NEEDS_REVIEW, ScheduledPostStatus.FAILED],
        pageSize: REVIEW_PAGE_SIZE,
      },
      options,
    ),
  ]);
  const failure = [status, review].find((result) => result.status === "rejected");
  return {
    status: status.status === "fulfilled" ? status.value.status : undefined,
    review:
      review.status === "fulfilled"
        ? { count: review.value.scheduledPosts.length, more: review.value.nextPageToken !== "" }
        : undefined,
    error:
      failure?.status === "rejected"
        ? `Can't check whether posting is healthy: ${describeAccountError(failure.reason)}`
        : undefined,
  };
}

// Sits above every page. Anything that stops or endangers posting shows here,
// and a failing status check is itself reported.
export function HealthHeader() {
  const [snapshot, setSnapshot] = useState<Snapshot | undefined>();
  const [now, setNow] = useState(() => new Date());
  const [resuming, setResuming] = useState(false);
  const [resumeError, setResumeError] = useState("");

  const refresh = useCallback(async () => {
    const next = await load();
    setSnapshot(next);
    setNow(new Date());
  }, []);

  useEffect(() => {
    // Not awaited in the effect body: state is set after the request returns.
    const run = () => void refresh();
    run();
    const timer = window.setInterval(run, POLL_MS);
    window.addEventListener(HEALTH_REFRESH_EVENT, run);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener(HEALTH_REFRESH_EVENT, run);
    };
  }, [refresh]);

  async function resume() {
    if (!window.confirm("Resume posting? Check why the queue was paused first. Due posts are posted one at a time.")) {
      return;
    }
    setResuming(true);
    setResumeError("");
    try {
      await lemmyAccountClient.resumeQueue({}, { timeoutMs: REQUEST_TIMEOUT_MS });
      requestHealthRefresh();
    } catch (err) {
      setResumeError(describeAccountError(err));
    } finally {
      setResuming(false);
    }
  }

  if (!snapshot) {
    return null;
  }
  const alerts = healthAlerts({ ...snapshot, now });
  if (alerts.length === 0 && !resumeError) {
    return null;
  }

  return (
    <header className="health-header" role="alert">
      {alerts.map((alert) => {
        switch (alert.kind) {
          case "unknown":
            return (
              <p key={alert.kind} className="health-alert">
                {alert.message}
              </p>
            );
          case "auth-failed":
            return (
              <p key={alert.kind} className="health-alert">
                Lemmy rejected the saved login, so nothing will be posted.{" "}
                <Link href="/settings">Fix the account in Settings</Link>.
              </p>
            );
          case "paused":
            return (
              <p key={alert.kind} className="health-alert">
                {pausedText(alert.until)}{" "}
                {alert.canResume && (
                  <button type="button" className="button" disabled={resuming} onClick={() => void resume()}>
                    {resuming ? "Resuming…" : "Resume queue"}
                  </button>
                )}
              </p>
            );
          case "needs-review":
            return (
              <p key={alert.kind} className="health-alert">
                {alert.text} <Link href="/">Open the inbox</Link>.
              </p>
            );
        }
      })}
      {resumeError && <p className="health-alert">Couldn&apos;t resume the queue: {resumeError}</p>}
    </header>
  );
}
