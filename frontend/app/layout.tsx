import type { Metadata } from "next";
import type { ReactNode } from "react";
import { HealthHeader } from "../src/components/health-header";
import "./globals.css";

export const metadata: Metadata = {
  title: "LemmyScheduler",
  description: "Prepare and schedule posts for Lemmy.",
};

export default function RootLayout({ children }: Readonly<{ children: ReactNode }>) {
  return (
    <html lang="en">
      <body>
        <HealthHeader />
        {children}
      </body>
    </html>
  );
}
