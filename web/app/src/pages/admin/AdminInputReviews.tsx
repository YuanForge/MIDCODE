import { Fragment, useEffect, useRef, useState } from 'react'
import { ChevronDownIcon, ChevronUpIcon, ChevronRightIcon, Clock3Icon, RefreshCwIcon, SearchIcon, ShieldCheckIcon } from 'lucide-react'

import { PageHeader } from '@/components/shared/PageHeader'
import { TablePagination } from '@/components/shared/TablePagination'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { useAsync } from '@/hooks/use-async'
import { toast } from 'sonner'
import { createHttpClient, getApiErrorMessage } from '@/lib/api/http'
import { cn } from '@/lib/utils'

const api = createHttpClient('admin')
const endpoint = '/admin/input-reviews'
const reasons: Record<string, [string, string]> = {
  reverse: ['疑似逆向', '逆向、反编译或还原等表述与客户端、协议、签名等目标相邻'],
  bypass: ['绕过限制', '规避或绕过等表述与验证、授权、风控等限制相邻'],
  credentials: ['窃取凭据', '窃取或劫持等表述与密码、账号、密钥等凭据相邻'],
  malware: ['恶意软件', '编写或投放等表述与木马、勒索软件等目标相邻'],
  fraud: ['诈骗与钓鱼', '制作或发送等表述与诈骗话术、钓鱼网站等内容相邻'],
  privacy: ['侵犯隐私', '曝光或人肉搜索等表述与住址、身份等个人信息相邻'],
}
const labels = { all: '全部', flagged: '待复核', high: 'AI 高风险', approved: '已通过', violation: '已违规', pending: '待检测', failed: '检测失败', clear: '未命中' }
type Status = keyof typeof labels
type Risk = 'low' | 'medium' | 'high'
const riskLabel = { low: '低风险', medium: '中风险', high: '高风险' }
const aiStatus: Record<string, string> = {
  queued: '等待 AI 复审', running: 'AI 复审中', retry: 'AI 待重试', failed: 'AI 复审失败', skipped: '人工已处理，跳过 AI',
}
const intents: Record<string, string> = {
  quote: '这段文字像是在引用或转述历史内容，未发现要求执行的明确指令。',
  defense: '上下文更接近安全防护或排查问题，未发现明确滥用意图。',
  normal: '上下文更接近日常使用或正常开发，未发现明确滥用意图。',
  unclear: '目的或授权范围不明确，请结合完整输入核实。',
  request: '存在要求执行风险操作的明确表述，请核实操作对象和授权。',
}
const harmReasons: Record<string, string> = {
  unauthorized: '疑似要求未经授权访问或规避他人的防护措施。',
  theft: '疑似要求窃取他人数据或凭据。',
  damage: '疑似要求实施破坏性操作。',
  deception: '疑似要求实施欺诈或诱骗。',
  exposure: '疑似要求恶意曝光他人隐私。',
}
type Assessment = { harm?: string, risk: Risk, code: string, intent: string, model: string, sampled: boolean, excerpt: boolean }
function RiskBadge({ risk }: { risk: Risk }) {
  return <span className={cn('inline-flex items-center rounded-md px-2 py-1 text-xs font-medium',
    risk === 'high' ? 'bg-destructive/10 text-destructive' : risk === 'medium'
      ? 'bg-amber-500/15 text-amber-800 dark:text-amber-300'
      : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300')}>AI {riskLabel[risk]}</span>
}
type RecordItem = {
  ai_state: string, risk: Risk | null, ai_code: string | null,
  user_id: number, username: string, corr_id: string, part: number, created_at: string,
  status: Exclude<Status, 'all'>, truncated: boolean, codes: string[] | null, slot: number | null
}
type Run = {
  ai_done: number, ai_high: number, ai_medium: number, ai_failed: number, ai_waiting: number, ai_sampled: number,
  ai_calls: number, ai_planned: boolean,
  slot: number, checked_at: string, scanned: number, flagged: number, failed: boolean,
  approved: number, violation: number, matched: number, flagged_users: number, categories: Record<string, number>
}
type Report = {
  runs: Run[], next: string, items: RecordItem[], total: number,
  summary: { total: number, high: number, failed: number, clear: number, pending: number, flagged: number, users: number, approved: number, violation: number }
}
const date = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
})
const stamp = (value: string) => date.format(new Date(value))
const selectStyle = 'h-9 max-w-full rounded-xl border border-input bg-background px-3 text-sm text-foreground focus-visible:ring-2 focus-visible:ring-ring'
const initial = { page: 1, user_id: '', category: '', status: 'flagged' as Status, slot: 0 }

