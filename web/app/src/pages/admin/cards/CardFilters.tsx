import { DateRangeFilter } from '@/components/shared/DateRangeFilter'
import { FilterBar } from '@/components/shared/FilterBar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'

export type CardFilterValues = {
  status: string
  code: string
  timeField: string
  startAt: string
  endAt: string
}

export function CardFilters({
  value,
  onChange,
  onSearch,
  onReset,
}: {
  value: CardFilterValues
  onChange: (next: CardFilterValues) => void
  onSearch: () => void
  onReset: () => void
}) {
  return (
    <FilterBar
      filters={
        <>
          <div className='flex flex-col gap-1'>
            <Label htmlFor='card-status' className='text-xs text-muted-foreground'>
              状态过滤
            </Label>
            <Select value={value.status || '_all'} onValueChange={(next) => onChange({ ...value, status: next === '_all' ? '' : next })}>
              <SelectTrigger id='card-status' className='w-32'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='_all'>全部</SelectItem>
                <SelectItem value='unused'>未使用</SelectItem>
                <SelectItem value='used'>已使用</SelectItem>
                <SelectItem value='voided'>已作废</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className='flex w-full flex-col gap-1 sm:w-60'>
            <Label htmlFor='card-code' className='text-xs text-muted-foreground'>卡密搜索</Label>
            <Input
              id='card-code'
              placeholder='输入完整或部分卡密'
              autoComplete='off'
              maxLength={128}
              value={value.code}
              onChange={(e) => onChange({ ...value, code: e.target.value })}
              onKeyDown={(e) => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) onSearch() }}
            />
          </div>
          <div className='flex flex-col gap-1'>
            <Label htmlFor='card-time' className='text-xs text-muted-foreground'>时间类型</Label>
            <Select value={value.timeField} onValueChange={(timeField) => onChange({ ...value, timeField })}>
              <SelectTrigger id='card-time' className='w-32'><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value='created_at'>生成时间</SelectItem>
                <SelectItem value='used_at'>使用时间</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <DateRangeFilter
            startAt={value.startAt}
            endAt={value.endAt}
            onChange={(range) => onChange({ ...value, ...range })}
          />
        </>
      }
      actions={
        <>
          <Button onClick={onSearch}>查询</Button>
          <Button variant='outline' onClick={onReset}>
            重置
          </Button>
        </>
      }
    />
  )
}
