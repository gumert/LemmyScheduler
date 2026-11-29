import { Inbox } from "../src/components/inbox";
import { PingStatus } from "./ping-status";

export default function Home() {
  return (
    <>
      <main>
        <h1>LemmyScheduler</h1>
        <Inbox />
      </main>
      <footer className="site-footer">
        <PingStatus />
      </footer>
    </>
  );
}
