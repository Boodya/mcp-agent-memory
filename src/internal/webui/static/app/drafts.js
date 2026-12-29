// Unsaved editor text, kept in memory only: it survives navigation and a sign-in
// prompt, and like the rest of the note content it is never written to the device.
export const drafts = new Map();

window.addEventListener('beforeunload', (e) => {
  if (!drafts.size) return;
  e.preventDefault();
  e.returnValue = '';
});
