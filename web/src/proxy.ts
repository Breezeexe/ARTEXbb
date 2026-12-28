import type { NextRequest } from "next/server";
import { NextResponse } from "next/server";

import { WORKSPACE_HOME } from "@/lib/navigation";

export function proxy(request: NextRequest) {
  // The legacy pages also contain redirects, for the static export without a proxy.
  if (/^\/(?:login|setup)(?:\/|$)/.test(request.nextUrl.pathname)) {
    return NextResponse.redirect(new URL(WORKSPACE_HOME, request.url));
  }
  return NextResponse.next();
}

export const config = { matcher: ["/login/:path*", "/setup/:path*"] };
