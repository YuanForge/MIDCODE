import { useState } from 'react';
import { Bot, ChevronDown, Film, Images, LibraryBig, ScanSearch, Settings, Wallpaper } from 'lucide-react';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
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
  const groups = [
    [{ label: t('tabs.reversePrompt'), icon: ScanSearch, run: () => selectTab('reverse-prompt') },
     { label: t('tabs.gif'), icon: Film, run: () => selectTab('gif') },
     { label: t('tabs.agent'), icon: Bot, run: () => selectTab('agent') }],
    [{ label: t('toolbar.randomPhoto'), icon: Images, run: openPhoto },
     { label: t('toolbar.randomMono'), icon: Wallpaper, run: openWallpaper },
     ...(openGallery ? [{ label: t('tabs.promptGallery'), icon: LibraryBig, run: openGallery }] : [])],
    [{ label: t('common.settings'), icon: Settings, run: openSettings }],
  ];
  return <Popover open={open} onOpenChange={setOpen}>
    <PopoverTrigger className="studio-more-trigger">{locale === 'en' ? 'More' : '更多'} <ChevronDown size={14}/></PopoverTrigger>
    <PopoverContent align="center" sideOffset={7} collisionPadding={12} className="studio-more-popup" aria-label={locale === 'en' ? 'More tools' : '更多工具'}>
      {groups.map(items => <div className="studio-more-group" key={items[0].label}>{items.map(({ label, icon: Icon, run }) =>
        <button type="button" key={label} onClick={() => {setOpen(false); run();}}><Icon size={16}/>{label}</button>
      )}</div>)}
      <footer><span>{queue}</span><ThemeToggle iconOnly/><LanguageToggle iconOnly/></footer>
    </PopoverContent>
  </Popover>;
}
