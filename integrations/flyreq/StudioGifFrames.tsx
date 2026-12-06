import { useI18n } from '@/components/LanguageProvider';

export function StudioGifFrames({ gridUrl }: { gridUrl?: string | null }) {
  const { locale } = useI18n();
  const english = locale === 'en';
  const title = gridUrl
    ? (english ? 'Animation frames' : '动画分镜')
    : (english ? 'Example frames' : '示例分镜');
  return (
    <figure id="studio-gif-frames" tabIndex={-1} className="studio-gif-frames">
      <figcaption>{title}</figcaption>
      <ol>
        {Array.from({ length: 12 }, (_, frame) => (
          <li key={frame} style={{ aspectRatio: gridUrl ? '1' : '248 / 166' }}>
            <img
              src={gridUrl || '/studio-preview/image-examples/kitten-sequence.webp'}
              alt={english ? `Frame ${frame + 1}` : `第 ${frame + 1} 帧`}
              style={{ left: `-${frame % 4 * 100}%`, top: `-${Math.floor(frame / 4) * 100}%` }}
            />
          </li>
        ))}
      </ol>
    </figure>
  );
}
