(async () => {
  if (parent === window) return;
  const page = new URL(location.href);
  let image = null;
  try {
    const url = new URL(decodeURIComponent(page.hash.slice(1)));
    if (url.origin !== page.searchParams.get('origin') || url.username || url.password) return;
    const maxBytes = 8 * 1024 * 1024; // Also checked by the receiving composer.
    const response = await fetch(url.href, {
      mode: 'cors', credentials: 'omit', redirect: 'error', referrerPolicy: 'no-referrer',
    });
    const mime = response.headers.get('Content-Type')?.split(';')[0].trim();
    if (response.ok && response.body && /^image\/[a-z\d][a-z\d.+-]*$/i.test(mime || '')) {
      const reader = response.body.getReader();
      const chunks = [];
      let size = 0;
      while (true) {
        const { done, value } = await reader.read();
        if (done) {
          if (size > 0) image = new Blob(chunks, { type: mime });
          break;
        }
        size += value.byteLength;
        if (size > maxBytes) {
          await reader.cancel();
          break;
        }
        chunks.push(value);
      }
    }
  } catch {
    // CORS, network and invalid URLs all get the same local-file fallback.
  } finally {
    parent.postMessage(image, page.origin);
  }
})();
