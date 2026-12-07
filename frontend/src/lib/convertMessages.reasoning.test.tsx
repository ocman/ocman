// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { MarkdownContent } from '../components/assistant/MarkdownText';

it.each([
  ['Last · **11s**', 'Last'],
  ['```js\n> const x = true; · 11s', 'const x = true;'],
])('removes a timer split across rendered text leaves: %s', (tail, remaining) => {
  const { container } = render(<MarkdownContent text={`> **Thinking:** Preview.\n>\n> ${tail}`} />);
  expect(container.querySelector('summary')).toHaveTextContent('Thinking: Preview. · 11s');
  const details = container.querySelector('details')!;
  expect(details.textContent?.match(/· 11s/g)).toHaveLength(1);
  expect(details.textContent?.replace('Thinking: Preview. · 11s', '').trim()).toBe(remaining);
});

it.each(['**Note:** First paragraph.', 'First paragraph.', '# Heading'])('leaves ordinary blockquotes expanded: %s', (first) => {
  const { container } = render(<MarkdownContent text={`> ${first}\n>\n> Second paragraph.`} />);
  expect(container.querySelector('details')).not.toBeInTheDocument();
  expect(screen.getByText('Second paragraph.')).toBeVisible();
});

it('retains image-only reasoning paragraphs alongside a standalone timer', () => {
  const { container } = render(<MarkdownContent text={'> **Thought:** Preview.\n>\n> ![Diagram](/diagram.png)\n>\n> · **11s**'} />);
  expect(container.querySelector('summary')).toHaveTextContent('Thought: Preview. · 11s');
  expect(container.querySelector('details')).not.toHaveAttribute('open');
  expect(container.querySelector('details img')).toHaveAttribute('src', '/diagram.png');
});

