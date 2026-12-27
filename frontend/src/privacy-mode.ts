const root = document.documentElement;

export const isPrivacyMode = () => localStorage.privacyMode === "true";

// Blurs every amount, see styles/privacy-mode.css.
export function setPrivacyMode(on: boolean) {
  localStorage.privacyMode = on;
  root.classList.toggle("privacy-mode", on);
}
