import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
const root = resolve(process.argv[2]);
async function replace(file, before, after) {
  const path = resolve(root, file), text = (await readFile(path, 'utf8')).replaceAll('\r\n', '\n');
  if (text.split(before).length !== 2) throw Error(`Unexpected source: ${file}`);
  await writeFile(path, text.replace(before, after));
}
await replace('frontend/src/components/workspace/WorkspaceHeader.tsx',
  "import { Button, buttonVariants }", "import { createPortal } from 'react-dom';\nimport { Button, buttonVariants }");
await replace('frontend/src/components/workspace/WorkspaceHeader.tsx',
  '{viewerOpen && (\n        <RandomImageViewer', '{viewerOpen && createPortal(\n        <RandomImageViewer');
await replace('frontend/src/components/workspace/WorkspaceHeader.tsx',
  'canRefresh={!!imageApiUrl}\n        />\n      )}', 'canRefresh={!!imageApiUrl}\n        />, document.body\n      )}');
await replace('frontend/src/components/workspace/WorkspaceModeTabs.tsx',
  'import { Bot, Film,', 'import { ArrowLeft, Bot, Film,');
await replace('frontend/src/components/workspace/WorkspaceModeTabs.tsx',
  '<TabsList className="mt-4', `<a href="/dashboard" aria-label="返回 MIDCODE 工作台" title="返回 MIDCODE 工作台" className={cn('mt-3 flex h-9 shrink-0 items-center gap-2 rounded-lg px-3 text-xs hover:bg-muted focus-visible:ring-2', collapsed && 'lg:justify-center lg:px-0')}>
          <ArrowLeft aria-hidden="true" className="size-4 shrink-0" />
          <span className={labelsHidden}>返回 MIDCODE 工作台</span>
        </a>

        <TabsList className="mt-4`);

await replace('frontend/src/components/workspace/WorkspaceHeader.tsx',
  '  const instanceId = useId();', `  const [failed, setFailed] = useState(false);
  useEffect(() => { setFailed(false); }, [src]);
  useEffect(() => {
    if (!loading) return;
    const timer = window.setTimeout(() => { setFailed(true); onImageError(); }, 15000);
    return () => window.clearTimeout(timer);
  }, [src, loading, onImageError]);
  const instanceId = useId();`);
await replace('frontend/src/components/workspace/WorkspaceHeader.tsx',
  '          onLoad={onImageLoaded}\n          onError={onImageError}',
  '          onLoad={() => { setFailed(false); onImageLoaded(); }}\n          onError={() => { setFailed(true); onImageError(); }}');
await replace('frontend/src/components/workspace/WorkspaceHeader.tsx',
  '        {loading && (', `        {failed && <div role="alert" className="absolute inset-0 flex items-center justify-center p-8 text-center text-muted-foreground">图片来源暂时无法连接，请点击右上角“换一张”重试。</div>}
        {loading && (`);
await replace('frontend/src/components/VideoGenerationWorkspace.tsx',
  '    setModelId(nextModelId);',
  "    localStorage.setItem('midcode-video-channel', nextModelId);\n    setModelId(nextModelId);");
await replace('frontend/src/components/VideoGenerationWorkspace.tsx',
  'const nextChannelId = complete.some(model => model.id === modelId) ? modelId : getDefaultVideoModel(registry)?.id || complete[0]?.id || \'\';',
  `const preferred = localStorage.getItem('midcode-video-channel');
      const nextChannelId = complete.find(model => model.id === preferred)?.id || getDefaultVideoModel(registry)?.id || complete[0]?.id || '';`);
await replace('frontend/src/components/VideoGenerationWorkspace.tsx',
  "window.removeEventListener('flyreq-model-registry-updated', refreshModels);\n  }, [modelId]);",
  "window.removeEventListener('flyreq-model-registry-updated', refreshModels);\n  }, []);");
await replace('frontend/src/components/VideoGenerationWorkspace.tsx',
  "ref={workspaceRef} className={cn('grid", "ref={workspaceRef} data-midcode-video className={cn('grid");
await replace('frontend/src/components/workspace/WorkspaceModeTabs.tsx',
  '<aside', '<aside data-midcode-navigation');
const theme = await readFile(new URL('./workspace-theme.css', import.meta.url), 'utf8');
const stylesheet = resolve(root, 'frontend/src/app/globals.css');
await writeFile(stylesheet, (await readFile(stylesheet, 'utf8')) + '\n' + theme);
const shellFile = 'frontend/src/components/workspace/WorkspaceShell.tsx';
const videoFile = 'frontend/src/components/VideoGenerationWorkspace.tsx';
await replace(shellFile, "import { Tabs, TabsContent }", "import { Image as ImageIcon, SquarePlay, Infinity as CanvasIcon, FolderClosed } from 'lucide-react';\nimport { Tabs, TabsContent }");
await replace(shellFile, 'className="relative min-h-0 flex-1 gap-3 lg:flex-row"', 'className="studio-shell relative min-h-0 flex-1 gap-3"');
await replace(shellFile, '<WorkspaceModeTabs', `<nav className="studio-topbar" aria-label={t('navigation.menu')}>
              <strong>MIDCODE Studio</strong>
              {(['image-generation','video-generation','canvas','assets'] as const).map((value, i) => {
                const Icon = [ImageIcon, SquarePlay, CanvasIcon, FolderClosed][i];
                return (
                <button type="button" key={value} aria-pressed={activeTab === value} onClick={() => setActiveTab(value)}>
                  <Icon className="studio-nav-icon" aria-hidden="true" />{t((['tabs.imageGeneration','tabs.videoGeneration','tabs.canvas','tabs.assets'] as const)[i])}
                </button>
              );})}
              <button type="button" aria-expanded={mobileNavigationOpen} onClick={() => setMobileNavigationOpen(!mobileNavigationOpen)}>{locale === 'en' ? 'More' : '更多'} ⌄</button>
              <a href="/dashboard">← {locale === 'en' ? 'Return to MIDCODE' : '返回 MIDCODE 工作台'}</a>
            </nav>
            <WorkspaceModeTabs`);
await replace('frontend/src/components/workspace/WorkspaceModeTabs.tsx', "<div className={cn('fixed inset-0", "<div data-studio-drawer={mobileOpen ? 'open' : 'closed'} className={cn('fixed inset-0");
await replace(videoFile, '  const [jobs, setJobs]', '  const [previewId, setPreviewId] = useState<string>();\n  const [jobs, setJobs]');
await replace(videoFile, '  const invalidateVideoBlobCache', '  const previewJob = jobs.find(job => job.id === previewId) ?? jobs[0];\n  const invalidateVideoBlobCache');
await replace(videoFile, "<section className={cn('space-y-4'", `<h1 className="studio-video-title">{t('tabs.videoGeneration')}</h1>
      <section data-studio-inspector className={cn('space-y-4'`);
