import { getImageSrc, getStoredJobDisplayPrompt, type StoredJob } from '@/lib/job-store';
import { resolveStoredImageRef } from '@/lib/image-downloader';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { ChevronRight, Clock3, Download, Maximize2, Sparkles } from 'lucide-react';
import { HistoryImagePreview } from '@/components/workspace/results/HistoryImagePreview';
import { useI18n } from '@/components/LanguageProvider';

const examples = [
  { src: 'forest-cabin.webp', zh: '林间小屋 · 清晨薄雾中的木屋与光影', en: 'Forest cabin in morning mist' },
  { src: 'image-examples/alpine-sunset.webp', zh: '湖畔日落 · 雪山与金色晚霞倒影', en: 'Alpine sunset reflection' },
  { src: 'image-examples/mountain-lake.webp', zh: '雪山湖泊 · 澄澈冰川湖与松林', en: 'Glacial mountain lake' },
];

type Preview = { src: string; zh: string; en: string };

export function StudioImageExamples({ jobs, onShowHistory }: { jobs?: StoredJob[]; onShowHistory?: () => void }) {
  const [results, setResults] = useState<Preview[]>([]);
  useEffect(() => {
    if (!jobs) return;
    let active = true;
    const urls: string[] = [];
    const refs = jobs.filter(job => job.status === 'completed').flatMap(job =>
      (job.images ?? (job.imageData ? [job.imageData] : [])).map((image, index) => ({ job, image, index }))
    ).slice(0, 12);
    void Promise.all(refs.map(async ({ job, image, index }) => {
      const resolved = await resolveStoredImageRef(job.id, image, index).catch(() => ({ image, blobUrl: undefined }));
      if (resolved.blobUrl) {
        if (active) urls.push(resolved.blobUrl);
        else URL.revokeObjectURL(resolved.blobUrl);
      }
      const prompt = getStoredJobDisplayPrompt(job);
      return { src: getImageSrc(resolved.image), zh: prompt || '生成图片', en: prompt || 'Generated image' };
    })).then(items => { if (active) setResults(items.filter(item => item.src)); });
    return () => { active = false; urls.forEach(url => URL.revokeObjectURL(url)); };
  }, [jobs]);
  const items = jobs ? results : examples;
  const assetUrl = (item: Preview) => jobs ? item.src : '/studio-preview/' + item.src;
  const { locale } = useI18n();
  const [selected, setSelected] = useState(0);
  const [previewOpen, setPreviewOpen] = useState(false);
  const language = locale === 'en' ? 'en' : 'zh';
  const current = items[selected] ?? items[0];

  return (
    <section className="studio-image-examples">
      {current && (
        <div className="studio-example-stage">
          <img className="studio-image-preview" src={assetUrl(current)} alt={current[language]} />
          <div className="studio-example-actions">
            <a href={assetUrl(current)} download aria-label={language === 'en' ? 'Download image' : '下载图片'} title={language === 'en' ? 'Download' : '下载'}>
              <Download size={16} />
            </a>
            <button type="button" onClick={() => setPreviewOpen(true)} aria-label={language === 'en' ? 'Expand image' : '放大查看'} title={language === 'en' ? 'Fullscreen' : '放大查看'}>
              <Maximize2 size={16} />
            </button>
          </div>
          {current[language] && (
            <div className="studio-stage-caption">
              {!jobs && <span className="studio-stage-tag">{language === 'en' ? 'Sample' : '示例'}</span>}
              <span>{current[language]}</span>
            </div>
          )}
        </div>
      )}
      {current && previewOpen && createPortal(
        <HistoryImagePreview
          images={items.map(assetUrl)}
          alt={current[language]}
          initialIndex={items.indexOf(current)}
          onIndexChange={setSelected}
          onClose={() => setPreviewOpen(false)}
        />,
        document.body,
      )}
      <div className="studio-gallery-dock">
        <header>
          <h2>
            {jobs ? <Clock3 size={15} /> : <Sparkles size={15} />}
            <span>{jobs ? (language === 'en' ? 'History' : '历史记录') : (language === 'en' ? 'Featured samples' : '示例作品')}</span>
            {items.length > 0 && <small className="studio-gallery-count">{items.length}</small>}
          </h2>
          {onShowHistory && (
            <button type="button" onClick={onShowHistory}>
              {language === 'en' ? 'All history' : '全部记录'}
              <ChevronRight size={15} />
            </button>
          )}
        </header>
        <div className="studio-example-strip">
          {items.map((example, index) => (
            <button
              key={index}
              type="button"
              aria-label={example[language]}
              aria-pressed={current === example}
              onClick={() => setSelected(index)}
            >
              <img src={assetUrl(example)} alt="" />
            </button>
          ))}
        </div>
      </div>
    </section>
  );
}
