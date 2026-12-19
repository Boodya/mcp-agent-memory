// Runs before first paint (classic script) so the chosen theme never flashes.
(function () {
  try {
    var t = localStorage.getItem('mm-theme');
    if (t === 'light' || t === 'dark') document.documentElement.setAttribute('data-theme', t);
  } catch (e) { /* storage may be blocked; fall back to the OS setting */ }
})();
