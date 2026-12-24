import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { consumeHashAuthCallback } from "./auth";
import { pageTitle, useDocumentTitle, useRoute } from "./document";
import { completeOIDCLogin, OIDC_ERROR_KEY } from "./oidc";
import "./style.css";

function Root() {
  const route = useRoute();
  useDocumentTitle(pageTitle(route));
  return <App route={route} />;
}

async function bootstrap() {
  // 1. Handle delegated hash callback (`#/auth/callback?token=<jwt>&namespace=<ws>`)
  //    from kubeport-cloud. Persists in sessionStorage and immediately strips the
  //    token from the URL/history before rendering.
  const hashAuth = consumeHashAuthCallback(window.location.hash);
  if (hashAuth.handled) {
    if (hashAuth.error) {
      try {
        sessionStorage.setItem(OIDC_ERROR_KEY, hashAuth.error);
      } catch {
        /* storage unavailable */
      }
    }
    const qs = hashAuth.namespace ? `?workspace=${encodeURIComponent(hashAuth.namespace)}` : "";
    window.history.replaceState({}, "", `${window.location.pathname}#/${qs}`);
  }

  // 2. The IdP redirects to /auth/callback?code=... (query, not hash). Finish the
  //    PKCE exchange before the app mounts, then return to the hash route.
  if (window.location.pathname.replace(/\/+$/, "").endsWith("/auth/callback")) {
    const result = await completeOIDCLogin(window.location.search);
    if (result.error) {
      try {
        sessionStorage.setItem(OIDC_ERROR_KEY, result.error);
      } catch {
        /* storage unavailable */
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
      <Root />
    </StrictMode>,
  );
}

void bootstrap();
