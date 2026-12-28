"use client";

import { create } from "zustand";
import { persist } from "zustand/middleware";

import { selectDocument, selectProgram } from "@/lib/program-route";

import { type Directory, type DirectoryFailure, directoryRequests } from "./directory-requests";

type Filter = { companyId: number | null; companyName: string };
type CompanyState = Filter & {
  // A saved preference is not an active filter until the directory confirms it.
  savedCompanyId: number | null;
  restorePending: boolean;
  dismissRestore: () => void;
  directory: Directory | null;
  directoryFailure: DirectoryFailure | null;
  loadDirectory: ReturnType<typeof directoryRequests>["loadDirectory"];
  // Tab-local navigation hints, never editor content or persisted preferences.
  documentIds: ReadonlyMap<number, number>;
  rememberDocument: (companyId: number, documentId: number | null) => void;
  setCompany: (id: number | null, name?: string) => void;
  companyDeleted: (id: number) => void;
};

const emptyFilter = { companyId: null, companyName: "" };

export const useCompanyStore = create<CompanyState>()(
  persist(
    (set) => {
      const reads = directoryRequests(
        (directory) =>
          set((state) => {
            const failure = state.directoryFailure;
            // A fallback is useful for an already open view, never as the
            // initial list of available programs after a newer rejection.
            if (state.restorePending && failure && failure.revision > directory.revision) return state;
            const selected = directory.rows.find((row) => row.id === state.companyId);
            // Forget a removed ID immediately, even if a subsequent redirect
            // or directory refresh fails. Keep the view gated until it settles.
            const saved = state.savedCompanyId;
            return {
              directory,
              savedCompanyId: saved !== null && directory.rows.some((row) => row.id === saved) ? saved : null,
              directoryFailure: failure && failure.revision > directory.revision ? failure : null,
              ...(selected ? { companyName: selected.name } : emptyFilter),
            };
          }),
        (failure) =>
          set((state) => ({
            directoryFailure:
              state.directoryFailure && state.directoryFailure.revision > failure.revision
                ? state.directoryFailure
                : failure,
          })),
      );
      return {
        ...emptyFilter,
        documentIds: new Map(),
        rememberDocument: (owner, id) =>
          set((state) => {
            if ((state.documentIds.get(owner) ?? null) === id) return state;
            const documentIds = new Map(state.documentIds);
            if (id === null) documentIds.delete(owner);
            else documentIds.set(owner, id);
            return { documentIds };
          }),
        savedCompanyId: null,
        restorePending: false,
        dismissRestore: () => set({ restorePending: false }),
        directory: null,
        directoryFailure: null,
        loadDirectory: reads.loadDirectory,
        setCompany: (id, name = "") =>
          set({ savedCompanyId: null, restorePending: false, companyId: id, companyName: id === null ? "" : name }),
        companyDeleted: (id) => {
          reads.invalidate();
          set(({ companyId, savedCompanyId, directory, documentIds }) => ({
            documentIds: new Map([...documentIds].filter(([owner]) => owner !== id)),
            ...(companyId === id ? emptyFilter : {}),
            ...(savedCompanyId === id ? { savedCompanyId: null } : {}),
            directory: directory && { ...directory, rows: directory.rows.filter((row) => row.id !== id) },
          }));
        },
      };
    },
    {
      name: "artex-active-company",
      partialize: ({ companyId, companyName, savedCompanyId }) => ({
        companyId: companyId ?? savedCompanyId,
        companyName,
      }),
      merge: (saved, state) => {
        const { companyId } = (saved ?? {}) as Partial<Filter>;
        const savedCompanyId =
          typeof companyId === "number" && Number.isSafeInteger(companyId) && companyId > 0 ? companyId : null;
        return { ...state, ...emptyFilter, savedCompanyId, restorePending: savedCompanyId !== null };
      },
    },
  ),
);

// Only an explicit switch uses the last selection. Links and history are
// authoritative, including a URL that intentionally opens the list.
export function switchProgram(companyId: number | null) {
  const documentId = companyId && useCompanyStore.getState().documentIds.get(companyId);
  if (companyId && documentId) selectDocument(companyId, documentId);
  else selectProgram(companyId);
}

// useActiveCompany returns the active company id as the `company` query value,
// or undefined when every company is in view.
export function useActiveCompany(): string | undefined {
  const companyId = useCompanyStore((s) => s.companyId);
  return companyId === null ? undefined : String(companyId);
}

// useActiveCompanyID is the numeric id, for filters that take an id.
export function useActiveCompanyID(): number | null {
  return useCompanyStore((s) => s.companyId);
}
