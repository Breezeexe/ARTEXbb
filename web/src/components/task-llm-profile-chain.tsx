"use client";
import type * as React from "react";

import type { LLMProfile } from "@/lib/types";

interface TaskLLMProfileChainProps {
  rotate?: boolean;
  onRotateChange?: (rotate: boolean) => void;
  profiles: LLMProfile[];
  value: string[];
  onValueChange: (value: string[]) => void;
  activeProfileId?: string;
  onActiveProfileChange?: (value: string) => void;
  disabled?: boolean;
  inputId?: string;
  portalContainer?: React.RefObject<HTMLElement | null>;
}

export function TaskLLMProfileChain(_props: TaskLLMProfileChainProps) {
  return <p className="text-muted-foreground text-xs">Codex · ChatGPT</p>;
}
