import { useSyncExternalStore } from "react";

const key = "julius.private";
const listeners = new Set<() => void>();
function read() {
  try {
    return localStorage.getItem(key) === "1";
  } catch {
    return false;
  }
}
let hidden = read();
export const mask = "••••";
export const valuesHidden = () => hidden;

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function usePrivacy() {
  return useSyncExternalStore(subscribe, valuesHidden);
}

export function togglePrivacy() {
  hidden = !hidden;
  try {
    localStorage.setItem(key, hidden ? "1" : "0");
  } catch {
    /* The session still remembers. */
  }
  listeners.forEach((listener) => listener());
}
