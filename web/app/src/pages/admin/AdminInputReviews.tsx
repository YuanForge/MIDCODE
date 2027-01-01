import { useEffect, useRef, useState } from 'react'
import { ChevronRightIcon, Clock3Icon, RefreshCwIcon, SearchIcon, ShieldCheckIcon } from 'lucide-react'

import { PageHeader } from '@/components/shared/PageHeader'
import { TablePagination } from '@/components/shared/TablePagination'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { useAsync } from '@/hooks/use-async'
import { createHttpClient } from '@/lib/api/http'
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
const labels = { all: '全部', flagged: '待复核', pending: '待检测', clear: '未命中' }
type Status = keyof typeof labels
type RecordItem = {
  user_id: number, username: string, corr_id: string, part: number, created_at: string,
  status: Exclude<Status, 'all'>, truncated: boolean, codes: string[] | null, slot: number | null
}
type Run = {
  slot: number, checked_at: string, scanned: number, flagged: number, failed: boolean,
  flagged_users: number, categories: Record<string, number>
}
type Report = {
  runs: Run[], next: string, items: RecordItem[], total: number,
  summary: { total: number, pending: number, flagged: number, users: number }
}
const date = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
})
const stamp = (value: string) => date.format(new Date(value))
const selectStyle = 'h-9 max-w-full rounded-xl border border-input bg-background px-3 text-sm text-foreground focus-visible:ring-2 focus-visible:ring-ring'
const initial = { page: 1, user_id: '', category: '', status: 'all' as Status, slot: 0 }

