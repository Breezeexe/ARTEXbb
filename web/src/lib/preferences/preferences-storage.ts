"use client";

import { getClientCookie, setClientCookie } from "../cookie.client";
import { PREFERENCE_PERSISTENCE, type PreferenceKey, type PreferenceValueMap } from "./preferences-config";

/** Returns false when browser storage throws or silently rejects the write. */
export function persistPreference<K extends PreferenceKey>(key: K, value: PreferenceValueMap[K]): boolean {
  const mode = PREFERENCE_PERSISTENCE[key];

  try {
    switch (mode) {
      case "none":
        return true;

      // Static export has no Node server; server-cookie degrades to a browser cookie.
      case "server-cookie":
      case "client-cookie":
        setClientCookie(key, value);
        return getClientCookie(key) === value;

      case "localStorage":
        window.localStorage.setItem(key, value);
        return window.localStorage.getItem(key) === value;
    }
  } catch {
    return false;
  }
}
