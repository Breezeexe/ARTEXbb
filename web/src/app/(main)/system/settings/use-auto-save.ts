import { useMutation } from "@tanstack/react-query";

import type { Settings } from "@/lib/types";

// Every form applying a full PUT response shares this queue. Otherwise a
// slower response could revert another form after a successful retry.
export const settingsWriteScope = { id: "system-settings" };

// Only for non-sensitive choices. A failed choice remains a draft, not a
// change to the shared settings cache. Retrying submits that exact choice.
export function useAutoSave<T extends string | boolean>(
  saved: T,
  mutationFn: (value: T) => Promise<Settings>,
  onSuccess: (result: Settings, value: T) => void,
) {
  const { isPending, isError, error, mutate, variables } = useMutation({
    scope: settingsWriteScope,
    mutationFn,
    onSuccess,
  });
  const value = isPending || isError ? variables : saved;
  return { value, isPending, error, change: (next: T) => mutate(next), retry: () => mutate(value) };
}