await replace(videoFile, "{t('video.title')}</h2>", "{locale === 'en' ? 'Generation settings' : '生成设置'}</h2>");
await replace(videoFile, "<section className={cn('min-h-80", "<section data-studio-screen className={cn('min-h-80");
await replace(videoFile, '<div className="mb-4 flex items-center justify-between"><h2', '<div className="sr-only"><h2');
await replace(videoFile, '<div className="flex min-h-64 items-center justify-center text-sm text-muted-foreground">{t(\'video.emptyHistory\')}</div>', `<div className="studio-empty-preview"><span>{t('video.emptyHistory')}</span></div>`);
await replace(videoFile, 'jobs.map(job => (\n          <article', '(previewJob ? [previewJob] : []).map(job => (\n          <article');
await replace(videoFile, '        ))}</div>}\n      </section>', `        ))}</div>}
        {jobs.length > 0 && <div className="studio-history">
          <h2>{locale === 'en' ? 'Task history' : '任务记录'}</h2>
          <div className="studio-filmstrip">{jobs.map(job => <button type="button" key={job.id}
            aria-pressed={previewJob?.id === job.id} onClick={() => setPreviewId(job.id)}>
            {job.videoUrl && job.status === 'completed' && <video muted playsInline preload="metadata" src={job.videoUrl} />}
            <span>{job.prompt || job.id}</span>
          </button>)}</div>
        </div>}
      </section>`);
await import('node:fs/promises').then(fs => fs.copyFile(new URL('./studio-preview.webp', import.meta.url), resolve(root, 'frontend/public/studio-preview.webp')));
await replace(videoFile, '<div data-testid="video-parameter-grid"', `<div className="studio-quick-params">
                      {resolutionCapability.visible && <select aria-label={t('video.resolution')} value={activeProtocolResolution} onChange={e => { const value=Number(e.target.value); setResolution(value); setResolutionMode('preset'); updateVideoSizeFromAspectRatio(sizeAspectRatio,value); }}>
                        {Array.from(new Set([...resolutionCapability.values,activeProtocolResolution])).map(v => <option key={v} value={v}>{getVideoResolutionLabel(v)}</option>)}
                      </select>}
                      <select aria-label={t('video.seconds')} value={activeSeconds} onChange={e => {setSeconds(Number(e.target.value));setDurationMode('preset');}}>
                        {Array.from(new Set([...durationOptions,activeSeconds])).map(v => <option key={v} value={v}>{v}{locale === 'en' ? 's' : '秒'}</option>)}
                      </select>
                      {(sizeCapability.visible || protocolProfile.parameters.aspectRatio.visible) && <select aria-label={t('video.aspectRatio')} value={sizeCapability.visible ? sizeAspectRatio : activeAspectRatio} onChange={e => sizeCapability.visible ? updateVideoSizeFromAspectRatio(e.target.value,activeProtocolResolution) : setAspectRatio(e.target.value)}>
                        {(sizeCapability.visible ? sizeAspectRatioOptions : protocolAspectRatioOptions).map(v => <option key={v}>{v}</option>)}
                      </select>}
                    </div>
                    <details className="studio-advanced"><summary>{locale === 'en' ? 'Advanced settings' : '高级设置'}</summary><div data-testid="video-parameter-grid"`);
await replace(videoFile, '</Popover>\n                    </div>\n                  </div>\n                </div>', '</Popover>\n                    </div>\n                  </div>\n                </div></details>');
await replace(videoFile, '<ArrowUp className="size-5" />}</Button>', "<span>{t('video.generate')}</span>}</Button>");
const fs = await import('node:fs/promises');
await fs.cp(new URL('./showcase/', import.meta.url), resolve(root, 'frontend/public/showcase'), { recursive: true });
await fs.copyFile(new URL('./StudioSamples.tsx', import.meta.url), resolve(root, 'frontend/src/components/StudioSamples.tsx'));
await replace(videoFile, "import { useCallback", "import { StudioSamples } from './StudioSamples';\nimport { useCallback");
await replace(videoFile, '<div className="studio-empty-preview"><span>{t(\'video.emptyHistory\')}</span></div>', "<StudioSamples english={locale === 'en'} />");
await replace(videoFile, '<div className="space-y-3 p-3">\n              {job.batchId',
  `<details className="studio-job-info" open={job.status !== 'completed' || undefined}>
              <summary className="studio-caption"><b>{job.prompt || job.modelName}</b>
                {job.status === 'completed' && <small>{locale === 'en' ? 'Completed' : '已完成'}</small>}
              </summary>
              <div className="space-y-3 p-3">
              {job.batchId`);
await replace(videoFile, '            </div>\n          </article>', '            </div></details>\n          </article>');
await replace(videoFile, '<PromptSubmissionShortcutMenu value={submissionShortcut}', '<details className="studio-tools"><summary aria-label={locale === \'en\' ? \'Prompt tools\' : \'提示词工具\'}>•••</summary><div><PromptSubmissionShortcutMenu value={submissionShortcut}');
await replace(videoFile, '<Button type="button" size="icon" onClick={() => void handleSubmit()}', '</div></details><Button type="button" size="icon" onClick={() => void handleSubmit()}');
await fs.copyFile(new URL('./StudioMore.tsx', import.meta.url), resolve(root, 'frontend/src/components/StudioMore.tsx'));
await replace(shellFile, "import { Tabs, TabsContent }", "import { StudioMore } from '@/components/StudioMore';\nimport { PHOTO_RANDOM_URL, MONO_RANDOM_URL } from '@/lib/constants';\nimport { Tabs, TabsContent }");
await replace(shellFile, '<button type="button" aria-expanded={mobileNavigationOpen} onClick={() => setMobileNavigationOpen(!mobileNavigationOpen)}>{locale === \'en\' ? \'More\' : \'更多\'} ⌄</button>',
  `<StudioMore selectTab={setActiveTab} openPhoto={() => headerRef.current?.openRandomImage(PHOTO_RANDOM_URL, t('toolbar.randomPhoto'))}
                openWallpaper={() => headerRef.current?.openRandomImage(MONO_RANDOM_URL, t('toolbar.randomMono'))}
                openGallery={galleryConfig.mode !== '3' ? promptGallery.handlePromptGalleryEntry : undefined}
                openSettings={() => setSettingsOpen(true)}
                queue={queueStatus ? t('queue.capacity', {count: queueStatus.queuedCount ?? 0, max: queueStatus.maxQueueSize ?? 0}) : t('queue.unknown')} />`);

