// Saves the page the bookmarklet sends from the window that opened this
// one, as the user's browser shows it.
const form = document.getElementById("capture");
if (form && window.opener) {
  addEventListener("message", (e) => {
    const d = e.data;
    if (e.source !== window.opener || typeof d?.url !== "string" || typeof d?.html !== "string") return;
    let origin;
    try {
      origin = new URL(d.url).origin;
    } catch {
      return;
    }
    // The browser vouches for e.origin, so a page can only send itself.
    if (origin !== e.origin) return;
    form.elements.url.value = d.url;
    form.elements.html.value = d.html;
    form.requestSubmit();
  });
  window.opener.postMessage("lectern-ready", "*");
}