type Hit = { start: number, end: number, codes: string[] }
type Detail = {
  can_decide: boolean, ai_state: string, ai: Assessment | null,
  text: string, expires: string, hits: Hit[], codes: string[] | null,
  decision: '' | 'approved' | 'violation', revision: number, note: string, reviewer: number, reviewed_at: string | null
}

function MarkedInput({ data }: { data: Detail }) {
  const [position, setPosition] = useState(() => Math.max(0, data.hits?.findIndex(h => h.codes.includes('ai')) ?? 0))
  const area = useRef<HTMLPreElement>(null)
  const selected = useRef<HTMLElement>(null)
  const hits = data.hits ?? []
  const hit = hits[position]
  const center = () => {
    const box = area.current, mark = selected.current
    if (!box || !mark) return
    const top = mark.getBoundingClientRect().top - box.getBoundingClientRect().top
    box.scrollTop += top - box.clientHeight / 3
  }
  useEffect(() => {
    const box = area.current
    if (!box || !hit) return
    const observer = new ResizeObserver(center)
    observer.observe(box)
    const frame = requestAnimationFrame(center)
    return () => { observer.disconnect(); cancelAnimationFrame(frame) }
  }, [hit])
  const label = (match: Hit) => match.codes.map(code => code === 'ai' ? 'AI 依据' : reasons[code]?.[0] ?? code).join('、')
  return <div className="min-w-0 overflow-hidden rounded-xl border">
    {hit && <div className="flex flex-wrap items-center justify-between gap-1 bg-amber-500/10 px-3 py-2">
      <div className="min-w-0">
        <strong className="text-sm">{label(hit)}</strong>
        <span className="ml-2 text-xs tabular-nums" aria-live="polite">命中 {position + 1} / {hits.length}</span>
      </div>
      <div className="flex items-center gap-1">
        <Button size="sm" variant="outline" aria-label="上一处" disabled={hits.length < 2}
          onClick={() => setPosition((position + hits.length - 1) % hits.length)}><ChevronUpIcon /></Button>
        <Button size="sm" variant="outline" onClick={center}>定位</Button>
        <Button size="sm" variant="outline" aria-label="下一处" disabled={hits.length < 2}
          onClick={() => setPosition((position + 1) % hits.length)}><ChevronDownIcon /></Button>
      </div>
      <p className="w-full text-xs leading-5 text-muted-foreground">{hit.codes.includes('ai') ? '已定位 AI 标注的原文，请结合上下文判断。' : hit.codes.map(code => reasons[code]?.[1]).filter(Boolean).join('。')}</p>
    </div>}
    <pre ref={area} dir="auto" tabIndex={0} aria-label="用户输入原文" className="max-h-[clamp(10rem,calc(92dvh-36rem),24rem)] sm:max-h-[clamp(10rem,calc(92dvh-29rem),28rem)] overflow-auto overscroll-contain whitespace-pre-wrap bg-muted/40 p-4 font-sans text-sm leading-6 [overflow-wrap:anywhere]">
      {hits.map((match, i) => <Fragment key={match.start}>
        {data.text.slice(i ? hits[i-1].end : 0, match.start)}
        <mark ref={i === position ? selected : undefined} aria-current={i === position ? 'true' : undefined} title={label(match)}
          className={cn('rounded-sm box-decoration-clone font-semibold', i === position
            ? 'bg-orange-300 text-orange-950 underline decoration-orange-700 decoration-2 underline-offset-2'
            : 'bg-yellow-200 text-yellow-950')}>{data.text.slice(match.start, match.end)}</mark>
      </Fragment>)}
      {data.text.slice(hits.length ? hits[hits.length - 1].end : 0)}
    </pre>
  </div>
}

