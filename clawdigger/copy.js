// The button that copies a new access token. It is hidden in the page, because without this script it does nothing.
// @relation(REV-101, scope=file)
"use strict";

const button = document.querySelector("button.copy");
const secret = document.querySelector(".secret");
const label = button.textContent;
let timer = 0;

// Browsers only give pages with HTTPS their new way to the clipboard. The old one works without it.
function copyTheOldWay() {
  getSelection().selectAllChildren(secret);
  return document.execCommand("copy");
}

async function copy() {
  try {
    await navigator.clipboard.writeText(secret.textContent);
    return true;
  } catch {
    return copyTheOldWay();
  }
}

button.addEventListener("click", async () => {
  const done = await copy();
  if (!done) getSelection().selectAllChildren(secret); // one key is then enough
  button.textContent = done ? button.dataset.done : button.dataset.failed;
  button.classList.toggle("done", done);
  clearTimeout(timer);
  timer = setTimeout(() => {
    button.textContent = label;
    button.classList.remove("done");
  }, 3000);
});
button.hidden = false;
