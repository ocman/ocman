/** Wait for `work`, but no longer than `ms`. Resolves false when it is still pending. */
export async function settleWithin(work: Promise<unknown>, ms: number): Promise<boolean> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<false>((resolve) => { timer = setTimeout(() => resolve(false), ms); });
  try { return await Promise.race([work.then(() => true), timeout]); }
  finally { clearTimeout(timer); }
}
