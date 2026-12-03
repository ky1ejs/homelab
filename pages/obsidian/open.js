// Turns #vault=<vault>&file=<path> into obsidian://open?vault=...&file=... and
// opens it. See index.html for why this page exists and the link format.
//
// Text reaches the page only through textContent and the href below, which is
// always built here with the obsidian: scheme, so a crafted link can neither
// inject markup nor send the browser anywhere but Obsidian. The worst a crafted
// link can do is ask Obsidian to open a note.
(function () {
  "use strict";
  var params = new URLSearchParams(location.hash.slice(1));
  var vault = params.get("vault");
  var file = params.get("file");
  if (!vault || !file) {
    document.getElementById("error").hidden = false;
    return;
  }
  var target = "obsidian://open?vault=" + encodeURIComponent(vault) +
    "&file=" + encodeURIComponent(file);
  document.getElementById("note").textContent = file;
  document.title = file + " - Open in Obsidian";
  var button = document.getElementById("open");
  button.href = target;
  button.hidden = false;
  location.href = target;
})();
