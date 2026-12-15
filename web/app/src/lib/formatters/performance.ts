import type { UserLogUsage } from '@/lib/api/user'

/** Request-level measurements; missing historical data must not appear as zero. */
export function formatTTFT(milliseconds?: number | null): string {
  return typeof milliseconds === 'number' && Number.isFinite(milliseconds) && milliseconds >= 0
    ? `${(milliseconds / 1000).toFixed(2)} s`
    : '—'
}

export function formatTPS(tokensPerSecond?: number | null): string {
  return typeof tokensPerSecond === 'number' && Number.isFinite(tokensPerSecond) && tokensPerSecond > 0
    ? `${tokensPerSecond.toFixed(1)} token/s`
    : '—'
}

/** Old records have no explicit stream rate. Only use the measured duration,
 * never rounded database timestamps or estimated token counts. */
export function streamTPS(usage?: UserLogUsage): number | undefined {
  if (!usage || usage.estimated) return
  const { performance_stream_tps: rate, performance_duration_ms: duration,
    performance_ttft_ms: first, completion_tokens: tokens } = usage
  if (rate != null) return Number.isFinite(rate) && rate > 0 ? rate : undefined
  if (usage.performance_stages || duration == null || first == null || !tokens || tokens <= 0) return
  const span = duration - first
  if (first >= 0 && Number.isFinite(span) && span >= 500 && Number.isFinite(tokens)) {
    return (tokens * 1000) / span
  }
}
