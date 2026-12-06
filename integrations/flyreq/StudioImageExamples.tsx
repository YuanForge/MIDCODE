import { getImageSrc, getStoredJobDisplayPrompt, type StoredJob } from '@/lib/job-store';
import { resolveStoredImageRef } from '@/lib/image-downloader';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { ChevronRight, Clock3, Download, Maximize2 } from 'lucide-react';
import { HistoryImagePreview } from '@/components/workspace/results/HistoryImagePreview';
import { useI18n } from '@/components/LanguageProvider';

const examples = [
  { src: 'forest-cabin.webp', zh: '林间小屋', en: 'Forest cabin' },
  { src: 'image-examples/alpine-sunset.webp', zh: '湖畔日落', en: 'Alpine sunset' },
  { src: 'image-examples/mountain-lake.webp', zh: '雪山湖泊', en: 'Mountain lake' },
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
    ).slice(0, 7);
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
  const gallery = <section className="studio-image-examples">
    {current && <div className="studio-example-stage">
      <img className="studio-image-preview" src={assetUrl(current)} alt={current[language]} />
      <div className="studio-example-actions">
        <a href={assetUrl(current)} download aria-label={language === 'en' ? 'Download example image' : '下载示例图片'}><Download size={18}/></a>
        <button type="button" onClick={() => setPreviewOpen(true)} aria-label={language === 'en' ? 'Expand example image' : '放大示例图片'}><Maximize2 size={18}/></button>
      </div>
    </div>}
    {current && previewOpen && createPortal(<HistoryImagePreview images={items.map(assetUrl)}
      alt={current[language]} initialIndex={items.indexOf(current)} onIndexChange={setSelected} onClose={() => setPreviewOpen(false)} />, document.body)}
    {jobs && <header><h2><Clock3 size={17}/>{jobs ? (language === 'en' ? 'History' : '历史记录') : (language === 'en' ? 'Example images' : '示例图片')}</h2>
      {onShowHistory && <button type="button" onClick={onShowHistory}>{language === 'en' ? 'All history' : '全部记录'}<ChevronRight size={16}/></button>}</header>}
    <div className="studio-example-strip">{items.map((example, index) =>
      <button key={index} type="button" aria-label={example[language]} aria-pressed={current === example} onClick={() => setSelected(index)}>
        <img src={assetUrl(example)} alt="" />
      </button>)}</div>
  </section>;
  if (jobs) return gallery;
  return <details className="studio-example-pip" open>
    <summary>{language === 'en' ? 'Example images' : '示例图片'}<ChevronRight size={16} aria-hidden="true" /></summary>
    {gallery}
  </details>;
}
