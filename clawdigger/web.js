// Shows changes without loading the page again. The server says when something may have changed, and this
// script then fetches the same page and exchanges only the parts that differ.
// @relation(REV-092, scope=file)
"use strict";

const PARTS = ["header", "main"];
const RETRY = 5000; // milliseconds

// What the server has sent. The page itself also holds what a person has typed or opened since.
let sent = PARTS.map((part) => document.querySelector(part).cloneNode(true));
let source = null;
let busy = false;
let again = false;

function update(shown, before, after) {
  if (before.isEqualNode(after)) return;
  // A form is one piece, so that no button gets another meaning while its neighbours stay.
  const alike = before.nodeType === Node.ELEMENT_NODE && before.nodeName !== "FORM"
    && before.cloneNode(false).isEqualNode(after.cloneNode(false))
    && shown.childNodes.length === before.childNodes.length;
  if (!alike) {
    shown.replaceWith(document.importNode(after, true));
    return;
  }
  const [now, old, fresh] = [shown, before, after].map((node) => [...node.childNodes]);
  // What is equal at the beginning and at the end stays, so a new first row of a table leaves the others alone.
  let start = 0;
  while (start < old.length && start < fresh.length && old[start].isEqualNode(fresh[start])) start++;
  let end = 0;
  while (end < Math.min(old.length, fresh.length) - start && old.at(-1 - end).isEqualNode(fresh.at(-1 - end))) end++;
  const next = now[now.length - end] ?? null;
  const [oldEnd, freshEnd] = [old.length - end, fresh.length - end];
  for (let at = start; at < Math.max(oldEnd, freshEnd); at++) {
    if (at >= freshEnd) now[at].remove();
    else if (at >= oldEnd) shown.insertBefore(document.importNode(fresh[at], true), next);
    else update(now[at], old[at], fresh[at]);
  }
}

async function refresh() {
  if (busy) {
    again = true;
    return;
  }
  busy = true;
  try {
    const answer = await fetch(location.href, { cache: "no-store" });
    if (answer.redirected) { // signed out
      location.reload();
      return;
    }
    if (!answer.ok) return;
    const page = new DOMParser().parseFromString(await answer.text(), "text/html");
    const fresh = PARTS.map((part) => page.querySelector(part));
    if (fresh.includes(null)) return;
    PARTS.forEach((part, at) => update(document.querySelector(part), sent[at], fresh[at]));
    sent = fresh;
  } catch {
    // The server does not answer at the moment. The next event tries again.
  } finally {
    busy = false;
    if (again) {
      again = false;
      refresh();
    }
  }
}

function connect() {
  if (document.hidden || source) return;
  const own = source = new EventSource("/events");
  own.onmessage = refresh;
  own.onerror = () => {
    // The browser only connects again by itself if the server was reachable and did not refuse.
    if (own.readyState !== EventSource.CLOSED || own !== source) return;
    source = null;
    refresh();
    setTimeout(connect, RETRY);
  };
}

// Browsers allow only a few connections to one server, so a tab in the background gives its own back.
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) {
    connect();
  } else if (source) {
    source.close();
    source = null;
  }
});
connect();
