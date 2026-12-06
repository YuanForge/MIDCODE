'use client';

import { useEffect, useRef, useState } from 'react';
import { ChevronRight, LayoutGrid } from 'lucide-react';
import { getAssetThumbnailBlob, listImageAssets, type ImageAsset } from '@/lib/asset-store';
import { useI18n } from '@/components/LanguageProvider';

interface Props {
  disabled: boolean;
  browse: () => void;
  select: (assets: ImageAsset[]) => Promise<void>;
}

export function StudioReferenceLibrary({ disabled, browse, select }: Props) {
  const { t, locale } = useI18n();
  const root = useRef<HTMLElement>(null);
  const [items, setItems] = useState<Array<{ asset: ImageAsset; url: string }>>([]);
  useEffect(() => {
    const element = root.current;
    if (!element) return;
    let revision = 0;
    let urls: string[] = [];
    async function refresh() {
      const current = ++revision;
      const assets = (await listImageAssets()).slice(0, 4);
      const blobs = await Promise.all(assets.map(getAssetThumbnailBlob));
      if (revision !== current) return;
      const next = assets.flatMap((asset, index) => {
        const blob = blobs[index];
        return blob ? [{ asset, url: URL.createObjectURL(blob) }] : [];
      });
      urls.forEach(url => URL.revokeObjectURL(url));
      urls = next.map(item => item.url);
      setItems(next);
    }
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) void refresh().catch(() => {});
    });
    observer.observe(element);
    return () => {
      revision++;
      observer.disconnect();
      urls.forEach(url => URL.revokeObjectURL(url));
    };
  }, []);
  return <section ref={root} className="studio-reference-library">
    <header><strong><LayoutGrid size={17} />{t('workbench.assetLibrary')}</strong>
      <button type="button" disabled={disabled} onClick={browse}>{locale === 'en' ? 'View all' : '查看更多'}<ChevronRight size={15} /></button>
    </header>
    {items.length > 0 && <div>{items.map(({ asset, url }) =>
      <button type="button" key={asset.id} disabled={disabled} onClick={() => void select([asset])} title={asset.name}>
        <img src={url} alt={asset.name} />
      </button>)}</div>}
  </section>;
}
