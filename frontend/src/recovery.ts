import { MISSING_LOCAL_TIME } from "./time";

// Returns a message, or undefined when the time can be used to reschedule.
export function checkRescheduleTime(local: string, parsed: unknown, future: boolean): string | undefined {
  if (local === "") {
    return "Choose a time for the next attempt.";
  }
  if (parsed === undefined) {
    return MISSING_LOCAL_TIME;
  }
  return future ? undefined : "The time must be in the future.";
}