for (const page of ['image-generation', 'video-generation', 'canvas', 'assets', 'reverse-prompt', 'gif', 'prompt-gallery']) {
  await replace(shellFile, '<TabsContent value="' + page + '"', '<TabsContent data-studio-page="' + page + '" value="' + page + '"');
}
await replace(shellFile, '                value="agent"','                data-studio-page="agent" value="agent"');
await fs.copyFile(new URL('./forest-cabin.webp', import.meta.url), resolve(root, 'frontend/public/forest-cabin.webp'));
const historyFile = 'frontend/src/components/workspace/results/HistoryJobList.tsx';
await replace(historyFile, "import { CompletedJobCard }", "import { StudioImageExamples } from '@/components/StudioImageExamples';\nimport { CompletedJobCard }");
await fs.copyFile(new URL('./StudioImageExamples.tsx', import.meta.url), resolve(root, 'frontend/src/components/StudioImageExamples.tsx'));
await replace(historyFile, '{active && jobs.length === 0 ? (', '{active && !hasAnyJobs && jobs.length === 0 && singleColumn && largeThumbnail ? <StudioImageExamples /> : active && jobs.length === 0 ? (');
await replace(historyFile, '  const hasActiveTimers =', '  const [showRecords, setShowRecords] = useState(false);\n  const { locale } = useI18n();\n  const previewHistory = singleColumn && largeThumbnail && active && jobs[0]?.status === "completed" && jobs.some(job => job.status === "completed" && (job.images?.length || job.imageData));\n  const hasActiveTimers =');
await replace(historyFile, '      <JobsHeader', '      {previewHistory && !showRecords ? <StudioImageExamples jobs={jobs} onShowHistory={() => setShowRecords(true)} /> : <>\n      {previewHistory && <button type="button" className="self-start text-sm text-primary" onClick={() => setShowRecords(false)}>{locale === "en" ? "← Image preview" : "← 图片预览"}</button>}\n      <JobsHeader');
await replace(historyFile, '      )}\n    </section>', '      )}\n      </>}\n    </section>');
const settingsFile = 'frontend/src/components/SettingsModal.tsx';
await replace(settingsFile, '<DialogContent className="flex max-h-[92vh]', '<DialogContent data-studio-settings="" className="flex max-h-[92vh]');
await replace(settingsFile, 'v{platformVersion}', "v{platformVersion.replace(/^v/i, '')}");
await replace('frontend/src/components/workspace/WorkspaceHeader.tsx', 'className="fixed inset-0 z-[9999] select-none', 'data-studio-viewer="" className="fixed inset-0 z-[9999] select-none');

const imageWorkbenchFile = 'frontend/src/components/ImageGenerationWorkbench.tsx';
await fs.copyFile(new URL('./StudioReferenceLibrary.tsx', import.meta.url), resolve(root, 'frontend/src/components/StudioReferenceLibrary.tsx'));
await replace(imageWorkbenchFile, 'import { AgentAssetPickerDialog,', "import { StudioReferenceLibrary } from './StudioReferenceLibrary';\nimport { AgentAssetPickerDialog,");
const originalAssetPicker = (await fs.readFile(resolve(root, imageWorkbenchFile), 'utf8')).match(/                <button\s+type="button"\s+onClick=\{\(\) => setAssetPickerOpen\(true\)\}[\s\S]*?<\/button>/)?.[0];
if (!originalAssetPicker) throw Error('Missing image reference picker');
const imageSource = await fs.readFile(resolve(root, imageWorkbenchFile), 'utf8');
const attachments = imageSource.match(/            \{pendingFiles\.length > 0 && \(\n              <div className="px-4 pb-2">[\s\S]*?\n            \)\}/)?.[0];
if (!attachments) throw Error('Missing image reference attachments');
await replace(imageWorkbenchFile, attachments, '            <StudioReferenceLibrary disabled={loading || pendingFiles.length >= maxImages} browse={() => setAssetPickerOpen(true)} select={handleImportAssets} />');
await replace(imageWorkbenchFile, originalAssetPicker, '');
await replace(imageWorkbenchFile, '<div className="flex gap-3">\n                <div\n                  onDrop={handleDrop}', `<h3 className="studio-reference-heading"><CloudUpload size={18}/>{locale === 'en' ? 'Reference images' : '参考图'}</h3>
              <div className="studio-reference-uploads flex gap-3">
                ${attachments.replace('px-4 pb-2', 'studio-reference-attachments')}
                <div
                  onDrop={handleDrop}`);
await replace(imageWorkbenchFile, 'type="file"\n                    accept="image/*"', 'type="file"\n                    aria-label={locale === "en" ? "Upload reference image" : "上传参考图"}\n                    title={t("workbench.uploadHint")}\n                    accept="image/*"');
await replace(imageWorkbenchFile, ": t('workbench.referenceImagesOptional')", ": (locale === 'en' ? 'Upload reference image' : '上传参考图')");
await replace(imageWorkbenchFile, 'const { t } = useI18n();', 'const { t, locale } = useI18n();');
await replace(imageWorkbenchFile, '<Button onClick={handleSubmit} disabled={!canSubmit} size="icon"', '<Button className="studio-image-submit" onClick={handleSubmit} disabled={!canSubmit}');
await replace(imageWorkbenchFile, '{loading ? <Loader2 className="w-5 h-5 animate-spin" /> : <ArrowUp className="w-5 h-5" />}',
  '{loading ? <Loader2 className="size-4 animate-spin" /> : <Sparkles className="size-4" />}<span>{locale === "en" ? "Generate" : "立即生成"}</span>');
