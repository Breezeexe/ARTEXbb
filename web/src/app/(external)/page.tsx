import { redirect } from "next/navigation";

import { WORKSPACE_HOME } from "@/lib/navigation";

export default function Home() {
  redirect(WORKSPACE_HOME);
}
