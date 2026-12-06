import { ImagePlus, TextCursorInput, Images, Film } from 'lucide-react';
import { useI18n } from '@/components/LanguageProvider';

export function StudioGifNavigation() {
  const { locale } = useI18n();
  const english = locale === 'en';
  return <nav className="studio-gif-navigation" aria-label={english ? 'Animation tools' : '动图工具'}>
    <a href="#studio-gif-reference"><ImagePlus />{english ? 'Reference images' : '参考图'}</a>
    <a href="#studio-gif-prompt"><TextCursorInput />{english ? 'Prompt' : '提示词'}</a>
    <a href="#studio-gif-frames"><Images />{english ? 'Frames' : '动画分镜'}</a>
    <a href="#studio-gif-review"><Film />{english ? 'Review and export' : '审查与导出'}</a>
  </nav>;
}
