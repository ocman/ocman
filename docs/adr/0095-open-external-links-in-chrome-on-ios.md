# Open external links in Chrome on iOS

When ocman runs from the Home Screen of an iPhone or iPad, iOS opens external links in Safari and ignores the user's default browser.

## Decision

A setting opens external links in Google Chrome instead, by rewriting them to the address scheme that Chrome registers.

- **It is off by default.** A web app cannot detect whether Chrome is installed, and without Chrome the links fail to open.
- **It belongs to one browser** and is shown only on iPhone and iPad.
- **Only links to other sites change.** Links inside ocman, mail and phone links, and clicks with a modifier key work as before.
- **One listener handles all links,** before other click handlers, so components need no code for it.

## Consequences

Code that opens a window itself must use the same function, because the listener only sees clicks on links. Usage is in [Open links in Chrome](../features/open-links-in-chrome.md).
