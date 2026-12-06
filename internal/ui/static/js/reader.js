// Opens an article image full screen in the reader's dialog. An image
// inside a link opens too; the dialog then offers the link.
const dialog = document.getElementById("lightbox");
const prose = document.querySelector(".prose");
if (dialog && prose) {
  const big = dialog.querySelector(".lightbox__img");
  const link = dialog.querySelector(".lightbox__link");
  const open = (img) => {
    big.src = img.currentSrc || img.src;
    big.alt = img.alt;
    const a = img.closest("a[href]");
    link.hidden = !a;
    if (a) link.href = a.href;
    dialog.classList.remove("lightbox--actual");
    dialog.showModal();
  };
  prose.classList.add("prose--zoom");
  for (const img of prose.querySelectorAll("img")) {
    // A linked image is reached by its link; only unlinked ones need focus.
    if (!img.closest("a[href]")) {
      img.tabIndex = 0;
      img.setAttribute("role", "button");
      img.setAttribute("aria-label", img.alt ? `${dialog.dataset.openLabel}: ${img.alt}` : dialog.dataset.openLabel);
      img.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          open(img);
        }
      });
    }
    img.addEventListener("click", (e) => {
      e.preventDefault();
      open(img);
    });
  }
  big.addEventListener("click", () => dialog.classList.toggle("lightbox--actual"));
  dialog.addEventListener("click", (e) => {
    if (e.target === dialog) dialog.close();
  });
  dialog.addEventListener("close", () => big.removeAttribute("src"));
}

// Opens the article where the user stopped reading and keeps that place
// as they scroll. A position is ten-thousandths of the scrollable height.
if (prose?.dataset.positionUrl) {
  const url = prose.dataset.positionUrl;
  const scrollable = () => document.documentElement.scrollHeight - innerHeight;
  let saved = Number(prose.dataset.position) || 0;
  let ready = false;
  const save = (beacon) => {
    if (!ready || scrollable() <= 0) return;
    const position = Math.round(Math.min(1, scrollY / scrollable()) * 10000);
    if (position === saved) return;
    saved = position;
    const body = new URLSearchParams({ position });
    if (beacon) navigator.sendBeacon(url, body);
    else fetch(url, { method: "POST", body, keepalive: true }).catch(() => {});
  };
  const restore = () => {
    // A link to a heading in the article wins over the saved place.
    if (saved > 0 && !location.hash) scrollTo(0, (saved / 10000) * scrollable());
    ready = true;
  };
  // Images change the height until they have loaded.
  if (document.readyState === "complete") restore();
  else addEventListener("load", restore, { once: true });
  let timer;
  addEventListener("scroll", () => {
    clearTimeout(timer);
    timer = setTimeout(() => save(false), 1000);
  }, { passive: true });
  addEventListener("pagehide", () => save(true));
}
