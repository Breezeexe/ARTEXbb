"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { BuildingIcon, CheckIcon, ChevronsUpDown, LayersIcon } from "lucide-react";

import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { SidebarMenu, SidebarMenuButton, SidebarMenuItem, useSidebar } from "@/components/ui/sidebar";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { programsHref, selectProgram } from "@/lib/program-route";
import { cn } from "@/lib/utils";
import { useCompanyStore } from "@/stores/company/company-store";

// The active company narrows every page that reads assets. "All programs" is
// the default and the way back out; it is never persisted as a sentinel, the
// store holds null for it.
export function CompanySwitcher() {
  const pathname = usePathname();
  const { isMobile, setOpenMobile } = useSidebar();
  const companyId = useCompanyStore((s) => s.companyId);
  const companyName = useCompanyStore((s) => s.companyName);
  const setCompany = useCompanyStore((s) => s.setCompany);

  const [open, setOpen] = React.useState(false);
  const companies = useCompanyStore((s) => s.directory?.rows) ?? [];
  const error = useCompanyStore((s) => s.directoryFailure);

  const programs = pathname.replace(/\/+$/, "") === "/function/programs";
  const previous = React.useRef(false);
  // On Programs a confirmed route change is already backed by a page GET.
  const filter = useCompanyStore((s) => (programs ? null : (s.companyId ?? s.savedCompanyId)));
  // Refresh on mount, open and filter changes. Closing the Programs picker
  // must not supersede the page's own request for the newly selected URL.
  React.useLayoutEffect(() => {
    void filter;
    const closing = previous.current && !open;
    previous.current = open;
    if (programs && closing) return;
    // MainContent owns the initial check even when this picker is hidden.
    if (!programs && !open && useCompanyStore.getState().restorePending) return;
    return useCompanyStore.getState().loadDirectory(api.companies).cancel;
  }, [open, filter, programs]);

  const active = companyId === null ? null : (companies.find((c) => c.id === companyId) ?? null);

  const select = (id: number | null, name = "") => {
    // On Programs only the page's current directory may confirm the URL selection.
    if (programs) selectProgram(id);
    // Choosing All on a bare URL is still an explicit cancellation of restoration.
    if (!programs || id === null) setCompany(id, name);
    setOpen(false);
    if (isMobile) setOpenMobile(false);
  };

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger asChild>
            <SidebarMenuButton
              size="lg"
              aria-label={t("Switch program")}
              className="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
            >
              {active ? (
                <Avatar className="size-8 shrink-0 rounded-md">
                  {active.logo ? <AvatarImage src={active.logo} alt={active.name} /> : null}
                  <AvatarFallback className="rounded-md text-xs">
                    {(active.name.trim()[0] ?? "?").toUpperCase()}
                  </AvatarFallback>
                </Avatar>
              ) : (
                <div className="flex size-8 shrink-0 items-center justify-center rounded-md bg-sidebar-accent">
                  <LayersIcon className="size-4" />
                </div>
              )}
              <div className="grid flex-1 text-start leading-tight">
                <span className="truncate font-medium text-sm">{companyName || t("All programs")}</span>
                <span className="truncate text-muted-foreground text-xs">
                  {companyId === null
                    ? t("Every target in view")
                    : active
                      ? t("{count} assets", { count: active.asset_count })
                      : t("Program")}
                </span>
              </div>
              <ChevronsUpDown className="ms-auto size-4 shrink-0 opacity-60" />
            </SidebarMenuButton>
          </PopoverTrigger>
          <PopoverContent className="w-64 p-0" align="start">
            <Command>
              <CommandInput placeholder={t("Search programs…")} />
              <CommandList>
                <CommandEmpty>{error ? t("Failed to load programs") : t("No programs found")}</CommandEmpty>
                <CommandGroup>
                  <CommandItem value="__all__ all programs" onSelect={() => select(null)}>
                    <LayersIcon className="size-4" />
                    <span className="flex-1 truncate">{t("All programs")}</span>
                    <CheckIcon className={cn("size-4", companyId === null ? "opacity-100" : "opacity-0")} />
                  </CommandItem>
                </CommandGroup>
                {companies.length > 0 ? (
                  <>
                    <CommandSeparator />
                    <CommandGroup heading={t("Programs")}>
                      {companies.map((company) => (
                        <CommandItem
                          key={company.id}
                          value={`${company.name} ${company.id}`}
                          onSelect={() => select(company.id, company.name)}
                        >
                          <BuildingIcon className="size-4 shrink-0" />
                          <span className="flex-1 truncate">{company.name}</span>
                          <span className="text-muted-foreground text-xs tabular-nums">{company.asset_count}</span>
                          <CheckIcon className={cn("size-4", companyId === company.id ? "opacity-100" : "opacity-0")} />
                        </CommandItem>
                      ))}
                    </CommandGroup>
                  </>
                ) : null}
              </CommandList>
            </Command>
            <div className="border-t p-2">
              <Button variant="ghost" size="sm" className="w-full justify-start" asChild>
                <Link prefetch={false} href={programsHref(companyId)} onClick={() => setOpen(false)}>
                  {t("Manage programs")}
                </Link>
              </Button>
            </div>
          </PopoverContent>
        </Popover>
      </SidebarMenuItem>
    </SidebarMenu>
  );
}