await fs.cp(new URL('./image-examples/', import.meta.url), resolve(root, 'frontend/public/image-examples'), { recursive: true });
await replace(settingsFile, "  const [selectedImageModelId,", "  const [modelSection, setModelSection] = useState('imageModels');\n  const [selectedImageModelId,");
const registryGroups = ['imageModels', 'videoModels', 'textModels', 'defaultModels'];
await replace(settingsFile, "{(isDirty || saveState === 'saved') && (", "{(settingsTab === 'models' || isDirty || saveState === 'saved') && (");
await replace(settingsFile, '<div className="flex min-w-0 items-center gap-2 text-sm font-medium">', '<div className="flex min-w-0 items-center gap-2 text-sm font-medium" style={{ visibility: isDirty || saveState === "saved" ? "visible" : "hidden" }}>');
await replace(settingsFile, '{isDirty && (\n              <Button onClick={() => persistRegistry()}', '{(settingsTab === "models" || isDirty) && (\n              <Button disabled={!isDirty} onClick={() => persistRegistry()}');
const settingsSource = await fs.readFile(resolve(root, settingsFile), 'utf8');
const presetStart = settingsSource.indexOf('                    <div className="space-y-2">\n                      <label className="text-xs text-muted-foreground">{t(\'settings.builtinPreset\')}');
const presetEnd = settingsSource.indexOf('                    </div>', presetStart) + '                    </div>'.length;
if (presetStart < 0 || presetEnd <= presetStart) throw Error('Missing image preset field');
const presetField = settingsSource.slice(presetStart, presetEnd);
await replace(settingsFile, presetField, '');
const imageLimitLabel = "                      <label className=\"text-xs text-muted-foreground\">{t('settings.maxReferenceImages')}";
const limitIndex = settingsSource.indexOf(imageLimitLabel);
if (limitIndex < 0) throw Error('Missing image reference limit');
await replace(settingsFile, '                    <div className="space-y-2">\n' + imageLimitLabel, presetField + '\n                    <div className="space-y-2">\n' + imageLimitLabel);
for (const key of registryGroups) {
  const video = key === 'videoModels';
  const opening = '<div className="rounded-xl border p-4 space-y-4">';
  const marker = opening + '\n              <div className="flex ' + (video ? 'flex-wrap ' : '') +
    'items-center justify-between gap-3">\n                <div>\n                  ' +
    (video ? '<p className="flex items-center gap-2 font-medium"><Video className="size-4" />' : '<p className="font-medium">') +
    "{t('settings." + key + "')}";
  const navigation = key === 'imageModels' ? `<nav className="studio-registry-groups" aria-label={t('settings.modelsTab')}>
              {(['imageModels', 'videoModels', 'textModels', 'defaultModels'] as const).map(group =>
                <button key={group} type="button" aria-pressed={modelSection === group} onClick={() => setModelSection(group)}>
                  {t(('settings.' + group) as 'settings.imageModels' | 'settings.videoModels' | 'settings.textModels' | 'settings.defaultModels')}
                </button>)}
            </nav>
            ` : '';
  await replace(settingsFile, marker, navigation + marker.replace(opening,
    '<div hidden={modelSection !== "' + key + '"} className="studio-registry-group rounded-xl border p-4 space-y-4">'));
}
// Keep each model picker's original selection callback and completeness indicator.
for (const [models, selected] of [['imageModels','selectedImageModel'], ['videoModels','selectedVideoModel'], ['textModels','selectedTextModel']]) {
  const source = await fs.readFile(resolve(root, settingsFile), 'utf8');
  const start = source.indexOf('                <div className="space-y-2">\n                  {' + models + '.map(');
  const end = source.indexOf('\n\n                {' + selected + ' && (', start);
  if (start < 0 || end < 0) throw Error('Missing settings model picker: ' + models);
  const picker = source.slice(start,end);
  await replace(settingsFile, picker, '');
  await replace(settingsFile, '            </nav>\n            <div hidden={modelSection', '              {modelSection === "' + models + '" && (\n' +
    picker.replace('className="space-y-2"', 'className="studio-model-choices"') + '\n              )}\n            </nav>\n            <div hidden={modelSection');
}
await replace(settingsFile, "import {\n  Check,",
  "import {\n  BookOpen,\n  ChevronRight,\n  LibraryBig,\n  ShieldCheck,\n  Check,");
await replace(settingsFile, '<TabsContent value="about" className=', '<TabsContent data-studio-about="" value="about" className=');
await replace(settingsFile, '<TabsContent value="backup" className=', '<TabsContent data-studio-backup="" value="backup" className=');
await replace(settingsFile, '<h3 className="text-lg font-medium">{platformName}', '<h2 className="text-lg font-semibold">{t("settings.aboutTab")}</h2><h3 className="text-lg font-medium">{platformName}');
await replace(settingsFile, '<h3 className="text-lg font-medium">{platformName}', '<h3 className="studio-about-brand"><img src="/studio-preview/icon-192.png" alt="" width={56} height={56} />{platformName}');
for (const [key, icon] of Object.entries({usage: 'BookOpen', dataSources: 'Database', privacy: 'ShieldCheck', references: 'LibraryBig'})) {
  const label = "{t('settings." + key + "')}";
  await replace(settingsFile,
    '<span className="text-[10px] opacity-60 transition-transform group-open:rotate-90">▶</span>\n                  ' + label,
    '<' + icon + ' aria-hidden="true" size={16} />' + label + '<ChevronRight aria-hidden="true" className="studio-about-chevron" size={15} />');
}

const reverseFile = 'frontend/src/components/ReversePromptForm.tsx';
await replace(reverseFile, '<div className="bg-muted/50 border border-border rounded-xl shadow-md">',
  '<div className="studio-reverse-input bg-muted/50 border border-border rounded-xl shadow-md">\n        <h2 className="studio-reverse-heading"><ScanSearch size={18} />图片反推</h2>');
await replace(reverseFile, '                <input\n                  type="file"', `                {pendingFile && <img className="studio-reverse-preview" src={pendingFile.dataUrl} alt="当前参考图" />}
                <input
                  aria-label="选择或替换参考图"
                  type="file"`);
await replace(reverseFile, 'className="flex flex-wrap items-center gap-1.5 px-4 pb-3 pt-1"',
  'className="studio-reverse-controls flex flex-wrap items-center gap-1.5 px-4 pb-3 pt-1"');
