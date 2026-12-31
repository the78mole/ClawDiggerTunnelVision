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
  align(shown, now, old, fresh, 0, old.length, 0, fresh.length);
}

// Exchanges the children old[from..to] by fresh[first..last]. What is equal stays, so a new first row of a table
// leaves the others alone.
function align(shown, now, old, fresh, from, to, first, last) {
  while (from < to && first < last && old[from].isEqualNode(fresh[first])) [from, first] = [from + 1, first + 1];
  while (from < to && first < last && old[to - 1].isEqualNode(fresh[last - 1])) [to, last] = [to - 1, last - 1];
  // An equal form in between also stays, with what a person has typed there.
  for (let at = from; at < to; at++) {
    if (old[at].nodeName !== "FORM") continue;
    const same = fresh.findIndex((node, index) => index >= first && index < last && node.isEqualNode(old[at]));
    if (same < 0) continue;
    align(shown, now, old, fresh, from, at, first, same);
    align(shown, now, old, fresh, at + 1, to, same + 1, last);
    return;
  }
  const next = now[to] ?? null;
  for (; from < to || first < last; from++, first++) {
    if (first >= last) now[from].remove();
    else if (from >= to) shown.insertBefore(document.importNode(fresh[first], true), next);
    else update(now[from], old[from], fresh[first]);
  }
}

// Says that the page may be out of date, until the server answers again.
function warn(on) {
  const place = document.getElementById("stale");
  const text = on ? place.dataset.text : "";
  if (place.textContent !== text) place.textContent = text;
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
    const page = new DOMParser().parseFromString(await answer.text(), "text/html");
    const fresh = PARTS.map((part) => page.querySelector(part));
    // Errors of the server or of a proxy are no page of ClawDigger, whatever they contain. The one for a wrong
    // address is. Only pages of ClawDigger have the place for the warning.
    const failed = !page.getElementById("stale") || fresh.includes(null);
    warn(failed);
    if (failed) return;
    PARTS.forEach((part, at) => update(document.querySelector(part), sent[at], fresh[at]));
    sent = fresh;
  } catch {
    warn(true); // the next event tries again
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
    if (own !== source) return;
    refresh();
    // The browser only connects again by itself if the server was reachable and did not refuse.
    if (own.readyState !== EventSource.CLOSED) return;
    source = null;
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
