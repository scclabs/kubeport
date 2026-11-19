/**
 * A tiny DOM builder.
 *
 * The console renders a few hundred elements per page, all of them from data
 * the hub already trusts. A framework would add a build step and a dependency
 * graph for layout that fits in one file, so this is the whole abstraction:
 * `h("div", { class: "card" }, ...children)`.
 *
 * Text is set through textContent, never innerHTML, so a cluster name or a
 * label containing `<script>` renders as characters on screen.
 */

type Child = Node | string | number | null | undefined | false;

type Attrs = Record<string, string | number | boolean | undefined | null | EventListener>;

export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: Attrs = {},
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (value === undefined || value === null || value === false) {
      continue;
    }
    if (typeof value === "function") {
      el.addEventListener(key.replace(/^on/, "").toLowerCase(), value as EventListener);
      continue;
    }
    if (value === true) {
      el.setAttribute(key, "");
      continue;
    }
    el.setAttribute(key, String(value));
  }
  append(el, children);
  return el;
}

function append(parent: Node, children: Child[]): void {
  for (const child of children) {
    if (child === null || child === undefined || child === false) {
      continue;
    }
    parent.appendChild(child instanceof Node ? child : document.createTextNode(String(child)));
  }
}

export interface LinkProps {
  to: string;
  class?: string;
}