function InputDetail({ item, close }: { item: RecordItem, close: () => void }) {
  // One audited read per opening, including StrictMode effect replays.
  const request = useRef<Promise<{ text: string, expires: string }> | null>(null)
  const { data, error, loading } = useAsync<{ text: string, expires: string } | null>(
    () => request.current ??= api.get<{ text: string, expires: string }>(endpoint + '/' + item.corr_id + '/' + item.part), null,
  )
  useEffect(() => {
    if (!data) return
    const timer = window.setTimeout(close, Math.max(0, Date.parse(data.expires) - Date.now()))
    return () => clearTimeout(timer)
  }, [data, close])
  return <Dialog open onOpenChange={(open) => { if (!open) close() }}>
    <DialogContent className="max-h-[88dvh] overflow-y-auto sm:max-w-2xl">
      <DialogHeader>
        <DialogTitle className="break-all">用户输入 · {item.username} #{item.user_id}</DialogTitle>
        <DialogDescription>{stamp(item.created_at)} 北京时间 · 本次查看会记入操作审计</DialogDescription>
      </DialogHeader>
      <div className="min-w-0 space-y-3">
        <p className="break-all text-xs text-muted-foreground">请求 ID　{item.corr_id} {item.part > 0 && ' · 第 ' + item.part + ' 条'}</p>
        {item.codes?.map(code => <p key={code} className="rounded-xl bg-amber-500/10 p-3 leading-6">
          <strong>{reasons[code]?.[0] ?? code}</strong>　{reasons[code]?.[1]}
        </p>)}
        {item.status !== 'flagged' && <p>{labels[item.status]}</p>}
        {loading && <p>正在读取输入…</p>}
        {error && <p role="alert">{error}</p>}
        {data && <>
          <pre dir="auto" className="max-h-[45dvh] overflow-auto whitespace-pre-wrap rounded-xl bg-muted/60 p-4 font-sans text-sm leading-6 [overflow-wrap:anywhere]">{data.text}</pre>
          <p className="text-xs text-muted-foreground">{item.truncated && '内容已截断 · '}常见凭据已按规则遮盖 · {stamp(data.expires)} 到期</p>
        </>}
      </div>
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
    clear: data.summary.total - data.summary.flagged - data.summary.pending,
  }
  useEffect(() => {
    const timer = window.setInterval(reload, 60000)
    return () => clearInterval(timer)
  }, [reload])
  return <div className="min-w-0 space-y-6">
    <PageHeader title="输入审查" description="保留最近 24 小时的用户输入。每个整点按本地规则检测，命中后需人工复核。"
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
                  <br /><strong className="mr-2 text-3xl tracking-tight">{run.flagged}</strong>条待复核</p>}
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
          <div className="flex flex-wrap items-center gap-2 border-t pt-3">
            {Object.entries(run.categories).map(([code, n]) => <Button key={code} variant="outline" size="sm"
              onClick={() => { setUser(''); setFilters({ ...initial, slot: run.slot, status: 'flagged', category: code }) }}>
              {reasons[code]?.[0] ?? code} · {n}
            </Button>)}
            <Button variant="ghost" size="sm" className="ml-auto" onClick={() => choose(run.slot)}>查看本批记录<ChevronRightIcon /></Button>
          </div>
        </>}
      </section>
      <section className="min-w-0 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-lg font-semibold">输入记录 <span className="ml-1 text-sm font-normal text-muted-foreground">{filters.slot ? '选中批次' : '近 24 小时'} · 待复核 {data.summary.users} 人</span></h2>
          <form className="flex max-w-full flex-wrap items-center gap-1 sm:gap-2" onSubmit={e => { e.preventDefault(); filter({ user_id: user }) }}>
            <Input aria-label="用户 ID" placeholder="用户 ID" className="w-24 sm:w-32" inputMode="numeric" pattern="[1-9][0-9]*" value={user} onChange={e => setUser(e.target.value)} />
            <Button size="sm" type="submit"><SearchIcon />查询</Button>
            <select aria-label="风险类别" className={cn(selectStyle, "max-sm:px-1.5 max-sm:text-xs")} value={filters.category} onChange={e => filter({ category: e.target.value, status: e.target.value ? 'flagged' : 'all' })}>
              <option value="">全部类别</option>
              {Object.entries(reasons).map(([id, [name]]) => <option key={id} value={id}>{name}</option>)}
            </select>
            <Button type="button" className="max-sm:px-2" variant="ghost" size="sm" onClick={reset}>重置</Button>
          </form>
        </div>
        {filters.slot > 0 && <p className="text-sm text-muted-foreground">仅展示该批仍在保留期内的记录。<button className="text-primary underline" onClick={reset}>返回近 24 小时</button></p>}
        <div className="flex flex-wrap gap-1.5 sm:gap-2">
          {(Object.keys(labels) as Status[]).map(s => <Button key={s} className="px-2 text-xs sm:px-3 sm:text-sm" variant={filters.status === s ? 'default' : 'outline'} size="sm"
            aria-pressed={filters.status === s} onClick={() => filter({ status: s, category: '' })}>{labels[s]} {counts?.[s]}</Button>)}
        </div>
        <div className="divide-y rounded-2xl border border-glass-border bg-card/60" aria-busy={loading}>
          {!data.items.length && <p className="p-8 text-center text-muted-foreground">当前筛选下没有输入记录</p>}
          {data.items.map(item => <div key={item.corr_id + ':' + item.part} className="grid min-w-0 grid-cols-[1fr_auto] items-center gap-x-3 gap-y-2 px-4 py-3 sm:grid-cols-[minmax(9rem,1fr)_8rem_1fr_auto]">
            <button className="min-w-0 truncate text-left text-sm font-medium hover:underline" onClick={() => { const id = String(item.user_id); setUser(id); filter({ user_id: id }) }}>{item.username} <span className="text-muted-foreground">#{item.user_id}</span></button>
            <time className="text-xs tabular-nums text-muted-foreground">{stamp(item.created_at)}</time>
            <div className="flex flex-wrap gap-1 text-xs">
              <span className={cn('rounded-md px-2 py-1', item.status === 'flagged' ? 'bg-amber-500/15 text-amber-800 dark:text-amber-300' : 'bg-muted text-muted-foreground')}>{labels[item.status]}</span>
              {item.codes?.map(code => <span className="px-1 py-1" key={code}>{reasons[code]?.[0] ?? code}</span>)}
              {item.truncated && <span className="py-1 text-muted-foreground">已截断</span>}
            </div>
            <Button variant="ghost" size="sm" disabled={loading} onClick={() => setDetail(item)}>查看输入<ChevronRightIcon /></Button>
          </div>)}
        </div>
        <TablePagination current={filters.page} total={data.total} pageSize={25} onChange={page => filter({ page })} />
      </section>
    </>}
    {detail && <InputDetail item={detail} close={() => setDetail(null)} />}
  </div>
}
