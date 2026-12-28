"use client";

import { create } from "zustand";
import { persist } from "zustand/middleware";

import { type Directory, type DirectoryFailure, directoryRequests } from "./directory-requests";

type Filter = { companyId: number | null; companyName: string };
type CompanyState = Filter & {
  directory: Directory | null;
  directoryFailure: DirectoryFailure | null;
  loadDirectory: ReturnType<typeof directoryRequests>["loadDirectory"];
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
            const selected = directory.rows.find((row) => row.id === state.companyId);
            const failure = state.directoryFailure;
            return {
              directory,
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
        directory: null,
        directoryFailure: null,
        loadDirectory: reads.loadDirectory,
        setCompany: (id, name = "") => set({ companyId: id, companyName: id === null ? "" : name }),
        companyDeleted: (id) => {
          reads.invalidate();
          set(({ companyId, directory }) => ({
            ...(companyId === id ? emptyFilter : {}),
            directory: directory && { ...directory, rows: directory.rows.filter((row) => row.id !== id) },
          }));
        },
      };
    },
    {
      name: "artex-active-company",
      partialize: ({ companyId, companyName }) => ({ companyId, companyName }),
      merge: (saved, state) => {
        const { companyId, companyName } = (saved ?? {}) as Partial<Filter>;
        if (typeof companyId !== "number" || !Number.isSafeInteger(companyId) || companyId <= 0)
          return { ...state, ...emptyFilter };
        return { ...state, companyId, companyName: typeof companyName === "string" ? companyName : "" };
      },
    },
  ),
);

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
