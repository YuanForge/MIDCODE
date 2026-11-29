import { useState } from 'react'
import { Link } from 'react-router-dom'
import { MarkdownDocument } from '@/components/shared/MarkdownDocument'
import { PageHeader } from '@/components/shared/PageHeader'
import { useSiteSettings } from '@/hooks/use-site-settings'

const illustrations = import.meta.glob<string>('./tutorial-images/*.webp', { eager: true, import: 'default' })

function Step({ picture, title, children }: { picture: string; title: string; children: React.ReactNode }) {
  return <section className="glass grid overflow-hidden md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
    <img className="h-full w-full object-contain bg-[#faf9f5]" src={illustrations[`./tutorial-images/${picture}.webp`]} alt="" />
    <div className="min-w-0 space-y-4 p-5 md:p-8">
      <h2 className="text-xl font-semibold">{title}</h2>
      {children}
    </div>
  </section>
}

const link = 'font-medium text-primary underline underline-offset-4'
const list = 'list-decimal space-y-2 pl-5 leading-relaxed'

export function UserTutorialPage() {
  const [manual, setManual] = useState(false)
  const { settings } = useSiteSettings()
  return <>
    <PageHeader title="新手教程" description="从创建第一把密钥，到在自己的客户端收到第一条回复。" />
    <div className="mx-auto grid w-full max-w-4xl gap-5">
      <Step title="1 · 为你的模型创建密钥" picture="key">
        <ol className={list}>
          <li>登录后到<Link className={link} to="/billing">积分充值</Link>查看可用积分。调用模型会消耗积分。</li>
          <li>打开<Link className={link} to="/keys">API 密钥</Link>，点「新建密钥」，名称可以填「我的 Codex」。</li>
          <li>选择包含目标模型的分组，再点「创建」。第一次选一组就够了。看到「密钥已创建」后，把完整密钥保存在密码管理器里。</li>
        </ol>
      </Step>
      <section aria-label="选择接入方式" className="space-y-3">
        <div className="flex flex-wrap gap-2">
          {['用 CC Switch 导入', '手动填写配置'].map((label, index) => <button key={label} type="button" aria-pressed={manual === Boolean(index)} onClick={() => setManual(Boolean(index))} className="rounded-full border px-4 py-2 text-sm aria-pressed:bg-primary aria-pressed:text-primary-foreground">{label}</button>)}
        </div>
        {manual ? <Step title="2 · 填好客户端里的三个字段" picture="fields">
          <div className="space-y-2 rounded-xl border p-4">
            <a className={link} href="/templates/codex/config.toml" download="config.toml">下载 Codex CLI 基础模板（config.toml）</a>
            <ol className={list}>
              <li>将文件放到用户目录的 <code>.codex</code> 文件夹。Windows 可在资源管理器地址栏输入 <code>%USERPROFILE%\.codex</code>。已有配置时，合并模板里的字段。</li>
              <li>模板默认使用 <code>gpt-6.2-sol</code>。如使用其他 Responses 模型，请将 <code>model</code> 改为密钥分组支持的模型 ID。</li>
              <li>在 PowerShell 运行下面两行，按提示粘贴你的 MidCode 密钥，在同一窗口启动 Codex。</li>
            </ol>
            <pre className="overflow-x-auto rounded-lg bg-muted p-3 text-xs"><code>{'$env:MIDCODE_API_KEY = [System.Net.NetworkCredential]::new("", (Read-Host "MidCode API Key" -AsSecureString)).Password\ncodex'}</code></pre>
          </div>
          <p>打开客户端的供应商设置，选择与模型相符的协议。</p>
          <dl className="space-y-2 text-sm leading-relaxed">
            <dt className="font-semibold">API 地址（Base URL）</dt>
            <dd>OpenAI 兼容客户端或 Codex 填 <code>https://midcode.cc/v1</code>。Claude Code 填 <code>https://midcode.cc</code>。</dd>
            <dt className="font-semibold">API Key</dt><dd>粘贴第一步复制的完整密钥。</dd>
            <dt className="font-semibold">模型（Model ID）</dt><dd>从<Link to="/models" className={link}>模型列表</Link>复制密钥分组支持的模型 ID，粘贴后保存。</dd>
          </dl>
        </Step> : <Step title="2 · 把密钥导入 Codex 或 Claude Code" picture="import">
          <ol className={list}>
            <li>在使用客户端的电脑上装好 Codex 或 Claude Code，再安装 <a className={link} href="https://github.com/farion1231/cc-switch/releases">CC Switch</a>。下方详细指南里有客户端安装入口。</li>
            <li>在「API 密钥」找到刚建的那一行，点右侧「CC Switch」。选择客户端和分组支持的模型。</li>
            <li>点「打开 CC Switch 导入」，允许浏览器打开应用。在 CC Switch 确认导入并启用 MidCode，然后重新打开客户端。</li>
          </ol>
        </Step>}
      </section>
      <Step title="3 · 发一条消息，确认接入成功" picture="verify">
        <ol className={list}>
          <li>在刚配置的客户端里新建对话，发送「请只回复 OK」。</li>
          <li>收到回复后，打开<Link className={link} to="/llm-logs">调用日志</Link>，核对时间、模型和成功状态。</li>
        </ol>
        <p className="text-sm text-muted-foreground">出现 401 时，检查密钥是否完整、已启用。提示模型不可用时，核对模型 ID 和密钥的模型分组。</p>
      </Step>
      {settings.tutorialMarkdown.trim() && <details className="glass p-5">
        <summary className="cursor-pointer font-semibold">详细指南 · 安装、命令行配置与故障排查</summary>
        <div className="mt-5"><MarkdownDocument content={settings.tutorialMarkdown} showHeadingNav panel /></div>
      </details>}
    </div>
  </>
}
