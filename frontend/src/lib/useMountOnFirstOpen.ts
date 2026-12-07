import { useState } from 'react';

/** Defer the first mount without discarding local state on close. */
export function useMountOnFirstOpen(open: boolean) {
  const [opened, setOpened] = useState(open);
  if (open && !opened) setOpened(true);
  return open || opened;
}
