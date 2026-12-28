// Restore only layout preferences before hydration. RootLayout already renders the dark theme.
import { PREFERENCE_DEFAULTS, PREFERENCE_PERSISTENCE } from "@/lib/preferences/preferences-config";

export function LayoutBootScript() {
  const code = `
    (function () {
      try {
        var root = document.documentElement;
        var PERSISTENCE = ${JSON.stringify(PREFERENCE_PERSISTENCE)};
        var DEFAULTS = ${JSON.stringify(PREFERENCE_DEFAULTS)};

        function readCookie(name) {
          var match = document.cookie.split("; ").find(function(c) {
            return c.startsWith(name + "=");
          });
          if (!match) return null;
          try {
            return decodeURIComponent(match.split("=")[1]);
          } catch (e) {
            return null;
          }
        }

        function readLocal(name) {
          try {
            return window.localStorage.getItem(name);
          } catch (e) {
            return null;
          }
        }

        function readPreference(key, fallback) {
          var mode = PERSISTENCE[key];
          var value = null;

          if (mode === "localStorage") {
            value = readLocal(key);
          }

          if (!value && (mode === "client-cookie" || mode === "server-cookie")) {
            value = readCookie(key);
          }

          if (!value || typeof value !== "string") {
            return fallback;
          }

          return value;
        }

        root.setAttribute("data-font", readPreference("font", DEFAULTS.font));
        root.setAttribute("data-content-layout", readPreference("content_layout", DEFAULTS.content_layout));
        root.setAttribute("data-navbar-style", readPreference("navbar_style", DEFAULTS.navbar_style));
        root.setAttribute("data-sidebar-variant", readPreference("sidebar_variant", DEFAULTS.sidebar_variant));
        root.setAttribute("data-sidebar-collapsible", readPreference("sidebar_collapsible", DEFAULTS.sidebar_collapsible));
      } catch (e) {
        console.warn("LayoutBootScript error:", e);
      }
    })();
  `;

  /* biome-ignore lint/security/noDangerouslySetInnerHtml: required for pre-hydration boot script */
  return <script dangerouslySetInnerHTML={{ __html: code }} />;
}
