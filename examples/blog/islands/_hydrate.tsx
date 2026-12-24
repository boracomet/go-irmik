import { createElement, type ComponentType } from "react";
import { createRoot } from "react-dom/client";

const mounted = new WeakSet<Element>();

/**
 * Mount a React island into every `[data-island="{name}"]` node.
 * Go emits empty divs with JSON in data-props, so this uses createRoot and not
 * hydrateRoot.
 */
export function createIsland<P extends object>(
  name: string,
  Component: ComponentType<P>,
): void {
  document.querySelectorAll(`[data-island="${name}"]`).forEach((el) => {
    // Vite runs the island again after an edit. React Refresh has then already
    // swapped the component; rendering here would reset its state.
    if (mounted.has(el)) return;
    mounted.add(el);

    let props = {} as P;
    try {
      props = JSON.parse(el.getAttribute("data-props") || "{}") as P;
    } catch (err) {
      console.error(`island ${name}: invalid data-props`, err);
    }
    createRoot(el).render(createElement(Component, props));
  });
}
