import { redirect } from "next/navigation";

import { WORKSPACE_HOME } from "@/lib/navigation";

export default function LegacyEntry() {
  redirect(WORKSPACE_HOME);
}
