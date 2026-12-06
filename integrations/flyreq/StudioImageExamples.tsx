import { useState } from 'react';
import { useI18n } from '@/components/LanguageProvider';

const examples = [
  { src: 'forest-cabin.webp', zh: '林间小屋', en: 'Forest cabin' },
  { src: 'image-examples/alpine-sunset.webp', zh: '湖畔日落', en: 'Alpine sunset' },
  { src: 'image-examples/mountain-lake.webp', zh: '雪山湖泊', en: 'Mountain lake' },
];

export function StudioImageExamples() {
  const { locale } = useI18n();
  const [selected, setSelected] = useState(0);
  const language = locale === 'en' ? 'en' : 'zh';
  const current = examples[selected];
  return <section className="studio-image-examples">
    <img className="studio-image-preview" src={'/studio-preview/' + current.src} alt={current[language]} />
    <h2>{language === 'en' ? 'Example images' : '示例图片'}</h2>
    <div className="studio-example-strip">{examples.map((example, index) =>
      <button key={example.src} type="button" aria-label={example[language]} aria-pressed={selected === index} onClick={() => setSelected(index)}>
        <img src={'/studio-preview/' + example.src} alt="" />
      </button>)}</div>
  </section>;
}
