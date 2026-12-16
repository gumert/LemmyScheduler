"use client";

import { useState } from "react";

import type { Timestamp } from "@bufbuild/protobuf/wkt";

import { checkRescheduleTime } from "../recovery";
import { defaultScheduledLocal, isFuture, localInputToTimestamp, localZoneName } from "../time";
import { urlProblem } from "../url";
import { Field } from "./field";

type Props = {
  busy: boolean;
  onMarkPosted: (lemmyPostUrl: string) => void;
  onReschedule: (scheduledAt: Timestamp) => void;
};

// Shown for posts that need a human. Both actions are deliberate: the scheduler
// never retries on its own, and an earlier request may still have created a
// post on Lemmy, so the user is asked to confirm.
export function RecoveryPanel({ busy, onMarkPosted, onReschedule }: Props) {
  const [lemmyUrl, setLemmyUrl] = useState("");
  const [scheduledLocal, setScheduledLocal] = useState(() => defaultScheduledLocal());
  const zone = localZoneName();
  const urlError = urlProblem(lemmyUrl);
  const when = localInputToTimestamp(scheduledLocal);
  const timeError = checkRescheduleTime(scheduledLocal, when, isFuture(when));

  function markPosted() {
    if (window.confirm("Mark this post as posted? It will not be sent to Lemmy again.")) {
      onMarkPosted(lemmyUrl.trim());
    }
  }

  function reschedule() {
    if (
      when &&
      window.confirm(
        "Schedule another attempt? The earlier attempt may still have created a post on Lemmy. Check the community first, or this could be a duplicate.",
      )
    ) {
      onReschedule(when);
    }
  }

  return (
    <section className="recovery">
      <h2>Needs a look</h2>
      <p className="state state-error">
        This post did not finish publishing, and it won&apos;t be retried automatically. Check the community on Lemmy to
        see whether it was posted, then choose what to do.
      </p>

      <div className="recovery-action">
        <Field label="Link to the post on Lemmy (optional)" error={urlError}>
          <input
            type="url"
            value={lemmyUrl}
            aria-invalid={urlError !== undefined}
            onChange={(e) => setLemmyUrl(e.target.value)}
          />
        </Field>
        <button type="button" className="button" disabled={busy || urlError !== undefined} onClick={markPosted}>
          Mark as posted
        </button>
      </div>

      <div className="recovery-action">
        <Field label={`Try again at (${zone})`} error={timeError}>
          <input type="datetime-local" value={scheduledLocal} onChange={(e) => setScheduledLocal(e.target.value)} />
        </Field>
        <button type="button" className="button" disabled={busy || timeError !== undefined} onClick={reschedule}>
          Schedule another attempt
        </button>
      </div>
    </section>
  );
}
