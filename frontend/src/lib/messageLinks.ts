// Where links in a plain-text user message start and end. internal/asides/links.go
// mirrors this: what a message shares must match what the transcript draws.

const STOP = /[\s<>"'`]/;
const AUTOLINK = /^<[a-z][a-z0-9+.-]*:/i;

/** Whether a `[` before index on its line is still open, so that `](` can end a link's
 *  label. As in Markdown, escaped ones, inline code and `<…>` links don't count. */
function inLabel(text: string, index: number) {
  let depth = 0;
  for (let i = text.lastIndexOf('\n', index - 1) + 1; i < index; i++) {
    const char = text[i];
    if (char === '\\') i++;
    else if (char === '[') depth++;
    else if (char === ']') depth = Math.max(0, depth - 1);
    else if (char === '<' && AUTOLINK.test(text.slice(i, index))) {
      const end = delimitedEnd(text, i, '>');
      if (text[end] === '>') i = end;
    } else if (char === '`') {
      const run = /^`+/.exec(text.slice(i, index))![0].length;
      i = codeEnd(text, i + run, run) - 1;
    }
  }
  return depth > 0;
}

/** The end of inline code that opened with this many backticks, or from when nothing on the line closes it. */
function codeEnd(text: string, from: number, run: number) {
  for (let i = from; i < text.length && text[i] !== '\n'; i++) {
    if (text[i] !== '`') continue;
    const start = i;
    while (text[i] === '`') i++;
    if (i - start === run) return i;
    i--;
  }
  return from;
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
      else if (text[end + 1] === '(' && text[end - 1] !== '\\' && inLabel(text, start)) break;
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
