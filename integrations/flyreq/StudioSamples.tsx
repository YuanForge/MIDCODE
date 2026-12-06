import { useState } from 'react';

const samples = [
  ['山间列车', 'Mountain train'],
  ['山谷溪流', 'Valley stream'],
  ['田野列车', 'Country railway'],
];

export function StudioSamples({ english }: { english: boolean }) {
  const [selected, setSelected] = useState(0);
  const media = '/studio-preview/showcase/';
  return <div className="studio-showcase">
    <video key={selected} controls playsInline preload="metadata" poster={media + selected + '.webp'} src={media + selected + '.mp4'} />
    <div className="studio-caption"><b>{samples[selected][english ? 1 : 0]}</b><small>{english ? 'Sample' : '示例'}</small></div>
    <div className="studio-history"><h2>{english ? 'Sample videos' : '示例视频'}</h2>
      <div className="studio-filmstrip">{samples.map((name, i) => <button type="button" key={i}
        aria-pressed={selected === i} aria-label={name[english ? 1 : 0]} onClick={() => setSelected(i)}>
        <img src={media + i + '.webp'} alt="" />
      </button>)}</div>
    </div>
  </div>;
}