await replace(reverseFile, '<Square className="w-4 h-4" />\n                  </Button>', '<Square className="w-4 h-4" /><span>停止反推</span>\n                  </Button>');
await replace(reverseFile, '<ArrowUp className="w-5 h-5" />}', '<ArrowUp className="w-5 h-5" />}<span>开始反推</span>');
await replace(reverseFile, '<div className="flex min-h-60 flex-col', '<div className="studio-reverse-empty flex min-h-60 flex-col');
await replace(reverseFile, "<div\n        className={cn(\n          'whitespace-pre-wrap", "<div\n        tabIndex={inline ? undefined : 0}\n        role={inline ? undefined : 'region'}\n        aria-label={inline ? undefined : title}\n        className={cn(\n          'whitespace-pre-wrap");
const reverseSource = await fs.readFile(resolve(root, reverseFile), 'utf8');
const reverseAttachment = reverseSource.match(/<div className="px-4 pb-2">\s*<AttachmentChips[\s\S]*?\/>\s*<\/div>/)?.[0];
if (!reverseAttachment) throw Error('Missing reverse image actions');
await replace(reverseFile, reverseAttachment, `<details className="studio-reverse-image-actions"><summary aria-label="参考图操作" title="参考图操作">•••</summary>${reverseAttachment}</details>`);
await replace(reverseFile, "<div className={cn(!inline && 'rounded-xl", "<div data-reverse-result={inline ? undefined : ''} className={cn(!inline && 'rounded-xl");
await replace(reverseFile, "{copied ? '已复制' : '复制'}", "{copied ? '已复制' : '复制结果'}");
await replace(reverseFile, '<ScanSearch className="h-7 w-7 text-muted-foreground" />', '<h2 className="studio-reverse-heading"><ScanSearch size={18} />反推结果</h2>');

const assetsFile = 'frontend/src/components/assets/AssetsWorkspace.tsx';
const assetStore = 'frontend/src/lib/asset-store.ts';
for (const kind of ['ImageAsset', 'MediaAsset', 'TextAsset']) {
  await replace(assetStore, 'export interface ' + kind + ' {', 'export interface ' + kind + ' {\n  favorite?: boolean;\n  archived?: boolean;');
}
await replace(assetStore, 'export async function touchAsset(', `export async function changeAssetLibraryState(ids: Iterable<string>, action: 'favorite' | 'archive' | 'restore'): Promise<void> {
  const db = await openAssetsDB();
  if (!db) throw new Error('当前浏览器不支持素材库本地存储');
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(ASSETS_STORE, 'readwrite');
      const store = tx.objectStore(ASSETS_STORE);
      for (const id of ids) {
        const request = store.get(id);
        request.onsuccess = () => {
          const item = request.result as AssetItem | undefined;
          if (!item) { tx.abort(); return; }
          store.put(action === 'favorite' ? { ...item, favorite: !item.favorite } : { ...item, archived: action === 'archive' });
        };
      }
      tx.oncomplete = () => resolve();
      tx.onabort = () => reject(tx.error || new Error('素材不存在'));
    });
  } finally { db.close(); }
}

export async function touchAsset(`);
await replace(assetStore, 'listAssets(kind?: AssetKind)', 'listAssets(kind?: AssetKind, includeArchived = false)');
await replace(assetStore, '      if (!kind) return true;', '      if (asset.archived && !includeArchived) return false;\n      if (!kind) return true;');
await replace(assetStore, '      ...sameSourceAsset,', '      ...sameSourceAsset, archived: false,');
await replace(assetStore, 'const updated = { ...existing, lastUsedAt:', 'const updated = { ...existing, archived: false, lastUsedAt:');
await replace(assetStore, 'const updated: TextAsset = {\n      ...existing,', 'const updated: TextAsset = {\n      ...existing, archived: false,');
await replace(assetsFile, '  FileArchive,', '  Clock, FolderClosed, Star, RotateCcw,\n  FileArchive,');
await replace(assetsFile, '  addImageAsset,', '  changeAssetLibraryState,\n  addImageAsset,');
await replace(assetsFile, 'const [assets, setAssets]', 'const [storedAssets, setAssets]');
await replace(assetsFile, 'await listAssets();', 'await listAssets(undefined, true);');
await replace(assetsFile, '  const [selectedTag,', `  const [collection, setCollection] = useState<'all' | 'recent' | 'favorites' | 'trash'>('all');
  const assets = useMemo(() => storedAssets.filter(asset => !!asset.archived === (collection === 'trash')), [storedAssets, collection]);
  const [selectedTag,`);
await replace(assetsFile, 'assets.filter(asset => matchesAsset', "assets.filter(asset => (collection !== 'favorites' || asset.favorite) && matchesAsset");
await replace(assetsFile, '    if (sort === \'oldest\') {', `
    if (collection === 'recent') return filtered.filter(asset => asset.lastUsedAt).sort((a,b) => b.lastUsedAt! - a.lastUsedAt!);
    if (sort === 'oldest') {`);
await replace(assetsFile, '[assets, debouncedQuery, selectedKind, selectedSource, selectedTag, sort]', '[assets, collection, debouncedQuery, selectedKind, selectedSource, selectedTag, sort]');
await replace(assetsFile, '  const filteredAssets =', `  async function changeFavorite(asset: AssetItem) {
    try { await changeAssetLibraryState([asset.id], asset.archived ? 'restore' : 'favorite'); await reload(); }
    catch (error) { dispatchImageActionToast(error instanceof Error ? error.message : '收藏失败', 'error'); }
  }
  const filteredAssets =`);
await replace(assetsFile, '            const selected = selectedAssetIds.has(asset.id);', `            const selected = selectedAssetIds.has(asset.id);
            const favoriteButton = <button type="button" className="studio-asset-favorite" aria-label={asset.archived ? '还原素材' : asset.favorite ? '取消收藏' : '收藏素材'} aria-pressed={asset.archived ? undefined : !!asset.favorite} onClick={() => void changeFavorite(asset)}>
              {asset.archived ? <RotateCcw size={16}/> : <Star size={16} fill={asset.favorite ? 'currentColor' : 'none'} />}
            </button>;`);
const assetCardSource = await fs.readFile(resolve(root, assetsFile), 'utf8');
const checkboxAnchor = '<label className="absolute left-2 top-2';
if (assetCardSource.split(checkboxAnchor).length !== 4) throw Error('Unexpected asset cards');
await fs.writeFile(resolve(root, assetsFile), assetCardSource.replaceAll(checkboxAnchor, '{favoriteButton}\n                  ' + checkboxAnchor));
await replace(assetsFile, 'await deleteAsset(deleteTarget.id);', "if (deleteTarget.archived) await deleteAsset(deleteTarget.id);\n      else await changeAssetLibraryState([deleteTarget.id], 'archive');");
await replace(assetsFile, "dispatchImageActionToast(t('assets.deletedSingle'),", "dispatchImageActionToast(deleteTarget.archived ? t('assets.deletedSingle') : '已移入回收站',");
await replace(assetsFile, "dispatchImageActionToast(t('assets.deleted', { count: deletedCount }),", "dispatchImageActionToast(collection === 'trash' ? t('assets.deleted', { count: deletedCount }) : '已将 ' + deletedCount + ' 项素材移入回收站',");
await replace(assetsFile, `      for (const asset of assets) {
        if (!idsToDelete.has(asset.id)) continue;
        await deleteAsset(asset.id);
        deletedCount++;
      }`, `      if (collection === 'trash') {
        for (const id of idsToDelete) {
          await deleteAsset(id);
          deletedCount++;
        }
      } else {
        await changeAssetLibraryState(idsToDelete, 'archive');
        deletedCount = idsToDelete.size;
      }`);
