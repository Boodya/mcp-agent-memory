// Registers the service worker that makes the UI installable ("Add to Home screen").
export function registerPwa() {
  if (!('serviceWorker' in navigator) || !window.isSecureContext) return;
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/ui/sw.js', { scope: '/ui/' }).catch(() => { /* optional feature */ });
  });
}
