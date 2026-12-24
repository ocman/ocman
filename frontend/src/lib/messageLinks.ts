// Where links in a plain-text user message start and end. internal/asides/links.go
// mirrors this: what a message shares must match what the transcript draws.

const STOP = /[\s<>"'`]/;

/** Whether the URL around index is a link's label, as in `[https://…](…)`. Only a `[` right before it
 *  counts: guessing from the rest of the line could cut a plain URL short and share a name inside it. */
function isLabel(text: string, index: number) {
  let start = index;
  while (start > 0 && /[a-z0-9+.-]/i.test(text[start - 1])) start--;
  return text[start - 1] === '[' && text[start - 2] !== '\\';
}

/** The end of a bare URL. Brackets it opened belong to it; a parenthesis it never closes does not. */
function bareEnd(text: string, start: number) {
  const opens: number[] = [];
  let brackets = 0;
  let end = start;
  for (; end < text.length && !STOP.test(text[end]); end++) {
    const char = text[end];
    if (char === '(') opens.push(end);
    else if (char === ')' && opens.pop() === undefined) return end;
    else if (char === '[') brackets++;
    else if (char === ']') {
      if (brackets) brackets--;
      else if (text[end + 1] === '(' && text[end - 1] !== '\\' && isLabel(text, start)) break;
    }
  }
  return opens[0] ?? end;
}

/** The end of text in `<…>` or `(…)`, which stops at a space or its closing character. */
function delimitedEnd(text: string, start: number, close: '>' | ')') {
  let depth = 0;
  for (let i = start; i < text.length; i++) {
    if (/\s/.test(text[i])) return i;
    if (text[i] === '\\') i++; // an escaped character closes nothing
    else if (close === ')' && text[i] === '(') depth++;
    else if (text[i] === close && depth-- === 0) return i;
  }
  return text.length;
}

/** The URLs the transcript draws as links. Keeps delimiters outside the clickable URL. */
export function* conversationURLs(text: string) {
  const scheme = /https?:\/\//g;
  for (let match = scheme.exec(text); match; match = scheme.exec(text)) {
    const end = scheme.lastIndex = bareEnd(text, match.index);
    const raw = text.slice(match.index, end).replace(/[.,;:!?\]}]+$/, '');
    if (URL.canParse(raw)) yield { href: raw, index: match.index };
  }
}

/** Everything that is part of a link: also Markdown targets, `<…>` links and addresses that are not drawn as one. */
export function linkSpans(text: string): [start: number, end: number][] {
  const spans: [number, number][] = [];
  const start = /\]\(<|\]\(|<[a-z][a-z0-9+.-]*:|:\/\/|www\./gi;
  for (let match = start.exec(text); match; match = start.exec(text)) {
    const [mark] = match;
    const from = match.index + (mark[0] === ']' ? mark.length : 0);
    const end = mark === '](' ? delimitedEnd(text, from, ')')
      : mark === '](<' || mark[0] === '<' ? delimitedEnd(text, from, '>') : Math.max(bareEnd(text, from), from + 1);
    spans.push([match.index, end]);
    start.lastIndex = end;
  }
  return spans;
}
