import { SearchIcon } from 'lucide-react'

import { DateRangeFilter } from '@/components/shared/DateRangeFilter'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/select'
import type { ApiKeyRecord } from '@/lib/api/user'

export type LogFilterValues = {
  model: string
  status: string
  apiKeyId: string
  startAt: string
  endAt: string
}

/** Filter row for the call ledger. It sits on one glass sheet above the table, which is the record. */
export function LogFilters({
  values,
  onChange,
  apiKeys,
  onSearch,
  onReset,
}: {
  values: LogFilterValues
  onChange: (next: LogFilterValues) => void
  apiKeys: ApiKeyRecord[]
  onSearch: () => void
  onReset: () => void
}) {
  return (
    <div role='search' className='glass flex flex-wrap items-center gap-x-4 gap-y-3 p-4'>
      <div className='grid w-full gap-2.5 sm:w-auto sm:grid-cols-[minmax(11rem,18rem)_9rem_11rem]'>
        <Input
          placeholder='模型名称'
          aria-label='模型名称'
          value={values.model}
          onChange={(event) => onChange({ ...values, model: event.target.value })}
          className='w-full'
          onKeyDown={(event) => event.key === 'Enter' && onSearch()}
        />
        <NativeSelect
          aria-label='状态'
          value={values.status}
          onChange={(event) => onChange({ ...values, status: event.target.value })}
          className='w-full'
        >
          <option value=''>全部状态</option>
          <option value='ok'>成功 (ok)</option>
          <option value='error'>失败 (error)</option>
          <option value='refunded'>已退款 (refunded)</option>
          <option value='pending'>进行中 (pending)</option>
        </NativeSelect>
        <NativeSelect
          aria-label='API Key'
          value={values.apiKeyId}
          onChange={(event) => onChange({ ...values, apiKeyId: event.target.value })}
          className='w-full'
        >
          <option value=''>全部 API Key</option>
          {apiKeys.map((key) => (
            <option key={key.id} value={key.id}>
              {key.name || `Key #${key.id}`}
            </option>
          ))}
        </NativeSelect>
      </div>
      <div className="flex w-full flex-wrap items-center gap-3">
        <DateRangeFilter
          startAt={values.startAt}
          endAt={values.endAt}
          onChange={({ startAt, endAt }) => onChange({ ...values, startAt, endAt })}
        />
        <div className='flex shrink-0 items-center gap-2 sm:ml-auto'>
        <Button onClick={onSearch}>
          <SearchIcon data-icon='inline-start' />
          查询
        </Button>
        <Button variant='ghost' onClick={onReset}>
          重置
        </Button>
        </div>
      </div>
    </div>
  )
}
