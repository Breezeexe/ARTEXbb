"use client";

import type { ReactNode } from "react";
import * as React from "react";

import { AppSidebar } from "@/app/(main)/_components/sidebar/app-sidebar";
import { Button } from "@/components/ui/button";
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar";
import { Spinner } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { TOKEN_KEY } from "@/lib/auth";
import { getClientCookie } from "@/lib/cookie.client";
import { restoreLocalSession, type SessionState } from "@/lib/local-session";
import {
  SIDEBAR_COLLAPSIBLE_VALUES,
  SIDEBAR_VARIANT_VALUES,
  type SidebarCollapsible,
  type SidebarVariant,
} from "@/lib/preferences/layout";
import { PREFERENCE_DEFAULTS } from "@/lib/preferences/preferences-config";
import { cn } from "@/lib/utils";

import { MainContent } from "./_components/main-content";

// Reads a layout-critical preference from the browser cookie (falls back to the
// default during static-export prerender where document is unavailable). Kept
// fully client-side so the app can be statically exported — no Server Actions /
// next/headers.
function readPref<T extends string>(key: string, allowed: readonly T[], fallback: T): T {
  if (typeof document === "undefined") return fallback;
  const value = getClientCookie(key);
  return value && (allowed as readonly string[]).includes(value) ? (value as T) : fallback;
}

export default function Layout({ children }: Readonly<{ children: ReactNode }>) {
  // The static export has no Next proxy. Mount the workspace and its data
  // requests only after the local API has accepted this browser's session.
  const [session, setSession] = React.useState<SessionState | null>(null);
  React.useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void restoreLocalSession(signal).then((state) => {
      if (!signal.aborted) setSession(state);
    });

    // Drop previously loaded data when another tab changes accounts or the
    // browser restores this document from its back/forward cache.
    const restart = () => {
      controller.abort();
      setSession(null);
      window.location.reload();
    };
    window.addEventListener(
      "storage",
      (e) => {
        if (e.storageArea === localStorage && (e.key === TOKEN_KEY || e.key === null)) restart();
      },
      { signal },
    );
    window.addEventListener(
      "pageshow",
      (e) => {
        if (e.persisted) restart();
      },
      { signal },
    );
    return () => controller.abort();
  }, []);

  const defaultOpen = typeof document === "undefined" ? true : getClientCookie("sidebar_state") !== "false";
  const variant = readPref<SidebarVariant>(
    "sidebar_variant",
    SIDEBAR_VARIANT_VALUES,
    PREFERENCE_DEFAULTS.sidebar_variant,
  );
  const collapsible = readPref<SidebarCollapsible>(
    "sidebar_collapsible",
    SIDEBAR_COLLAPSIBLE_VALUES,
    PREFERENCE_DEFAULTS.sidebar_collapsible,
  );

  if (session === "unavailable") {
    return (
      <div className="flex min-h-dvh flex-col items-center justify-center gap-4">
        <p role="alert">{t("Unable to connect to the backend service")}</p>
        <Button onClick={() => window.location.reload()}>{t("Retry")}</Button>
      </div>
    );
  }
  if (session !== "ready") {
    return (
      <div className="flex min-h-dvh items-center justify-center text-muted-foreground">
        <Spinner className="size-5" aria-label={t("Checking login state…")} suppressHydrationWarning />
      </div>
    );
  }

  return (
    <SidebarProvider
      defaultOpen={defaultOpen}
      style={
        {
          "--sidebar-width": "calc(var(--spacing) * 68)",
        } as React.CSSProperties
      }
    >
      <AppSidebar variant={variant} collapsible={collapsible} />
      <SidebarInset
        className={cn(
          "[html[data-content-layout=centered]_&>*]:mx-auto",
          "[html[data-content-layout=centered]_&>*]:w-full",
          "[html[data-content-layout=centered]_&>*]:max-w-screen-2xl",
          "peer-data-[variant=inset]:border",
          "[--dashboard-header-height:--spacing(12)]",
          "min-w-0 overflow-x-clip",
        )}
      >
        <MainContent>{children}</MainContent>
      </SidebarInset>
    </SidebarProvider>
  );
}
