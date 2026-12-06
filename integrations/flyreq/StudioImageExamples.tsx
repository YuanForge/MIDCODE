import { useState } from 'react';
import { useI18n } from '@/components/LanguageProvider';

const examples = [
  { src: 'forest-cabin.webp', zh: '林间小屋', en: 'Forest cabin' },
  { src: 'showcase/1.webp', zh: '山谷溪流', en: 'Mountain valley' },
  { src: 'showcase/2.webp', zh: '田野列车', en: 'Country railway' },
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