await replace(assetsFile, '[assets, bulkDeleting, reload, selectedAssetIds, t]', '[collection, bulkDeleting, reload, selectedAssetIds, t]');
await replace(assetsFile, "title={t('assets.deleteConfirmTitle')}", "title={deleteTarget.archived ? '永久删除素材' : '移入回收站'}");
await replace(assetsFile, "message={t('assets.deleteConfirm',", "message={deleteTarget.archived ? t('assets.deleteConfirm',");
await replace(assetsFile, "deleteTarget.name })}", "deleteTarget.name }) : '移入后可以从回收站还原。'}");
await replace(assetsFile, "title={t('assets.deleteSelectedTitle')}", "title={collection === 'trash' ? '永久删除所选素材' : '将所选素材移入回收站'}");
await replace(assetsFile, "message={t('assets.deleteSelectedConfirm', { count: selectedCount })}", "message={collection === 'trash' ? t('assets.deleteSelectedConfirm', { count: selectedCount }) : '移入后可以从回收站还原。'}");
await replace(assetsFile, "confirmText={t('assets.delete')}\n          onConfirm={() => void confirmDelete()}", "confirmText={deleteTarget.archived ? '永久删除' : '移入回收站'}\n          onConfirm={() => void confirmDelete()}");
await replace(assetsFile, "confirmText={t('assets.delete')}\n          onConfirm={() => void confirmDeleteSelected()}", "confirmText={collection === 'trash' ? '永久删除' : '移入回收站'}\n          onConfirm={() => void confirmDeleteSelected()}");
await replace(assetsFile, "          'grid items-start gap-3',", "          'grid items-start gap-3',\n          viewSize === 'normal' && 'studio-media-grid',");
await replace(assetsFile, '      className="relative block aspect-square', '      aria-label={asset.name}\n      className="relative block aspect-square');
await replace(assetsFile, '<button ref={elementRef} type="button" onClick={onPreview}', '<button ref={elementRef} type="button" aria-label={asset.name} onClick={onPreview}');
await replace(assetsFile, '      {!isLoaded && thumbUrl && (', '      <ImageIcon aria-hidden="true" className="studio-media-kind" />\n      {!isLoaded && thumbUrl && (');
await replace(assetsFile, '          <Button\n            variant="outline"\n            size="sm"\n            onClick={() => setDeleteSelectedOpen(true)}', '          <Button\n            data-bulk-action=""\n            variant="outline"\n            size="sm"\n            onClick={() => setDeleteSelectedOpen(true)}');
await replace(assetsFile, '            onClick={() => void downloadSelectedAssets()}', '            data-bulk-action=""\n            onClick={() => void downloadSelectedAssets()}');
const assetSection = '<section className={cn(\'min-w-0 space-y-4 overflow-hidden\', wideMode && \'xl:flex xl:h-full xl:min-h-0 xl:flex-col\')}>';
// Place the existing tag controls in the filter bar, keeping the grid at the same height for tagged assets.
const assetSourceWithTags = await fs.readFile(resolve(root, assetsFile), 'utf8');
const tagStart = assetSourceWithTags.indexOf('        {allTags.length > 0 && (');
const tagEnd = assetSourceWithTags.indexOf('\n        )}', tagStart);
if (tagStart < 0 || tagEnd < 0) throw Error('Missing asset tag filters');
const assetTags = assetSourceWithTags.slice(tagStart, tagEnd + '\n        )}'.length);
await replace(assetsFile, assetTags, '');
await replace(assetsFile, '          <Popover open={sortPopoverOpen}', `          {allTags.length > 0 && <Popover>
            <PopoverTrigger asChild><Button variant="outline" size="sm">{selectedTag || t('assets.allTags')}<ChevronDown size={14} /></Button></PopoverTrigger>
            <PopoverContent align="start" className="studio-media-tags">${assetTags}</PopoverContent>
          </Popover>}
          <Popover open={sortPopoverOpen}`);
const assetSelection = `      {visibleAssets.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Button variant="outline" size="sm" onClick={toggleSelectVisible} className="gap-1.5">
            <Check className="h-3.5 w-3.5" />
            {allVisibleSelected ? t('assets.clearPageSelection') : t('assets.selectPage')}
          </Button>
          <span className="text-xs text-muted-foreground">
            {t('assets.selectedCount', { count: selectedCount })}
          </span>
        </div>
      )}`;
await replace(assetsFile, assetSelection, '');
await replace(assetsFile, '          <div className="flex flex-wrap items-center gap-3">\n            <p className="text-xs text-muted-foreground">{t(\'assets.count\'', `          <Popover>
            <PopoverTrigger asChild><Button variant="ghost" size="icon-sm" aria-label={t('assets.selectPage')}><Check /></Button></PopoverTrigger>
            <PopoverContent align="start" className="grid gap-3">
            <p className="text-xs text-muted-foreground">{t('assets.count'`);
await replace(assetsFile, '            <StorageEstimate totalBytes={totalBytes} />\n          </div>', '            <StorageEstimate totalBytes={totalBytes} />\n' + assetSelection + '\n            </PopoverContent>\n          </Popover>');
await replace(assetsFile, assetSection, `<div className="studio-assets-layout">
      <nav className="studio-asset-types" aria-label={t('assets.title')}>
        {([{kind:'all',label:t('assets.title'),Icon:FolderClosed},{kind:'recent',label:'最近使用',Icon:Clock},{kind:'favorites',label:'我的收藏',Icon:Star},{kind:'trash',label:'回收站',Icon:Trash2}] as const).map(({ kind, label, Icon }) =>
          <button type="button" key={kind} aria-pressed={collection === kind} onClick={() => {setCollection(kind); setSelectedAssetIds(new Set()); setVisibleCount(PAGE_SIZE);}}>
            <Icon size={16} />{label}
          </button>)}
      </nav>
      ` + assetSection);
