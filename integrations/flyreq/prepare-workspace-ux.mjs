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
