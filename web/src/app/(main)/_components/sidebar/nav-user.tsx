"use client";

import * as React from "react";

import { EllipsisVertical, KeyRound, LogOut, Settings, UserRound } from "lucide-react";

import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  focusSidebarTrigger,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar";
import { t } from "@/i18n";
import { signOut } from "@/lib/api-fetch";

import { ChangePasswordDialog } from "./change-password-dialog";
import { LayoutControls } from "./layout-controls";

export function NavUser({
  user,
}: {
  readonly user: {
    readonly name: string;
    readonly email: string;
    readonly avatar: string;
  };
}) {
  const { isMobile } = useSidebar();
  const [pwOpen, setPwOpen] = React.useState(false);
  const [prefsOpen, setPrefsOpen] = React.useState(false);
  // Set by the Preferences item. The panel opens only once the menu has closed
  // (onCloseAutoFocus): opened earlier, the menu's own closing click and focus
  // return count as an interaction outside the panel and close it again.
  const openingPrefs = React.useRef(false);
  const profileButton = React.useRef<HTMLButtonElement>(null);

  function handleLogout() {
    // Revokes the session, clears the token and cookie, then a hard navigation
    // to /login so the route guard reads the cleared cookie.
    void signOut();
  }

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <LayoutControls open={prefsOpen} onOpenChange={setPrefsOpen} side={isMobile ? "top" : "right"}>
            <DropdownMenuTrigger ref={profileButton} asChild>
              <SidebarMenuButton
                size="lg"
                className="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
              >
                <Avatar className="h-8 w-8 rounded-lg grayscale">
                  <AvatarImage src={user.avatar || undefined} alt={user.name} />
                  <AvatarFallback className="rounded-lg">
                    <UserRound className="size-4" />
                  </AvatarFallback>
                </Avatar>
                <div className="grid flex-1 text-start text-sm leading-tight">
                  <span className="truncate font-medium">{user.name}</span>
                  <span className="truncate text-muted-foreground text-xs">{user.email}</span>
                </div>
                <EllipsisVertical className="ms-auto size-4" />
              </SidebarMenuButton>
            </DropdownMenuTrigger>
          </LayoutControls>
          <DropdownMenuContent
            className="w-(--radix-dropdown-menu-trigger-width) min-w-56 rounded-lg"
            side={isMobile ? "bottom" : "right"}
            align="end"
            sideOffset={4}
            onCloseAutoFocus={(e) => {
              if (openingPrefs.current) {
                e.preventDefault();
                openingPrefs.current = false;
                setPrefsOpen(true);
              } else if (profileButton.current?.closest("[inert]")) {
                e.preventDefault();
                focusSidebarTrigger(profileButton.current);
              }
            }}
          >
            <DropdownMenuLabel className="p-0 font-normal">
              <div className="flex items-center gap-2 px-1 py-1.5 text-start text-sm">
                <Avatar className="h-8 w-8 rounded-lg">
                  <AvatarImage src={user.avatar || undefined} alt={user.name} />
                  <AvatarFallback className="rounded-lg">
                    <UserRound className="size-4" />
                  </AvatarFallback>
                </Avatar>
                <div className="grid flex-1 text-start text-sm leading-tight">
                  <span className="truncate font-medium">{user.name}</span>
                  <span className="truncate text-muted-foreground text-xs">{user.email}</span>
                </div>
              </div>
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onSelect={() => {
                openingPrefs.current = true;
              }}
            >
              <Settings />
              {t("Preferences")}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={() => setPwOpen(true)}>
              <KeyRound />
              {t("Change password")}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={handleLogout} className="text-destructive focus:text-destructive">
              <LogOut />
              {t("Sign out")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
      <ChangePasswordDialog open={pwOpen} onOpenChange={setPwOpen} />
    </SidebarMenu>
  );
}