await replace(assetsFile, '    </section>\n  );\n}', '    </section></div>\n  );\n}');
await replace(assetsFile, "  const selectedKindLabel = selectedKind === 'video' ? t('assets.video') : selectedKind === 'audio' ? t('assets.audio') : selectedKind === 'image' ? t('assets.image') : selectedKind === 'text' ? t('assets.prompt') : t('assets.allTypes');", `  const assetKinds = [
    { kind: '', label: t('assets.allTypes'), Icon: Grid3X3 },
    { kind: 'image', label: t('assets.image'), Icon: ImageIcon },
    { kind: 'video', label: t('assets.video'), Icon: FileVideo },
    { kind: 'audio', label: t('assets.audio'), Icon: FileAudio },
    { kind: 'text', label: t('assets.prompt'), Icon: FileText },
  ];
  const selectedKindLabel = (assetKinds.find(option => option.kind === selectedKind) ?? assetKinds[0]).label;`);
await replace(assetsFile, "{['', 'image', 'video', 'audio', 'text'].map(kind => (", "{assetKinds.map(({ kind, label }) => (");
await replace(assetsFile, "{kind === '' ? t('assets.allTypes') : kind === 'image' ? t('assets.image') : kind === 'video' ? t('assets.video') : kind === 'audio' ? t('assets.audio') : t('assets.prompt')}", '{label}');

const canvasRoot = 'frontend/src/components/canvas/';
await replace(canvasRoot + 'components/canvas-toolbar.tsx', '      data-canvas-no-zoom', '      data-studio-canvas-tools="" data-canvas-no-zoom');
await replace(canvasRoot + 'components/canvas-zoom-controls.tsx', 'className="absolute bottom-5 left-5 z-50"', 'data-studio-canvas-zoom="" className="absolute bottom-5 left-5 z-50"');
await replace(canvasRoot + 'components/canvas-mini-map.tsx', 'className="absolute bottom-24 left-6 z-50', 'data-studio-canvas-map="" className="absolute bottom-24 left-6 z-50');
const canvasList = canvasRoot + 'CanvasWorkspace.tsx';
await fs.copyFile(new URL('./CanvasWorkspace.tsx', import.meta.url), resolve(root, canvasList));
await fs.copyFile(new URL('./CanvasThumbnail.tsx', import.meta.url), resolve(root, canvasRoot + 'components/canvas-thumbnail.tsx'));
const canvasStore = canvasRoot + 'stores/use-canvas-store.ts';
await replace(canvasStore, '  updatedAt: string;', '  archived?: boolean;\n  tag?: string;\n  updatedAt: string;');
await replace(canvasStore, '  replaceProjects: (projects: CanvasProject[])', '  setLibraryFields: (id: string, fields: Pick<CanvasProject, "archived" | "tag">) => void;\n  replaceProjects: (projects: CanvasProject[])');
await replace(canvasStore, '      replaceProjects: (projects)', `      setLibraryFields: (id, fields) => set(state => ({
        projects: state.projects.map(project => project.id === id ? { ...project, ...fields } : project),
      })),
      replaceProjects: (projects)`);
await replace(canvasStore, '          createdAt: source.createdAt', '          tag: typeof source.tag === "string" ? source.tag : undefined,\n          favorite: source.favorite === true,\n          createdAt: source.createdAt');
await replace(canvasStore, '  createdAt: string;', '  createdAt: string;\n  favorite?: boolean;\n  lastOpenedAt?: string;');
await replace(canvasStore, '  renameProject: (id: string', '  markOpened: (id: string) => void;\n  toggleFavorite: (id: string) => void;\n  renameProject: (id: string');
await replace(canvasStore, '      renameProject: (id, title)', `      markOpened: (id) => set(state => ({
        projects: state.projects.map(project => project.id === id ? { ...project, lastOpenedAt: new Date().toISOString() } : project),
      })),
      toggleFavorite: (id) => set(state => ({
        projects: state.projects.map(project => project.id === id ? { ...project, favorite: !project.favorite } : project),
      })),
      renameProject: (id, title)`);
const galleryFile = 'frontend/src/components/PromptGallery.tsx';
await fs.copyFile(new URL('./StudioGalleryExamples.ts', import.meta.url), resolve(root, 'frontend/src/lib/studio-gallery-examples.ts'));
await replace(galleryFile, "import { Badge } from '@/components/ui/badge';", "import { studioGalleryExamples } from '@/lib/studio-gallery-examples';");
await replace(galleryFile, 'useState<PromptWithKey[]>([])', 'useState<PromptWithKey[]>(studioGalleryExamples)');
await replace(galleryFile, 'setAllPrompts(result.prompts);', 'setAllPrompts([...studioGalleryExamples, ...result.prompts]);');
await replace(galleryFile, 'if (loading) {', 'if (loading && !allPrompts.length) {');
await replace(galleryFile, 'if (error) {', 'if (error && !allPrompts.length) {');
await replace(galleryFile, '<Badge\n                key={category}', '<button type="button"\n                key={category}');
await replace(galleryFile, "variant={selectedCategory === category ? 'default' : 'secondary'}", 'aria-pressed={selectedCategory === category}');
await replace(galleryFile, 'className="cursor-pointer px-3 py-1 transition-colors hover:bg-primary/80"', 'className="studio-gallery-category"');
await replace(galleryFile, '</Badge>', '</button>');
await replace(galleryFile, '<div className={`grid grid-cols-1 gap-4', '<div className={`studio-gallery-grid grid grid-cols-1 gap-4');

const gifWorkspace = 'frontend/src/components/GifGenerationWorkspace.tsx';
await fs.copyFile(new URL('./StudioGifFrames.tsx', import.meta.url), resolve(root, 'frontend/src/components/gif/StudioGifFrames.tsx'));
await replace(gifWorkspace, "import { GifReviewPanel }", "import { StudioGifFrames } from '@/components/gif/StudioGifFrames';\nimport { GifReviewPanel }");
await replace(gifWorkspace, '        <GifParametersPanel', '        <div className="studio-gif-editor">\n        <GifParametersPanel');
await replace(gifWorkspace, '        <GifReviewPanel', '        <StudioGifFrames gridUrl={workflow.gridImageUrl} />\n        </div>\n        <GifReviewPanel');