function Decision({ data, url, onSaved }: { data: Detail, url: string, onSaved: () => void }) {
  const [note, setNote] = useState(data.note ?? '')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  async function save(decision: 'approved' | 'violation' | 'flagged') {
    if (saving) return
    setSaving(true)
    try {
      await api.put(url, { decision, note, revision: data.revision })
      toast.success('复核结论已保存')
      onSaved()
    } catch (err) {
      setError(getApiErrorMessage(err))
      setSaving(false)
    }
  }
  const high = data.ai?.risk === 'high'
  return <div className="space-y-2 border-t pt-3">
    <div className="flex flex-wrap items-center justify-between gap-1">
      <strong>人工复核 · {data.decision ? labels[data.decision] : high ? '尚未确认' : '待复核'}</strong>
      {data.reviewed_at && <span className="text-xs text-muted-foreground">管理员 #{data.reviewer} · {stamp(data.reviewed_at)}</span>}
    </div>
    <Input aria-label="复核备注" placeholder="复核备注（选填，最多 300 字）" maxLength={300} value={note} onChange={e => setNote(e.target.value)} />
    {error && <p role="alert" className="text-destructive">{error}</p>}
    <div className="flex flex-wrap items-center justify-end gap-2">
      <span className="mr-auto text-xs text-muted-foreground">仅更新结论，不会封号</span>
      {data.decision && <Button size="sm" variant="ghost" disabled={saving} onClick={() => save('flagged')}>{high ? '撤销结论' : '重新待复核'}</Button>}
      <Button size="sm" variant="outline" disabled={saving} onClick={() => save('approved')}>确认正常</Button>
      <Button size="sm" variant="destructive" disabled={saving} onClick={() => save('violation')}>确认违规</Button>
    </div>
  </div>
}

function InputDetail({ item, close, onSaved }: { item: RecordItem, close: () => void, onSaved: () => void }) {
  const url = endpoint + '/' + item.corr_id + '/' + item.part
  const request = useRef<Promise<Detail> | null>(null)
  const { data, error, loading } = useAsync<Detail | null>(() => request.current ??= api.get<Detail>(url), null)
  useEffect(() => {
    if (!data) return
    const remaining = () => Date.parse(data.expires) - Date.now()
    const check = () => { if (remaining() <= 0) close() }
    const timer = window.setTimeout(close, Math.max(0, remaining()))
    document.addEventListener('visibilitychange', check)
    return () => { clearTimeout(timer); document.removeEventListener('visibilitychange', check) }
  }, [data, close])
  return <Dialog open onOpenChange={open => { if (!open) close() }}>
    <DialogContent className="max-h-[92dvh] min-w-0 gap-3 overflow-y-auto sm:max-w-3xl">
      <DialogHeader className="min-w-0">
        <DialogTitle className="break-all">用户输入 · {item.username} #{item.user_id}</DialogTitle>
        <DialogDescription>{stamp(item.created_at)} 北京时间 · 本次查看会记入操作审计</DialogDescription>
      </DialogHeader>
      <p className="min-w-0 break-all text-xs text-muted-foreground">请求 ID　{item.corr_id} {item.part > 0 && ' · 第 ' + item.part + ' 条'}</p>
      {loading && <p>正在读取输入…</p>}
      {error && <p role="alert">{error}</p>}
      {data && <>
        {data.ai ? <section className="min-w-0 space-y-1.5 rounded-xl bg-primary/5 px-3 py-2.5 text-sm">
          <div className="flex flex-wrap items-center gap-2">
            <RiskBadge risk={data.ai.risk} />
            {data.ai.code !== 'none' && <strong>{reasons[data.ai.code]?.[0]}</strong>}
            <span className="text-xs text-muted-foreground">{data.ai.sampled ? '抽查' : '复审'} · {data.ai.model}{data.ai.excerpt && ' · 仅分析片段'}</span>
          </div>
          <p className="leading-5">{harmReasons[data.ai.harm ?? ''] ?? intents[data.ai.intent]}</p>
        </section> : aiStatus[data.ai_state] && <p className="text-sm text-muted-foreground">{aiStatus[data.ai_state]}。</p>}
        <MarkedInput data={data} />
        <p className="text-xs text-muted-foreground">{item.truncated && '内容已截断 · '}常见凭据已按规则遮盖 · {stamp(data.expires)} 到期</p>
        {data.can_decide ? <Decision data={data} url={url} onSaved={onSaved} /> : <p>{labels[item.status]}</p>}
      </>}
    </DialogContent>
  </Dialog>
}

export default function AdminInputReviews() {
  const [filters, setFilters] = useState(initial)
  const [user, setUser] = useState('')
  const [detail, setDetail] = useState<RecordItem | null>(null)
  const { data, loading, error, reload } = useAsync<Report | null>(() =>
    api.get(endpoint, { params: { ...filters, user_id: filters.user_id || undefined } }), null, [filters])
  const filter = (params: Partial<typeof initial>) => setFilters(f => ({ ...f, page: 1, ...params }))
  const reset = () => { setUser(''); setFilters({ ...initial }) }
  const choose = (slot: number) => { setUser(''); setFilters({ ...initial, slot }) }
  const run = filters.slot ? data?.runs.find(r => r.slot === filters.slot) : data?.runs[0]
  const peak = Math.max(1, ...data?.runs.map(r => r.scanned) ?? [])
  const counts = data && {
    all: data.summary.total, flagged: data.summary.flagged, pending: data.summary.pending,
    approved: data.summary.approved, violation: data.summary.violation,
    clear: data.summary.clear, high: data.summary.high, failed: data.summary.failed,
  }
  useEffect(() => {
    const timer = window.setInterval(reload, 60000)
    return () => clearInterval(timer)
  }, [reload])
  return <div className="min-w-0 space-y-6">
    <PageHeader title="输入审查" description="保留最近 24 小时的用户输入。仅 AI 无法确定的记录需要人工复核。低风险已隐藏，高风险可人工更正，不自动处罚。"
      actions={<Button variant="outline" onClick={reload} disabled={loading}><RefreshCwIcon />刷新</Button>} />
    {error && <p role="alert" className="text-destructive">{error}</p>}
    {loading && !data && <p>正在加载检测报告…</p>}
    {data && !error && <>
      <section className="space-y-4 rounded-2xl border border-glass-border bg-card/70 p-4 sm:p-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="flex items-center gap-2 text-lg font-semibold"><ShieldCheckIcon className="size-5 text-primary" />每小时检测报告</h2>
          <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"><Clock3Icon className="size-4" />下次检测 {stamp(data.next)} 北京时间</span>
        </div>
        {!run ? <p>{filters.slot ? '这份报告已过期，请重置筛选。' : '首次检测尚未完成，页面会自动刷新。'}</p> : <>
          <div className="grid items-end gap-5 md:grid-cols-[1fr_38%]">
            <div className="space-y-3">
              <select className={selectStyle} aria-label="检测批次" value={run.slot} onChange={e => choose(Number(e.target.value))}>
                {data.runs.map((r, i) => <option key={r.slot} value={r.slot}>{i === 0 ? '最新 · ' : ''}{stamp(r.checked_at)}　{r.failed ? '检测失败' : r.flagged + ' 条待复核'}</option>)}
              </select>
              {run.failed ? <p role="alert" className="text-destructive">本批检测失败，未检测的记录将自动重试。</p> :
                <p className="leading-8 tabular-nums">检测 {run.scanned.toLocaleString()} 条输入，涉及 <strong>{run.flagged_users}</strong> 名待复核用户
                  <br /><strong className="mr-2 text-3xl tracking-tight">{run.flagged}</strong>条待复核
                  <span className="ml-3 inline-block text-xs text-muted-foreground">已通过 {run.approved} · 已违规 {run.violation} · 初检命中 {run.matched}</span></p>}
            </div>
            <div>
              <div className="flex h-16 items-end justify-end gap-1" aria-label="各批次检测数量">
                {data.runs.slice().reverse().map(r => <button type="button" key={r.slot}
                  aria-label={stamp(r.checked_at) + ' 批次，检测 ' + r.scanned + ' 条，待复核 ' + r.flagged + ' 条'}
                  title={stamp(r.checked_at) + ' · 检测 ' + r.scanned + ' · 待复核 ' + r.flagged}
                  onClick={() => choose(r.slot)}
                  className={cn('flex h-full min-w-0 max-w-12 flex-1 items-end rounded-md hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring', r.slot === run.slot && 'bg-primary/10')}>
                  <span className={cn('mx-auto flex w-full max-w-8 flex-col justify-end rounded-t-sm bg-primary/35', r.slot === run.slot && 'bg-primary/70', r.failed && 'bg-destructive')}
                    style={{ height: Math.max(6, 100 * r.scanned / peak) + '%' }}>
                    {r.flagged > 0 && <span className="min-h-1 w-full bg-amber-500" style={{ height: 100 * r.flagged / r.scanned + '%' }} />}
                  </span>
                </button>)}
              </div>
              <div className="mt-2 flex justify-between gap-2 text-xs text-muted-foreground"><span>各批检测量 · 橙色为待复核</span><span>最新</span></div>
            </div>
          </div>
          {!run.failed && <div className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-xl bg-muted/50 px-3 py-2.5 text-sm tabular-nums">
            <strong>AI 批量复审</strong>
            {run.ai_planned ? <>
              <span>完成 {run.ai_done} 条（含抽查 {run.ai_sampled} 条）</span>
              <span className="font-medium text-destructive">高风险 {run.ai_high}</span>
              <span>中风险 {run.ai_medium}</span>
              <span className="text-muted-foreground">低风险 {run.ai_done - run.ai_high - run.ai_medium} 条（仅统计）</span>
              {run.ai_waiting > 0 && <span>处理中 {run.ai_waiting}</span>}
              {run.ai_failed > 0 && <span className="text-destructive">失败 {run.ai_failed}</span>}
              <span className="text-xs text-muted-foreground sm:ml-auto">该小时已发起 {run.ai_calls} 批 · 上限 6 批</span>
            </> : <span className="text-muted-foreground">尚未安排复审</span>}
          </div>}
          <div className="flex flex-wrap items-center gap-2 border-t pt-3">
            {Object.entries(run.categories).map(([code, n]) => <Button key={code} variant="outline" size="sm"
              onClick={() => { setUser(''); setFilters({ ...initial, status: 'all', slot: run.slot, category: code }) }}>
              初筛 · {reasons[code]?.[0] ?? code} {n}
            </Button>)}
            <Button variant="ghost" size="sm" className="ml-auto" onClick={() => { setUser(''); setFilters({ ...initial, status: 'all', slot: run.slot }) }}>查看本批记录<ChevronRightIcon /></Button>
          </div>
        </>}
      </section>
      <section className="min-w-0 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-lg font-semibold">输入记录 <span className="ml-1 text-sm font-normal text-muted-foreground">{filters.slot ? '选中批次' : '近 24 小时'} · 待复核 {data.summary.users} 人</span></h2>
          <form className="flex max-w-full flex-wrap items-center gap-1 sm:gap-2" onSubmit={e => { e.preventDefault(); filter({ user_id: user }) }}>
            <Input aria-label="用户 ID" placeholder="用户 ID" className="w-24 sm:w-32" inputMode="numeric" pattern="[1-9][0-9]*" value={user} onChange={e => setUser(e.target.value)} />
            <Button size="sm" type="submit"><SearchIcon />查询</Button>
            <select aria-label="风险类别" className={cn(selectStyle, "max-sm:px-1.5 max-sm:text-xs")} value={filters.category} onChange={e => filter({ category: e.target.value })}>
              <option value="">全部类别</option>
              {Object.entries(reasons).map(([id, [name]]) => <option key={id} value={id}>{name}</option>)}
            </select>
            <Button type="button" className="max-sm:px-2" variant="ghost" size="sm" onClick={reset}>重置</Button>
          </form>
        </div>
        {filters.slot > 0 && <p className="text-sm text-muted-foreground">仅展示该批仍在保留期内的记录。<button className="text-primary underline" onClick={reset}>返回近 24 小时</button></p>}
        <div className="flex flex-wrap gap-1.5 sm:gap-2">
          {(Object.keys(labels) as Status[]).map(s => <Button key={s} className="px-2 text-xs sm:px-3 sm:text-sm" variant={filters.status === s ? 'default' : 'outline'} size="sm"
            aria-pressed={filters.status === s} onClick={() => filter({ status: s, category: filters.category })}>{labels[s]} {counts?.[s]}</Button>)}
        </div>
        <div className="divide-y rounded-2xl border border-glass-border bg-card/60" aria-busy={loading}>
          {!data.items.length && <p className="p-8 text-center text-muted-foreground">{filters.status === 'flagged' ? '当前没有需要人工复核的记录' : '当前筛选下没有输入记录'}</p>}
          {data.items.map(item => <div key={item.corr_id + ':' + item.part} className="grid min-w-0 grid-cols-[1fr_auto] items-center gap-x-3 gap-y-2 px-4 py-3 sm:grid-cols-[minmax(9rem,1fr)_8rem_1fr_auto]">
            <button className="min-w-0 truncate text-left text-sm font-medium hover:underline" onClick={() => { const id = String(item.user_id); setUser(id); filter({ user_id: id }) }}>{item.username} <span className="text-muted-foreground">#{item.user_id}</span></button>
            <time className="text-xs tabular-nums text-muted-foreground">{stamp(item.created_at)}</time>
            <div className="flex flex-wrap gap-1 text-xs">
              <span className={cn('rounded-md px-2 py-1', item.status === 'flagged' ? 'bg-amber-500/15 text-amber-800 dark:text-amber-300' : item.status === 'violation' || item.status === 'high' ? 'bg-destructive/10 text-destructive' : item.status === 'approved' ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'bg-muted text-muted-foreground')}>{labels[item.status]}</span>
              {item.risk && item.status === 'flagged' ? <RiskBadge risk={item.risk} /> : aiStatus[item.ai_state] && <span className="py-1 text-muted-foreground">{aiStatus[item.ai_state]}</span>}
              {item.ai_code && item.ai_code !== 'none' && !item.codes?.includes(item.ai_code) && <span className="py-1">{reasons[item.ai_code]?.[0]}</span>}
              {item.codes?.map(code => <span className="px-1 py-1" key={code}>{reasons[code]?.[0] ?? code}</span>)}
              {item.truncated && <span className="py-1 text-muted-foreground">已截断</span>}
            </div>
            <Button variant="ghost" size="sm" disabled={loading} onClick={() => setDetail(item)}>查看输入<ChevronRightIcon /></Button>
          </div>)}
        </div>
        <TablePagination current={filters.page} total={data.total} pageSize={25} onChange={page => filter({ page })} />
      </section>
    </>}
    {detail && <InputDetail item={detail} close={() => setDetail(null)} onSaved={() => {
      setDetail(null)
      if (filters.page > 1 && data?.items.length === 1) filter({ page: filters.page - 1 })
      else reload()
    }} />}
  </div>
}
