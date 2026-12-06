import { useEffect, useRef, useState } from 'react';
import { Box, ChevronDown, Dices, Grid2X2, Image, SquarePlay, Settings, Wallpaper } from 'lucide-react';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { Arrow } from '@radix-ui/react-popover';
import { ThemeToggle } from '@/components/ThemeToggle';
import { LanguageToggle } from '@/components/LanguageToggle';
import { useI18n } from '@/components/LanguageProvider';

type MoreTab = 'reverse-prompt' | 'gif' | 'agent';
interface Props {
  selectTab: (tab: MoreTab) => void;
  openPhoto: () => void;
  openWallpaper: () => void;
  openGallery?: () => void;
  openSettings: () => void;
  queue: string;
}
export function StudioMore({ selectTab, openPhoto, openWallpaper, openGallery, openSettings, queue }: Props) {
  const { t, locale } = useI18n();
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const [alignOffset, setAlignOffset] = useState(0);
  useEffect(() => {
    const button = trigger.current;
    if (!button) return;
    const observer = new ResizeObserver(() => {
      // The reference places the trigger's left edge 1.8 trigger widths into the panel.
      setAlignOffset(-Math.round(button.getBoundingClientRect().width * 1.8));
    });
    observer.observe(button);
    return () => observer.disconnect();
  }, []);
  const groups = [
    [{ label: t('tabs.reversePrompt'), icon: Image, run: () => selectTab('reverse-prompt') },
     { label: t('tabs.gif'), icon: SquarePlay, run: () => selectTab('gif') }],
    [{ label: t('tabs.agent'), icon: Box, run: () => selectTab('agent') },
     { label: locale === 'en' ? 'Random image' : '随机图片', icon: Dices, run: openPhoto }],
    [...(openGallery ? [{ label: t('tabs.promptGallery'), icon: Grid2X2, run: openGallery }] : []),
     { label: t('common.settings'), icon: Settings, run: openSettings }],
  ];
  return <Popover open={open} onOpenChange={setOpen}>
    <PopoverTrigger ref={trigger} className="studio-more-trigger"><Grid2X2 className="studio-nav-icon" aria-hidden="true" />{locale === 'en' ? 'More' : '更多'} <ChevronDown size={14}/></PopoverTrigger>
    <PopoverContent align="start" alignOffset={alignOffset} sideOffset={7} collisionPadding={12} className="studio-more-popup" aria-label={locale === 'en' ? 'More tools' : '更多工具'}>
      <Arrow width={24} height={12} className="studio-more-arrow" />
      <div className="studio-more-scroll">
      {groups.map(items => <div className="studio-more-group" key={items[0].label}>{items.map(({ label, icon: Icon, run }) =>
        <div className="studio-more-row" key={label}>
          <button type="button" onClick={() => {setOpen(false); run();}}><Icon size={16}/>{label}</button>
          {run === openPhoto && <button type="button" className="studio-wallpaper-action" aria-label={t('toolbar.randomMono')} title={t('toolbar.randomMono')}
            onClick={() => { setOpen(false); openWallpaper(); }}><Wallpaper size={16}/></button>}
        </div>
      )}</div>)}
      <footer><LanguageToggle/><ThemeToggle/><small>{queue}</small></footer>
      </div>
    </PopoverContent>
  </Popover>;
}
