const MAX_DROPPED_IMAGE_BYTES = 8 * 1024 * 1024;
const imageType = /^image\/[a-z\d][a-z\d.+-]*$/i;
const imagePath = /\.(?:apng|avif|bmp|gif|ico|jpe?g|png|svg|tiff?|webp)$/i;

function parseURL(value: string) {
  try { return new URL(value); } catch { return undefined; }
}

export function droppedImageSource(transfer: DataTransfer): string | undefined {
  const html = transfer.getData('text/html');
  if (html) {
    // Template contents are inert. Never insert the dragged markup into the page.
    const template = document.createElement('template');
    template.innerHTML = html;
    const image = template.content.querySelector('img');
    const src = image?.getAttribute('src')?.trim();
    if (src && /^[a-z][a-z\d+.-]*:/i.test(src)) return src;
    if (!image && template.content.querySelector('a[download]')) return undefined;
  }
  const uri = transfer.getData('text/uri-list').split(/\r?\n/).map(line => line.trim())
    .find(line => line && !line.startsWith('#'));
  if (!uri) return undefined;
  if (/^data:image\//i.test(uri)) return uri;
  const url = parseURL(uri);
  if (url && imagePath.test(url.pathname)) return uri;
}

export async function readDroppedImage(source: string): Promise<File> {
  if (/^data:/i.test(source)) {
    const match = /^data:(image\/[a-z\d.+-]+);base64,/i.exec(source);
    if (!match || source.length - match[0].length > Math.ceil(MAX_DROPPED_IMAGE_BYTES / 3) * 4) {
      throw new Error('Unsupported or oversized image data');
    }
    const bytes = atob(source.slice(match[0].length));
    if (!bytes.length || bytes.length > MAX_DROPPED_IMAGE_BYTES) throw new Error('Invalid image size');
    return new File([Uint8Array.from(bytes, c => c.charCodeAt(0))], 'image', { type: match[1] });
  }
  const url = parseURL(source);
  if (!url || !['https:', 'http:'].includes(url.protocol) || url.username || url.password || source.length > 8192) {
    throw new Error('Unsupported image URL');
  }
  url.hash = '';
  const blob = await fetchInImageFrame(url);
  return new File([blob], 'image', { type: blob.type });
}

function fetchInImageFrame(url: URL): Promise<Blob> {
  return new Promise((resolve, reject) => {
    const frame = document.createElement('iframe');
    frame.hidden = true;
    frame.title = 'Import dropped image';
    frame.setAttribute('sandbox', 'allow-scripts');
    frame.setAttribute('referrerpolicy', 'no-referrer');
    // Only the origin reaches the hub; the source URL can contain a signed query.
    frame.src = `/api/previews/import-image?origin=${encodeURIComponent(url.origin)}#${encodeURIComponent(url.href)}`;

    function finish(blob?: Blob) {
      window.clearTimeout(timeout);
      window.removeEventListener('message', receive);
      frame.remove();
      if (blob) resolve(blob);
      else reject(new Error('Could not read the dropped image'));
    }
    function receive(event: MessageEvent) {
      if (event.source !== frame.contentWindow || event.origin !== 'null') return;
      const blob = event.data;
      finish(blob instanceof Blob && imageType.test(blob.type) && blob.size > 0 && blob.size <= MAX_DROPPED_IMAGE_BYTES ? blob : undefined);
    }
    const timeout = window.setTimeout(() => finish(), 10_000);
    window.addEventListener('message', receive);
    document.body.append(frame);
  });
}
