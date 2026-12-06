import { useState } from 'react';
import { createPortal } from 'react-dom';
import { Download, Maximize2 } from 'lucide-react';
import { HistoryImagePreview } from '@/components/workspace/results/HistoryImagePreview';
import { useI18n } from '@/components/LanguageProvider';

const examples = [
  { src: 'forest-cabin.webp', zh: '林间小屋', en: 'Forest cabin' },
  { src: 'image-examples/alpine-sunset.webp', zh: '湖畔日落', en: 'Alpine sunset' },
  { src: 'image-examples/mountain-lake.webp', zh: '雪山湖泊', en: 'Mountain lake' },
];

export function StudioImageExamples() {
  const { locale } = useI18n();
  const [selected, setSelected] = useState(0);
  const [previewOpen, setPreviewOpen] = useState(false);
  const language = locale === 'en' ? 'en' : 'zh';
  const current = examples[selected];
  return <section className="studio-image-examples">
    <div className="studio-example-stage">
      <img className="studio-image-preview" src={'/studio-preview/' + current.src} alt={current[language]} />
      <div className="studio-example-actions">
        <a href={'/studio-preview/' + current.src} download aria-label={language === 'en' ? 'Download example image' : '下载示例图片'}><Download size={18}/></a>
        <button type="button" onClick={() => setPreviewOpen(true)} aria-label={language === 'en' ? 'Expand example image' : '放大示例图片'}><Maximize2 size={18}/></button>
      </div>
    </div>
    {previewOpen && createPortal(<HistoryImagePreview images={examples.map(item => '/studio-preview/' + item.src)}
      alt={current[language]} initialIndex={selected} onIndexChange={setSelected} onClose={() => setPreviewOpen(false)} />, document.body)}
    <h2>{language === 'en' ? 'Example images' : '示例图片'}</h2>
    <div className="studio-example-strip">{examples.map((example, index) =>
      <button key={example.src} type="button" aria-label={example[language]} aria-pressed={selected === index} onClick={() => setSelected(index)}>
        <img src={'/studio-preview/' + example.src} alt="" />
      </button>)}</div>
  </section>;
}
