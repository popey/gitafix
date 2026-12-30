// Keep keyboard focus inside the active issue view and restore it on exit.
export function openDialog(node) {
  const previous = document.activeElement;
  node.showModal();
  return {
    destroy() {
      node.close();
      previous?.focus();
    }
  };
}