const gifReview = 'frontend/src/components/gif/GifReviewPanel.tsx';
await fs.copyFile(new URL('./StudioGifPlayer.tsx', import.meta.url), resolve(root, 'frontend/src/components/gif/StudioGifPlayer.tsx'));
await replace(gifReview, "import { Slider }", "import { StudioGifPlayer } from './StudioGifPlayer';\nimport { Slider }");
await replace(gifReview, "{props.status === 'idle' && (", "{(props.status === 'idle' || props.gridImageUrl) && <StudioGifPlayer key={props.gridImageUrl ?? 'sample'} gridUrl={props.gridImageUrl} delay={props.gridImageUrl ? props.frameDelayMs : 100} />}\n      {props.status === 'idle' && (");
await replace(gifReview, 'flex min-h-64 flex-col items-center justify-center text-center', 'mt-3 flex flex-col items-center text-center');

const gifParams = 'frontend/src/components/gif/GifParametersPanel.tsx';
await fs.copyFile(new URL('./StudioGifNavigation.tsx', import.meta.url), resolve(root, 'frontend/src/components/gif/StudioGifNavigation.tsx'));
await replace(gifWorkspace, "import { StudioGifFrames }", "import { StudioGifNavigation } from '@/components/gif/StudioGifNavigation';\nimport { StudioGifFrames }");
await replace(gifWorkspace, '<div className="studio-gif-editor">', '<StudioGifNavigation />\n        <div className="studio-gif-editor">');
await replace(gifParams, 'type="file"', 'id="studio-gif-reference" type="file"');
await replace(gifParams, '<Textarea', '<Textarea id="studio-gif-prompt"');
await replace(gifReview, '<header className=', '<header id="studio-gif-review" tabIndex={-1} className=');

const agentWorkspace = 'frontend/src/components/agent/AgentChatWorkspace.tsx';
await replace(agentWorkspace, '<div className="border-t border-border p-3 pt-2">', '<div className="studio-agent-composer border-t border-border p-3 pt-2">');
await replace(agentWorkspace, "'flex items-center gap-2 rounded-xl border bg-background px-2 py-1.5 transition-colors'", "'studio-agent-entry flex items-center gap-2 rounded-xl border bg-background px-2 py-1.5 transition-colors'");
await replace(agentWorkspace, '<div className="mt-2 flex flex-wrap items-center gap-1.5">', '<div className="studio-agent-tools mt-2 flex flex-wrap items-center gap-1.5">');
await replace(agentWorkspace, 'title={t(\'agentWorkspace.send\')}', 'data-agent-send="" title={t(\'agentWorkspace.send\')}');
await replace(agentWorkspace, '<ArrowUp className="h-4 w-4" />', '<ArrowUp className="h-4 w-4" /><span className="studio-agent-send-label">{t(\'agentWorkspace.send\')}</span>');

const messageBubble = 'frontend/src/components/agent/AgentMessageBubble.tsx';
await fs.copyFile(new URL('./StudioAgentExample.tsx', import.meta.url), resolve(root, 'frontend/src/components/agent/StudioAgentExample.tsx'));
await replace(agentWorkspace, "import { MemoizedAgentMessageBubble }", "import { StudioAgentExample } from './StudioAgentExample';\nimport { MemoizedAgentMessageBubble }");
await replace(agentWorkspace, 'className="flex-1 space-y-4 overflow-y-auto px-4 py-4"', 'className="studio-agent-messages flex-1 space-y-4 overflow-y-auto px-4 py-4"');
await replace(agentWorkspace, `          <div className="flex h-full flex-col items-center justify-center gap-2 text-center text-muted-foreground">
            <Sparkles className="h-8 w-8 opacity-40" />
            <p className="text-sm">{t('agentWorkspace.emptyTitle')}</p>
            <p className="text-xs opacity-70">{t('agentWorkspace.emptyDescription')}</p>
          </div>`, '          <StudioAgentExample onSelect={handleFiles} />');
await replace(messageBubble, "  Bot,\n", '');
await replace(messageBubble, '<Bot className="h-4 w-4" />', '<img className="studio-agent-avatar" src="/studio-preview/image-examples/agent-avatar.webp" alt="" />');
await replace(messageBubble, "<div className={cn('flex gap-2.5 group/message'", "<div data-agent-role={message.role} className={cn('flex gap-2.5 group/message'");

await replace(settingsFile, '  const [backupProgress, setBackupProgress]', `  const [settingsTab, setSettingsTab] = useState('models');
  useEffect(() => { if (!isOpen) setSettingsTab('models'); }, [isOpen]);
  const [backupProgress, setBackupProgress]`);
await replace(settingsFile, '<Tabs defaultValue="models"', '<Tabs value={settingsTab} onValueChange={value => setSettingsTab(String(value))}');
await replace(settingsFile, '<TabsContent data-studio-backup=""', `{settingsTab === 'backup' && <nav className="studio-backup-nav" aria-label={t('settings.title')}>
            {([
              ['models', t('settings.modelsTab'), ImageIcon],
              ['backup', t('settings.backupTab'), Database],
              ['about', t('settings.aboutTab'), Info],
            ] as const).map(([value, label, Icon]) =>
              <button type="button" key={value} aria-current={settingsTab === value ? 'page' : undefined}
                onClick={() => setSettingsTab(value)}><Icon size={18} />{label}</button>)}
          </nav>}
          <TabsContent data-studio-backup=""`);

await replace(galleryFile, 'import { studioGalleryExamples }', 'import { studioGalleryCategories, studioGalleryExamples }');
await replace(galleryFile, 'useState<string[]>(DEFAULT_CATEGORIES)', 'useState<string[]>(() => [...new Set([...DEFAULT_CATEGORIES, ...studioGalleryCategories])])');
await replace(galleryFile, 'setCategories(result.categories);', 'setCategories([...new Set([...result.categories, ...studioGalleryCategories])]);');
await replace(galleryFile, 'return seededShuffle(baseFilteredPrompts, seed);', `const local = baseFilteredPrompts.filter(prompt => prompt.source === 'MIDCODE Studio');
    const remote = baseFilteredPrompts.filter(prompt => prompt.source !== 'MIDCODE Studio');
    return [...local, ...seededShuffle(remote, seed)];`);

const galleryCard = 'frontend/src/components/prompt-gallery/PromptGallerySubcomponents.tsx';
await replace(galleryCard, '<div className="p-3 space-y-2">', '<div className="studio-gallery-summary p-3 space-y-2">');
await replace(galleryCard, '          onClick={onShowDetail}\n          title={prompt.title}', '          title={prompt.title}');
await replace(galleryCard, '          {prompt.title}\n        </h3>', '          <button type="button" onClick={onShowDetail}>{prompt.title}</button>\n        </h3>');
