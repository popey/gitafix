// Keep keyboard focus inside the active issue view and restore it on exit.
export function openDialog(node, close, focusFallback) {
  const previous = document.activeElement;
  // Native dismissal (e.g. Android Back) can close a dialog without a keydown.
  node.addEventListener('close', close);
  node.showModal();
  return {
    destroy() {
      node.removeEventListener('close', close);
      node.close();
      if (previous?.isConnected) previous.focus();
      else focusFallback?.();
    }
  };
}
