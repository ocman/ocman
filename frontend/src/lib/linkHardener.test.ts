import { describe, expect, it } from 'vitest';
import {
  hardenMessageLinks,
  MESSAGE_LINK_SELECTOR,
  type HardenableAnchor,
  type HardenableRoot,
} from './linkHardener';

// The project doesn't ship with a DOM test environment (no jsdom/happy-dom),
// so we use a tiny fake root that records the selector it was called with
// and returns whatever anchors the test set up. This keeps the test focused
// on the rule — the DOM/MutationObserver wiring in AssistantThread is thin
// glue that's easier to verify by hand.

function makeAnchor(init: Partial<HardenableAnchor> = {}): HardenableAnchor {
  return { target: '', rel: '', ...init };
}

function makeRoot(anchors: HardenableAnchor[]): HardenableRoot & { lastSelector: string | null } {
  const root = {
    lastSelector: null as string | null,
    querySelectorAll(selector: string) {
      root.lastSelector = selector;
      return anchors;
    },
  };
  return root;
}

describe('hardenMessageLinks', () => {
  it('scopes its query to message-body anchors with href', () => {
    const root = makeRoot([]);
    hardenMessageLinks(root);
    expect(root.lastSelector).toBe(MESSAGE_LINK_SELECTOR);
    expect(MESSAGE_LINK_SELECTOR).toBe('.oc-msg-body a[href]');
  });

  it('sets target=_blank and rel=noopener noreferrer on plain anchors', () => {
    const a = makeAnchor();
    hardenMessageLinks(makeRoot([a]));
    expect(a.target).toBe('_blank');
    expect(a.rel).toBe('noopener noreferrer');
  });

  it('overwrites a different target (e.g. _self) with _blank', () => {
    const a = makeAnchor({ target: '_self', rel: '' });
    hardenMessageLinks(makeRoot([a]));
    expect(a.target).toBe('_blank');
    expect(a.rel).toBe('noopener noreferrer');
  });

  it('overwrites an insecure rel value', () => {
    const a = makeAnchor({ target: '_blank', rel: 'opener' });
    hardenMessageLinks(makeRoot([a]));
    expect(a.rel).toBe('noopener noreferrer');
  });

});
