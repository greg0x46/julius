let openDialogs = 0;
let previousOverflow = "";
export function lockDialogScroll() {
  if (openDialogs++ === 0) {
    previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
  }
  return () => {
    if (--openDialogs === 0) document.body.style.overflow = previousOverflow;
  };
}

/**
 * React's `autoFocus` only calls focus(), which does nothing while a dialog or
 * popover is still hidden. The native attribute is what the browser reads when
 * it opens one.
 */
export function markAutofocus(node: HTMLElement): void {
  node.setAttribute("autofocus", "");
}
