import type { RequestStages, UserLogUsage } from '@/lib/api/user'
import { formatTPS, formatTTFT, streamTPS } from '@/lib/formatters/performance'

const phases = [
  ['read_ms', '接收请求体'],
  ['prepare_ms', '网关准备'],
  ['retry_ms', '重试耗时'],
  ['connection_ms', '获取连接'],
  ['write_ms', '发送请求'],
  ['wait_headers_ms', '等待上游响应头'],
  ['round_trip_ms', '上游往返'],
  ['headers_to_event_ms', '响应头至首事件'],
  ['stream_ms', '首事件至结束'],
  ['response_ms', '接收响应'],
] as const

const ingressPhases = [
  ['caddy_ms', 'Caddy 转发前'],
  ['caddy_to_nginx_ms', 'Caddy → Nginx'],
  ['nginx_ms', 'Nginx 转发前'],
  ['nginx_to_go_ms', 'Nginx → Go'],
  ['go_before_read_ms', 'Go 鉴权等前置处理'],
] as const

const bodyPhases = [
  ['body_first_ms', '等到首批数据'],
  ['body_rest_ms', '首批数据至读完'],
  ['max_read_ms', '最长单次读取（含在上两项内）'],
] as const

function IngressDetails({ data }: { data: NonNullable<RequestStages['ingress']> }) {
  return (
    <div className="mt-3 space-y-3 rounded-md bg-muted/50 p-3">
      {([['入口耗时 · 首字计时前', ingressPhases], ['接收请求体明细', bodyPhases]] as const).map(([title, fields]) => {
        const items = fields.flatMap(([key, label]) => {
          const ms = data[key]
          return typeof ms === 'number' && Number.isFinite(ms) && ms >= 0 ? [{ label, ms }] : []
        })
        if (!items.length) return null
        return <div key={title}>
          <p className="font-medium">{title}</p>
          <dl className="mt-1 space-y-1">
            {items.map(({ label, ms }) => (
              <div key={label} className="flex justify-between gap-2">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="shrink-0 tabular-nums">{ms < 1 ? '<1 ms' : ms < 1000 ? Math.round(ms) + ' ms' : formatTTFT(ms)}</dd>
              </div>
            ))}
          </dl>
        </div>
      })}
      <p className="leading-relaxed text-muted-foreground">代理间耗时按请求头转发时间估算。请求体由 Go 边接收边读取，等待时间可能包含客户端上传和代理转发。</p>
    </div>
  )
}

function StageBreakdown({ stages }: { stages: RequestStages }) {
  const rows = phases.flatMap(([key, label]) => {
    const ms = stages[key]
    return typeof ms === 'number' && Number.isFinite(ms) && ms >= 0 ? [{ label, ms }] : []
  })
  const total = rows.reduce((sum, row) => sum + row.ms, 0)
  if (total <= 0) return null
  const longest = Math.max(...rows.map((row) => row.ms))
  const size = stages.request_bytes
  return (
    <details className="group border-t border-glass-border pt-2 text-xs">
      <summary className="cursor-pointer text-foreground">
        分段耗时
        <span className="ml-2 text-muted-foreground">
          {size != null && size > 0 ? `请求体 ${size < 1000 ? size + ' B' : size < 1_000_000 ? (size / 1000).toFixed(2) + ' KB' : (size / 1_000_000).toFixed(2) + ' MB'}` : ''}
          {stages.attempts > 1 ? ` · 共尝试 ${stages.attempts} 次` : ''}
        </span>
      </summary>
      {stages.ingress && <IngressDetails data={stages.ingress} />}
      <dl className="mt-3 space-y-2">
        {rows.map(({ label, ms }) => (
          <div key={label} className="flex items-center gap-2">
            <dt className="w-24 shrink-0 text-muted-foreground">{label}</dt>
            <dd className="flex min-w-0 flex-1 items-center gap-2">
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted" aria-hidden>
                <div className={ms === longest ? 'h-full bg-primary' : 'h-full bg-primary/50'} style={{ width: `${(ms / total) * 100}%` }} />
              </div>
              <span className="w-16 text-right tabular-nums">{ms < 1000 ? (ms > 0 && ms < 1 ? '<1 ms' : `${Math.round(ms)} ms`) : formatTTFT(ms)}</span>
            </dd>
          </div>
        ))}
      </dl>
    </details>
  )
}

export function RequestPerformance({ usage }: { usage?: UserLogUsage }) {
  if (!usage || (usage.performance_tps == null && usage.performance_ttft_ms == null && !usage.performance_stages)) return null
  const rate = streamTPS(usage)
  const metrics = [
    ['全程均速', formatTPS(usage.performance_tps)],
    ...(usage.performance_ttft_ms == null ? [] : [
      ['首事件后均速（估算）', formatTPS(rate)],
      ['首个上游事件', formatTTFT(usage.performance_ttft_ms)],
      ['首段正文', formatTTFT(usage.performance_first_text_ms)],
    ]),
  ]
  return (
    <section aria-label="请求性能" className="space-y-3 rounded-xl border border-glass-border bg-muted/30 p-3">
      <dl className="grid grid-cols-2 gap-3">
        {metrics.map(([label, value]) => (
          <div key={label} className="min-w-0">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="mt-1 text-sm font-medium tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
      {usage.performance_ttft_ms != null ? (
        <p className="text-xs leading-relaxed text-muted-foreground">
          全程均速包含等待时间。首个事件可能只含状态信息，首事件后均速按上游报告的输出量估算。
        </p>
      ) : null}
      {usage.performance_stages ? <StageBreakdown stages={usage.performance_stages} /> : null}
    </section>
  )
}
