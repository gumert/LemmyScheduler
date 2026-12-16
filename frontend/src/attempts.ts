import { AttemptOutcome } from "./gen/lemmyscheduler/v1/scheduled_post_pb";

const LABELS: Record<AttemptOutcome, string> = {
  [AttemptOutcome.UNSPECIFIED]: "Unknown",
  [AttemptOutcome.STARTED]: "In progress",
  [AttemptOutcome.POSTED]: "Posted",
  [AttemptOutcome.NEEDS_REVIEW]: "Needs review",
  [AttemptOutcome.RECOVERED_ON_STARTUP]: "Interrupted",
};

export function attemptOutcomeLabel(outcome: AttemptOutcome): string {
  return LABELS[outcome] ?? "Unknown";
}
