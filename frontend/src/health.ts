import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { AccountStatus } from "./gen/lemmyscheduler/v1/lemmy_account_pb";
import { formatInstant } from "./time";

export type ReviewSummary = { count: number; more: boolean };

export type HealthAlert =
  | { kind: "unknown"; message: string }
  | { kind: "auth-failed" }
  | { kind: "paused"; until: Date; canResume: boolean }
  | { kind: "needs-review"; text: string };

export type HealthInput = {
  status?: AccountStatus;
  review?: ReviewSummary;
  // Set when either status call failed. Health is then unknown, which is shown
  // loudly rather than hidden.
  error?: string;
  now: Date;
};

// Window event that asks the header to refetch, for example after a recovery
// action changed what it shows.
export const HEALTH_REFRESH_EVENT = "lemmyscheduler:health-refresh";

export function requestHealthRefresh(): void {
  window.dispatchEvent(new Event(HEALTH_REFRESH_EVENT));
}

export function needsReviewText({ count, more }: ReviewSummary): string {
  const shown = more ? `${count}+` : String(count);
  return `${shown} ${count === 1 && !more ? "post needs" : "posts need"} a look.`;
}

// Orders alerts by severity. Nothing is posted while auth has failed or the
// queue is paused, so those come before the review count.
export function healthAlerts({ status, review, error, now }: HealthInput): HealthAlert[] {
  const alerts: HealthAlert[] = [];
  if (error) {
    alerts.push({ kind: "unknown", message: error });
  }
  if (status?.authFailed) {
    alerts.push({ kind: "auth-failed" });
  }
  if (status?.queuePausedUntil) {
    const until = timestampDate(status.queuePausedUntil);
    if (until.getTime() > now.getTime()) {
      // The backend refuses to resume while auth has failed.
      alerts.push({ kind: "paused", until, canResume: !status.authFailed });
    }
  }
  if (review && review.count > 0) {
    alerts.push({ kind: "needs-review", text: needsReviewText(review) });
  }
  return alerts;
}

export function pausedText(until: Date): string {
  return `Posting is paused until ${formatInstant(until)}.`;
}
