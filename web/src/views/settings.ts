/**
 * Settings: the API key, and what the console knows about the hub.
 *
 * The key is held in localStorage and sent as a bearer header. There is no
 * server-side session, which is why "log out" here is a local wipe and why the
 * page says so — an operator who assumes a cookie was cleared would be wrong.
 */

import { describe, storeKey, storedKey, type VersionInfo } from "../api";
import { h } from "../dom";
import type { AppState } from "../main";
import { notice, pageHead, pill } from "./shared";

export function settingsView(state: AppState): HTMLElement {
  const main = h("main", { class: "main" });

  const keyInput = h("input", {
    type: "password",
    placeholder: "kp_sk_…",
    value: storedKey(),
    "aria-label": "API key",
    autocomplete: "off",
    spellcheck: "false",
    style: "width:340px",
  }) as HTMLInputElement;

  const status = h("div", { style: "margin-top:12px" });

  const save = () => {
    const value = keyInput.value.trim();
    storeKey(value);
    status.replaceChildren(
      value
        ? pill("key stored for this browser", "ready")
        : pill("key cleared", "degraded"),
    );
  };

  main.append(
    pageHead(
      "Settings",
      "This console is a thin client over the hub's semantic API. Everything it can do, `kpctl` can do with the same key.",
    ),
    h(
      "div",
      { class: "detail-grid" },
      h(
        "div",
        { class: "stack" },
        h(
          "div",
          { class: "card" },
          h("div", { class: "eyebrow", style: "margin-bottom:12px" }, "credentials"),
          h(
            "div",
            { class: "field" },
            h("label", { for: "api-key" }, "API key"),
            h(
              "div",
              { class: "row" },
              keyInput,
              h("button", { class: "btn primary", onclick: save }, "Save"),
              h(
                "button",
                {
                  class: "btn",
                  onclick: () => {
                    keyInput.value = "";
                    save();
                  },
                },
                "Clear",
              ),
            ),
          ),
          h(
            "p",
            { class: "mono muted", style: "margin:14px 0 0;max-width:60ch" },
            "Stored in localStorage, sent only to this origin as `Authorization: Bearer`. No cookie is set, so closing the tab is not a logout — use Clear.",
          ),
          status,
        ),
        h(
          "div",
          { class: "card" },
          h("div", { class: "eyebrow", style: "margin-bottom:10px" }, "equivalent CLI"),
          h("pre", { class: "mono", style: "margin:0;white-space:pre-wrap" }, "kpctl auth login --hub " + window.location.origin + " --api-key kp_sk_…"),
          h("pre", { class: "mono", style: "margin:8px 0 0;white-space:pre-wrap" }, "kpctl auth kubeconfig --cluster <name> > ~/.kube/kubeport"),
        ),
      ),
      h("div", { class: "stack" }, hubCard(state.version)),
    ),
  );

  return main;
}

function hubCard(version?: VersionInfo): HTMLElement {
  const card = h("div", { class: "card" }, h("div", { class: "eyebrow" }, "hub"));
  const body = h("div", { style: "margin-top:10px" });
  card.append(body);

  const paint = (v?: VersionInfo, err?: unknown) => {
    if (err) {
      const e = describe(err);
      body.replaceChildren(notice(e.message, e.hint ?? e.code, "error"));
      return;
    }
    body.replaceChildren(
      h("div", { class: "spread", style: "padding:6px 0" }, h("span", { class: "muted" }, "version"), h("span", { class: "mono" }, v?.version ?? "—")),
      h("div", { class: "spread", style: "padding:6px 0" }, h("span", { class: "muted" }, "live agents"), h("span", { class: "mono" }, String(v?.agents ?? 0))),
    );
  };

  if (version) {
    paint(version);
  } else {
    // Not an error state: the settings page must be usable before the key is
    // set, and the only "failure" at this point is that load() has not
    // resolved yet.
    body.replaceChildren(
      h("div", { class: "row" }, pill("no hub reached yet", "degraded")),
      h("p", { class: "mono muted", style: "margin:10px 0 0" }, "Save a key to contact the hub."),
    );
  }
  return card;
}
