import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { I18nProvider } from "./i18n";
import { ToastHost } from "./toast";
import { router } from "./router";
import { completeOIDCLogin } from "./oidc";
import { APIError } from "./api";
import "./style.css";

const OIDC_ERROR_KEY = "kp.oidc.error";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (failureCount, error) => {
        if (error instanceof APIError && (error.status === 401 || error.status === 403 || error.status === 404)) {
          return false;
        }
        return failureCount < 1;
      },
      refetchOnWindowFocus: false,
    },
  },
});

async function bootstrap() {
  // The IdP redirects to /auth/callback?code=... (query, not hash). Finish the
  // PKCE exchange before the router mounts, then return to the hash route.
  if (window.location.pathname.replace(/\/+$/, "").endsWith("/auth/callback")) {
    const result = await completeOIDCLogin(window.location.search);
    if (result.error) {
      try {
        sessionStorage.setItem(OIDC_ERROR_KEY, result.error);
      } catch {
        /* ignore */
      }
    }
    const base = window.location.pathname.replace(/\/auth\/callback\/?$/, "/");
    window.history.replaceState({}, "", `${base}#/`);
  }

  const container = document.getElementById("app");
  if (!container) {
    throw new Error("console bundle loaded without #app");
  }

  createRoot(container).render(
    <StrictMode>
      <I18nProvider>
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
          <ToastHost />
        </QueryClientProvider>
      </I18nProvider>
    </StrictMode>,
  );
}

void bootstrap();

export { OIDC_ERROR_KEY };
export { queryClient };
