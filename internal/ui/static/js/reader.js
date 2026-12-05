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
