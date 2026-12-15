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
          {size != null && size > 0 ? `请求体 ${(size / 1_000_000).toFixed(2)} MB` : ''}
          {stages.attempts > 1 ? ` · 共尝试 ${stages.attempts} 次` : ''}
        </span>
      </summary>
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
