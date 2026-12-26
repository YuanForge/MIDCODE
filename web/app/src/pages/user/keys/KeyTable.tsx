import { useState } from 'react'
import { Input } from '@/components/ui/input'
import { getApiErrorMessage } from '@/lib/api/http'
import { userApi } from '@/lib/api/user'
import { Popover } from 'radix-ui'
import { CCSwitchImport } from '../CCSwitchImport'
import { KeyStatusButton } from './KeyStatusButton'
import { KeyRoundIcon, PencilIcon, Trash2Icon } from 'lucide-react'

import { CopyButton } from '@/components/shared/CopyButton'
import { TableEmpty } from '@/components/shared/TableEmpty'
import { TableSkeleton } from '@/components/shared/TableSkeleton'
import { Badge, StatusBadge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import type { ApiKeyRecord } from '@/lib/api/user'
import { formatCredits } from '@/lib/formatters/credits'
import { cn } from '@/lib/utils'
import './key-ledger.css'

const COLS = 7

// Spend is neutral ink: a normal charge is not an error, so it is never red.
function Spend({ value, strong }: { value?: number; strong?: boolean }) {
  const amount = value ?? 0
  return (
    <span className={cn('text-[13px]', amount > 0 ? 'text-foreground' : 'text-muted-foreground/70', amount > 0 && strong && 'font-medium')}>
      <span className='font-mono'>{formatCredits(amount)}</span>
      <span className='ml-1 text-xs text-muted-foreground'>积分</span>
    </span>
  )
}

/** The full key when the server can still show it, otherwise nothing: only a key that can be read can be copied. */
function readableKey(item: ApiKeyRecord) {
  return item.viewable ? (item.raw_key ?? item.key ?? '') : ''
}

/**
 * The key as a row shows it. Every key starts with the same prefix, so the whole text tells keys apart no better
 * than its head after the prefix and its last four characters do. The copy button next to it carries the whole key.
 */
function shortKey(item: ApiKeyRecord) {
  const raw = readableKey(item)
  if (raw) return raw.length > 20 ? `${raw.slice(0, 10)}…${raw.slice(-4)}` : raw
  if (item.key_prefix) return `${item.key_prefix}…`
  return item.masked_key ?? '***'
}

/** When the key was last used, for telling keys apart. Nothing at all when the server did not send the field. */
function lastUsed(value: string | null | undefined) {
  if (value === undefined) return ''
  if (value === null) return '从未使用'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  if (date.getUTCFullYear() <= 1) return '从未使用'
  return `最近使用 ${date.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })}`
}

function byPriority(item: ApiKeyRecord) {
  return (item.model_groups ?? []).slice().sort((a, b) => (a.priority ?? 0) - (b.priority ?? 0))
}

/**
 * Key ledger: one ruled row per key. The name is cut to one line with the last use under it, and the key is cut to
 * its head and tail with a copy button beside it, so a long name or key can never push the rest of the row out of
 * view. The numbers on the group chips are the real call order, so they stay, and the edit button sits with them.
 */
export function KeyTable({
  keys,
  loading,
  onBind,
  onChanged,
  onDelete,
}: {
  keys: ApiKeyRecord[]
  loading: boolean
  onBind: (item: ApiKeyRecord) => void
  onChanged: () => void
  onDelete: (id: number | undefined) => void
}) {
  return (
    <div className='flex flex-col gap-3'>
      <div className='flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1'>
        <h2 className='text-[15px] font-semibold text-foreground'>
          全部密钥
          {!loading ? <span className='ml-2 font-normal text-muted-foreground tabular-nums'>{keys.length}</span> : null}
        </h2>
        <p className='text-[13px] text-muted-foreground'>消耗按积分统计，第一组分组优先调用，其余分组用于失败回退</p>
      </div>
      <div className='key-ledger glass overflow-hidden'>
        <Table className='min-w-[880px]'>
          <TableHeader>
            <TableRow>
              <TableHead>名称</TableHead>
              <TableHead>Key</TableHead>
              <TableHead>模型分组（按调用顺序）</TableHead>
              <TableHead className='text-right'>今日消耗</TableHead>
              <TableHead className='text-right'>累计消耗</TableHead>
              <TableHead>状态</TableHead>
              <TableHead className='text-right'>操作</TableHead>
            </TableRow>
          </TableHeader>
          {loading ? (
            <TableSkeleton cols={COLS} rows={3} />
          ) : (
            <TableBody>
              {keys.length === 0 ? (
                <TableEmpty
                  cols={COLS}
                  Icon={KeyRoundIcon}
                  title='还没有 API 密钥'
                  description='点击右上角「新建密钥」即可创建，生成后的完整密钥只会展示一次。'
                />
              ) : (
                keys.map((item, index) => {
                  const rawKey = readableKey(item)
                  const name = item.name || '未命名'
                  const used = lastUsed(item.last_used_at)
                  return (
                    <TableRow className='key-row' key={item.id ?? index}>
                      <TableCell className='key-name'>
                        <div className='flex w-48 flex-col gap-0.5'>
                          <KeyName item={item} onSaved={onChanged} />
                          {used ? <span className='text-xs text-muted-foreground'>{used}</span> : null}
                        </div>
                      </TableCell>
                      <TableCell className='key-value'>
                        <div className='flex items-center gap-1'>
                          <code className='font-mono text-xs text-muted-foreground'>{shortKey(item)}</code>
                          {rawKey ? (
                            <CopyButton value={rawKey} label={`复制密钥 ${name}`} successMessage={`已复制「${name}」的密钥`} />
                          ) : (
                            <span className='text-xs text-faint' title='旧版密钥创建时没有保存明文，无法再复制'>
                              无法复制
                            </span>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className='key-groups'>
                        <div className='flex items-center gap-2 whitespace-nowrap'>
                          <GroupSummary item={item} />
                          {item.needs_group_binding ? <StatusBadge tone='danger'>需要配置分组</StatusBadge> : null}
                          <Button variant='ghost' size='sm' className='text-muted-foreground hover:text-foreground' onClick={() => onBind(item)}>
                            <PencilIcon data-icon='inline-start' />
                            修改分组
                          </Button>
                        </div>
                      </TableCell>
                      <TableCell className='key-today text-right'>
                        <span className='spend-label text-xs text-muted-foreground'>今日消耗</span>
                        <Spend value={item.today_consumed} />
                      </TableCell>
                      <TableCell className='key-total text-right'>
                        <span className='spend-label text-xs text-muted-foreground'>累计消耗</span>
                        <Spend value={item.total_consumed} strong />
                      </TableCell>
                      <TableCell className='key-status'>
                        {item.is_active === false ? (
                          <StatusBadge tone='neutral'>{item.paused_by_user ? '已停用' : '已吊销'}</StatusBadge>
                        ) : (
                          <StatusBadge tone='success'>启用</StatusBadge>
                        )}
                      </TableCell>
                      <TableCell className='key-actions text-right'>
                        <CCSwitchImport disabled={item.is_active === false} selectedId={String(item.id)} keys={[{ id: String(item.id), name: item.name || '未命名密钥', key: item.viewable ? (item.raw_key ?? item.key ?? '') : '', unavailable: !item.viewable || item.is_active === false || item.needs_group_binding === true || !(item.raw_key || item.key) }]} />
                        <KeyStatusButton item={item} onSaved={onChanged} />
                        <Button
                          variant='ghost'
                          size='sm'
                          className='text-muted-foreground hover:bg-destructive/10 hover:text-destructive'
                          onClick={() => onDelete(item.id)}
                        >
                          <Trash2Icon data-icon='inline-start' />
                          删除
                        </Button>
                      </TableCell>
                    </TableRow>
                  )
                })
              )}
            </TableBody>
          )}
        </Table>
      </div>
    </div>
  )
}

function GroupSummary({ item }: { item: ApiKeyRecord }) {
  const labels = byPriority(item).map(({ group, group_id }) =>
    [group?.model_provider, group?.name || group?.code || group_id].filter(Boolean).join(' · ')
  )
  if (!labels.length) return null
  const first = <Badge variant="outline" className="max-w-44"><span className="truncate">{labels[0]}</span></Badge>
  if (labels.length === 1) return <span title={labels[0]}>{first}</span>
  return <Popover.Root>
    <Popover.Trigger className="flex items-center gap-1.5 rounded-sm focus-visible:ring-2" aria-label={`查看全部 ${labels.length} 个分组`}>
      {first}<span className="text-xs font-medium text-primary">+{labels.length - 1}</span>
    </Popover.Trigger>
    <Popover.Portal>
      <Popover.Content align="start" sideOffset={6} collisionPadding={12} aria-label="模型分组优先顺序" className="z-50 max-w-[min(22rem,90vw)] rounded-lg border bg-popover p-3 text-sm text-popover-foreground shadow-lg">
        <p className="mb-2 font-semibold">模型分组 · 优先顺序</p>
        <ol className="max-h-64 list-decimal space-y-1 overflow-y-auto pl-6">
          {labels.map((label,i) => <li key={i} className="break-words">{label}</li>)}
        </ol>
      </Popover.Content>
    </Popover.Portal>
  </Popover.Root>
}

function KeyName({ item, onSaved }: { item: ApiKeyRecord; onSaved: () => void }) {
  const [draft, setDraft] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const name = item.name || '未命名'

  async function save() {
    if (saving || !item.id || draft === null) return
    const next = draft.trim()
    if (!next) {
      setError('请输入密钥名称')
      return
    }
    if (next === item.name) {
      setDraft(null)
      return
    }
    setSaving(true)
    try {
      await userApi.renameApiKey(item.id, next)
      setDraft(null)
      onSaved()
    } catch (err) {
      setError(getApiErrorMessage(err))
    } finally {
      setSaving(false)
    }
  }

  if (draft !== null) return (
    <>
      <Input autoFocus aria-label='密钥名称' maxLength={64} value={draft} readOnly={saving}
        onFocus={(event) => event.currentTarget.select()}
        onChange={(event) => { setDraft(event.target.value); setError('') }}
        onKeyDown={(event) => {
          if (saving || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return
          if (event.key === 'Escape') setDraft(null)
          if (event.key === 'Enter' && !event.repeat) {
            event.preventDefault()
            void save()
          }
        }}
      />
      {error && <span role='alert' className='text-xs text-destructive'>{error}</span>}
    </>
  )
  return (
    <div className='flex min-w-0 items-center gap-1'>
      <span className='truncate font-medium text-foreground' title={name}>{name}</span>
      <Button variant='ghost' size='icon-xs' className='shrink-0 text-muted-foreground' title='修改名称'
        aria-label={`修改「${name}」的名称`} onClick={() => { setError(''); setDraft(item.name ?? '') }}>
        <PencilIcon aria-hidden='true' />
      </Button>
    </div>
  )
}