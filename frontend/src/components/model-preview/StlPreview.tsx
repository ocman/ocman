import { useState } from 'react';
import type { ReactNode } from 'react';
import { Button } from '../Control';
import { InlineAlert } from '../InlineAlert';
import { lazyComponent } from '../lazyComponent';
import { cacheBustFileURL } from '../../lib/fileUrls';
import { MAX_STL_BYTES } from './limits';

const StlViewer = lazyComponent(() => import('./StlViewer').then(m => m.StlViewer), 'Loading 3D viewer…', 'stl-preview');

export function StlPreview({ url, name, size, fileLink }: { url: string; name: string; size?: number; fileLink?: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [stamp] = useState(() => Date.now());
  return <div>
    {fileLink && <>{fileLink}{' '}</>}
    {(size ?? 0) > MAX_STL_BYTES
      ? <InlineAlert>STL exceeds the 16 MiB preview limit. Download it to view it.</InlineAlert>
      : <>
        <Button size="small" onClick={() => setOpen(!open)}>{open ? 'Close 3D preview' : 'Preview 3D'}</Button>
        {open && <StlViewer url={cacheBustFileURL(url, stamp) ?? url} name={name} />}
      </>}
  </div>;
}
