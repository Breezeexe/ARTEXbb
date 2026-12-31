"use client";
import { CodexAccount } from "./_components/codex-account";
export default function LLMPage() {
  return (
    <main className="flex flex-1 flex-col gap-4 md:gap-6">
      <h1 className="font-semibold text-xl tracking-tight">Codex</h1>
      <CodexAccount />
    </main>
  );
}
