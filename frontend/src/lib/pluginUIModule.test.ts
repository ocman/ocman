import { expect, it } from 'vitest';
import { pluginPopoverOnHover } from './pluginUIModule';

const bundle = (code: string) => `data:text/javascript,${encodeURIComponent(code)}`;

it.each([
  ['a popover that opted in', 'export function HeaderPopover() {} export const headerPopoverOnHover = true;', true],
  ['a popover that did not', 'export function HeaderPopover() {}', false],
  ['a popover with another value', 'export function HeaderPopover() {} export const headerPopoverOnHover = "yes";', false],
  ['no popover', 'export default function Index() {}', true],
])('decides whether hovering may open %s', async (_, code, allowed) => {
  expect(await pluginPopoverOnHover(bundle(code))).toBe(allowed);
});
