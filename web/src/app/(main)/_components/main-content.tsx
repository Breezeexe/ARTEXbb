"use client";

import { type ReactNode, useEffect, useLayoutEffect, useState } from "react";

import { usePathname, useRouter } from "next/navigation";

import { X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { WORKSPACE_HOME } from "@/lib/navigation";
import { onProgramsRoute, programsHref } from "@/lib/program-route";
import { cn } from "@/lib/utils";
import { useCompanyStore } from "@/stores/company/company-store";

import { SearchDialog } from "./sidebar/search-dialog";
import { TargetGatePostureBanner } from "./target-gate-posture-banner";

// Task detail pages stay as-is: they bring their own header/Tabs and padding, so no extra global header or padding is stacked here.
function isFullBleed(pathname: string) {
  const p = (() => {
    try {
      return decodeURIComponent(pathname);
    } catch {
      return pathname;
    }
  })();
  // Static export enables trailingSlash, so the list page's own pathname is "/function/tasks/",
  // strip the trailing slash before the prefix test, or the list page would be mistaken for a detail page and lose the global header.
  const normalized = p.replace(/\/+$/, "");
  return normalized.startsWith("/function/tasks/");
}

const RELEASES_URL = "https://github.com/BaaRai/ARTEX/releases";
const UPDATE_DISMISSED_KEY = "artex-update-dismissed";

// Only data views that query with the global filter must wait. A directory
// outage must not block unrelated pages such as Settings.
const FILTERED_VIEWS = new Set([
  WORKSPACE_HOME,
  "/function/assets",
  "/function/findings",
  "/function/tasks",
  "/function/traffic",
]);

// Do not mount a data view with either a cached ID or a temporary "all"
// filter. The sidebar can be unmounted on mobile, so the view owns this read.
function RestoreProgram({ filtered }: { filtered: boolean }) {
  const router = useRouter();
  const id = useCompanyStore((s) => s.savedCompanyId);
  const directory = useCompanyStore((s) => s.directory);
  const failure = useCompanyStore((s) => s.directoryFailure);
  useLayoutEffect(() => {
    if (onProgramsRoute() || failure) return;
    const { loadDirectory, setCompany } = useCompanyStore.getState();
    if (!directory) return loadDirectory(api.companies).cancel;
    const selected = directory.rows.find((row) => row.id === id);
    if (!selected && filtered) {
      router.replace(programsHref(null));
      return;
    }
    setCompany(selected?.id ?? null, selected?.name);
  }, [directory, failure, filtered, id, router]);

  if (!filtered) return null;
  if (!failure) return <p role="status">{t("Loading…")}</p>;
  return (
    <div className="flex items-center gap-3 p-4">
      <p role="alert">{t("Failed to load programs")}</p>
      <Button variant="outline" onClick={() => window.location.reload()}>
        {t("Retry")}
      </Button>
    </div>
  );
}

export function MainContent({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const pending = useCompanyStore((s) => s.restorePending);
  // Only set when the backend has the opt-in update check on (ARTEX_UPDATE_CHECK) and found a newer release.
  const [latest, setLatest] = useState("");
  // Set when the server started with agent isolation degraded (server/isolation.go): the self-test failure.
  const [degraded, setDegraded] = useState<string | null>(null);

  useEffect(() => {
    api
      .health()
      .then((h) => {
        const l = h.latest_version ?? "";
        setLatest(l && getLocalStorageValue(UPDATE_DISMISSED_KEY) !== l ? l : "");
        setDegraded(h.isolation?.mode === "degraded" ? (h.isolation.reason ?? "") : null);
      })
      .catch(() => undefined);
  }, []);

  // Programs checks its own URL and directory together, including deep links.
  const path = pathname.replace(/\/+$/, "");
  const restoring = pending && path !== "/function/programs";
  const filtered = FILTERED_VIEWS.has(path);
  const content = (
    <>
      {restoring && <RestoreProgram filtered={filtered} />}
      {(!restoring || !filtered) && children}
    </>
  );

  // Not dismissible: it stays as long as the server runs without agent isolation.
  const isolationBanner =
    degraded !== null ? (
      <div
        role="alert"
        title={degraded}
        className="flex shrink-0 items-center justify-center gap-2 border-b border-destructive/40 bg-destructive/10 px-4 py-1 text-destructive text-xs"
      >
        {t(
          "Agent isolation is degraded: agent shells, tools and file tools run with the server's identity and may read its keys, config and database credentials.",
        )}
      </div>
    ) : null;

  const updateBanner = latest ? (
    <div className="flex shrink-0 items-center justify-center gap-2 border-b bg-muted/50 px-4 py-1 text-xs">
      <a href={RELEASES_URL} target="_blank" rel="noreferrer" className="underline-offset-2 hover:underline">
        {t("ARTEX {version} is available. See the release notes.", { version: latest })}
      </a>
      <button
        type="button"
        aria-label={t("Dismiss update notice")}
        className="text-muted-foreground hover:text-foreground"
        onClick={() => {
          setLocalStorageValue(UPDATE_DISMISSED_KEY, latest);
          setLatest("");
        }}
      >
        <X className="size-3.5" />
      </button>
    </div>
  ) : null;

  if (isFullBleed(pathname)) {
    return (
      <>
        {isolationBanner}
        <TargetGatePostureBanner />
        {updateBanner}
        {content}
      </>
    );
  }

  return (
    <>
      {isolationBanner}
      <TargetGatePostureBanner />
      {updateBanner}
      <header
        className={cn(
          "flex h-12 shrink-0 items-center gap-2 border-b transition-[width,height] ease-linear group-has-data-[collapsible=icon]/sidebar-wrapper:h-12",
          "[html[data-navbar-style=sticky]_&]:sticky [html[data-navbar-style=sticky]_&]:top-0 [html[data-navbar-style=sticky]_&]:z-50 [html[data-navbar-style=sticky]_&]:overflow-hidden [html[data-navbar-style=sticky]_&]:rounded-t-[inherit] [html[data-navbar-style=sticky]_&]:bg-background/50 [html[data-navbar-style=sticky]_&]:backdrop-blur-md",
        )}
      >
        <div className="flex w-full items-center justify-between px-4 lg:px-6">
          <div className="flex items-center gap-1 lg:gap-2">
            <SidebarTrigger className="-ms-1" />
            <Separator
              orientation="vertical"
              className="mx-2 data-[orientation=vertical]:h-4 data-[orientation=vertical]:self-center"
            />
            <SearchDialog />
          </div>
        </div>
      </header>
      <div className="min-h-0 min-w-0 flex-1 overflow-x-hidden p-4 has-data-[content-padding=false]:p-0 md:p-6 md:has-data-[content-padding=false]:p-0">
        {content}
      </div>
    </>
  );
}
