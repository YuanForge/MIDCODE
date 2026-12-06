import { useEffect, useState } from 'react';
import { Pause, Play } from 'lucide-react';
import { useI18n } from '@/components/LanguageProvider';

export function StudioGifPlayer({ gridUrl, delay }: { gridUrl: string | null; delay: number }) {
  const { locale } = useI18n();
  const en = locale === 'en';
  const [frame, setFrame] = useState(0);
  const [playing, setPlaying] = useState(false);
  useEffect(() => {
    if (!playing) return;
    const timer = window.setInterval(() => setFrame(current => (current + 1) % 12), delay);
    return () => window.clearInterval(timer);
  }, [playing, delay]);
  const label = playing ? (en ? 'Pause' : '暂停') : (en ? 'Play' : '播放');
  return <section className="studio-gif-player" aria-label={gridUrl ? (en ? 'Animation preview' : '动画预览') : (en ? 'Example animation' : '示例动画')}>
    <div className="studio-gif-screen">
      <div className={gridUrl ? 'studio-gif-cell' : 'studio-gif-cell example'}>
        <img src={gridUrl || '/studio-preview/image-examples/kitten-sequence.webp'}
          alt={en ? `Preview frame ${frame + 1}` : `预览第 ${frame + 1} 帧`}
          style={{ left: `-${frame % 4 * 100}%`, top: `-${Math.floor(frame / 4) * 100}%` }} />
      </div>
    </div>
    <div className="studio-gif-transport">
      <button type="button" aria-label={label} onClick={() => setPlaying(value => !value)}>
        {playing ? <Pause size={16} /> : <Play size={16} />}
      </button>
      <input type="range" min={0} max={11} step={1} value={frame} aria-label={en ? 'Preview frame' : '预览帧'}
        onChange={event => { setPlaying(false); setFrame(Number(event.target.value)); }} />
      <output>{frame + 1} / 12</output>
    </div>
    {!gridUrl && <a className="studio-gif-download" download="midcode-example.gif" href="/studio-preview/image-examples/kitten-sequence.gif">
      {en ? 'Download example GIF' : '下载示例 GIF'}
    </a>}
  </section>;
}
