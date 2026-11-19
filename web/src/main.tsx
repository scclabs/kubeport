/**
 * Console entry.
 *
 * React 18's `createRoot`, one `<App>` per document. The shell owns the fleet
 * fetch, the refresh timer and the top bar; the pages are pure functions of
 * the route and that fleet, which is what lets each one re-fetch independently
 * without a store in between.
 */

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { pageTitle, useDocumentTitle, useRoute } from "./document";
import "./style.css";

function Root() {
  const route = useRoute();
  useDocumentTitle(pageTitle(route));
  return <App route={route} />;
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
