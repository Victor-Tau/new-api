/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import type { ModelGroup } from './lib/platform'
import { useMatrix, type MatrixRow } from './lib/use-matrix'

export function PermissionMatrix(props: {
  groups: ModelGroup[]
  edit?: (group: ModelGroup) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const matrix = useMatrix()
  if (matrix.isPending) return <LoadingState />
  if (matrix.isError) {
    return <ErrorState onRetry={() => void matrix.refetch()} />
  }
  const cell = (row: MatrixRow, g: ModelGroup) => {
    if (g.vendor_id !== row.vendor_id) return '—'
    const allowed = g.models?.includes(row.model)
    const routes = (g.channel_ids ?? []).filter((id) =>
      row.channels?.includes(id)
    )
    let rule = t('Vendor inheritance')
    if (g.whitelist?.length) {
      rule = g.whitelist.includes(row.model)
        ? t('Allowlisted')
        : t('Outside allowlist')
    }
    if (g.blacklist?.includes(row.model)) rule = t('Blocklisted')
    let state = t('Authorized')
    if (!g.enabled) state = t('Disabled')
    else if (!allowed) state = t('No access')
    else if (row.base === null) state = t('Missing base price')
    else if (!routes.length) state = t('No available channel')
    const label = (
      <span className='grid gap-0.5 text-left'>
        <span>{state}</span>
        <span className='text-muted-foreground text-xs'>
          {rule} · {routes.map((id) => `#${id}`).join(', ') || '—'}
        </span>
      </span>
    )
    if (!props.edit) return label
    return (
      <Button
        variant='ghost'
        className='h-auto justify-start py-2 whitespace-normal'
        aria-label={`${g.name} · ${row.model} · ${state}`}
        onClick={() => props.edit?.(g)}
      >
        {label}
      </Button>
    )
  }
  const q = search.trim().toLowerCase()
  return (
    <div className='grid min-w-0 gap-3'>
      <Input
        placeholder={t('Search by vendor or model')}
        aria-label={t('Search by vendor or model')}
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      <StaticDataTable
        className='min-w-0 rounded-xl'
        tableProps={{ 'aria-label': t('Permission matrix') }}
        data={matrix.data.filter((r) =>
          `${r.vendor} ${r.model}`.toLowerCase().includes(q)
        )}
        getRowKey={(r) => r.model}
        emptyContent={<EmptyState title={t('No models')} />}
        columns={[
          {
            id: 'model',
            header: t('Model'),
            className: 'bg-card sticky left-0 z-10 w-32 min-w-28',
            cellClassName:
              'bg-card sticky left-0 z-10 w-32 min-w-28 max-w-40 whitespace-normal wrap-anywhere',
            cell: (r) => (
              <div className='grid gap-1'>
                <span className='text-muted-foreground text-xs'>
                  {r.vendor}
                </span>
                <strong>{r.model}</strong>
              </div>
            ),
          },
          ...props.groups.map((group) => ({
            id: `group-${group.id}`,
            header: group.name,
            className: 'min-w-36 max-w-48 whitespace-normal wrap-anywhere',
            cell: (row: MatrixRow) => cell(row, group),
          })),
        ]}
      />
    </div>
  )
}
