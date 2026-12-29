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

import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import type { TokenAutoGroupsConfig } from '@/features/keys/types'
import { DynamicPricingBreakdown } from '@/features/pricing/components/dynamic-pricing-breakdown'

import {
  pageSize,
  useOrganizationAmounts,
  useOrganizationData,
} from './lib/organization'
import { OrganizationData, OrganizationPage } from './organization-ui'

type Candidate = {
  group: string
  mode: 'locked' | 'floating'
  version: number
  ratio: number
  ratio_source: string
  billing_mode: 'per_call' | 'tiered_expr' | 'ratio'
  model_price: number
  expression?: string
  model_ratio: number
  completion_ratio: number
  cache_ratio: number
  create_cache_ratio: number
  quota_per_unit: number
  image_ratio: number
  audio_ratio: number
  audio_completion_ratio: number
  audio_input_price: number
  tools?: { name: string; price_per_thousand: number }[]
  image_rules?: { condition: string; multiplier: number }[]
}
type Offering = { model_name: string; prices: Candidate[] }
type Quote = Candidate & { model: string }

function PriceSummary(props: { value: Quote }) {
  const { t } = useTranslation()
  const { price } = useOrganizationAmounts()
  const q = props.value
  if (q.ratio === 0) return <span>{t('Free')}</span>
  if (q.billing_mode === 'per_call')
    return (
      <span>
        {price(q.model_price * q.ratio)} / {t('request')}
      </span>
    )
  if (q.billing_mode === 'ratio') {
    const input = ((q.model_ratio * 1_000_000) / q.quota_per_unit) * q.ratio
    return (
      <div className='flex flex-col gap-1'>
        <span>
          {t('Input')} {price(input)}
        </span>
        <span>
          {t('Output')} {price(input * q.completion_ratio)}
        </span>
        <span className='text-muted-foreground'>{t('Per million tokens')}</span>
      </div>
    )
  }
  return <code className='block max-w-64 truncate'>{q.expression}</code>
}

function PriceDetails(props: { value: Quote; onClose: () => void }) {
  const { t } = useTranslation()
  const { price } = useOrganizationAmounts()
  const q = props.value
  const base = (q.model_ratio * 1_000_000) / q.quota_per_unit
  const rates: [string, number][] = [
    [t('Input'), base],
    [t('Output'), base * q.completion_ratio],
    [t('Cache read'), base * q.cache_ratio],
    [t('Cache write'), base * q.create_cache_ratio],
    [t('Image input'), base * q.image_ratio],
    [t('Audio input'), base * q.audio_ratio],
    [t('Audio output'), base * q.audio_ratio * q.audio_completion_ratio],
  ]
  if (q.audio_input_price > 0)
    rates.push([t('Separate audio input price'), q.audio_input_price])
  return (
    <Dialog
      open
      title={q.model}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      description={
        q.group +
        ' · ' +
        t('Effective ratio') +
        ' ' +
        q.ratio +
        '× · ' +
        t('Contract version') +
        ' ' +
        q.version
      }
    >
      <div className='flex flex-col gap-4 text-sm'>
        {q.billing_mode === 'tiered_expr' && (
          <>
            <p>
              {t(
                'Base prices below are multiplied once by the effective ratio.'
              )}
            </p>
            <DynamicPricingBreakdown
              billingExpr={q.expression}
              modelName={q.model}
              compact
            />
            <code className='bg-muted rounded-lg p-3 break-all whitespace-pre-wrap'>
              {q.expression}
            </code>
          </>
        )}
        {q.billing_mode === 'ratio' && (
          <StaticDataTable
            data={rates}
            columns={[
              { id: 'unit', header: t('Usage'), cell: (row) => row[0] },
              {
                id: 'price',
                header: t('Per million tokens'),
                cell: (row) => price(row[1] * q.ratio),
              },
            ]}
          />
        )}
        {q.billing_mode === 'per_call' && <PriceSummary value={q} />}
        {q.image_rules?.map((rule) => (
          <p key={rule.condition}>
            {rule.condition} · {rule.multiplier}×
          </p>
        ))}
        {!!q.tools?.length && (
          <StaticDataTable
            data={q.tools}
            getRowKey={(tool) => tool.name}
            columns={[
              { id: 'tool', header: t('Tool'), cell: (tool) => tool.name },
              {
                id: 'price',
                header: t('Per 1,000 calls'),
                cell: (tool) => price(tool.price_per_thousand * q.ratio),
              },
            ]}
          />
        )}
      </div>
    </Dialog>
  )
}

function Catalog() {
  const { t } = useTranslation()
  const query = useOrganizationData<Offering[]>('/api/pricing')
  const [filter, setFilter] = useState('')
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<Quote>()
  return (
    <OrganizationData query={query}>
      {(models) => {
        const keyword = filter.trim().toLowerCase()
        const rows = models.flatMap((model) =>
          model.prices
            .filter(
              (q) =>
                model.model_name.toLowerCase().includes(keyword) ||
                q.group.toLowerCase().includes(keyword)
            )
            .map((q) => ({ ...q, model: model.model_name }))
        )
        return (
          <div className='flex min-w-0 flex-col gap-4'>
            <Input
              className='max-w-md'
              type='search'
              aria-label={t('Search models or groups')}
              placeholder={t('Search models or groups')}
              value={filter}
              onChange={(e) => {
                setFilter(e.target.value)
                setPage(1)
              }}
            />
            <StaticDataTable
              data={rows.slice((page - 1) * pageSize, page * pageSize)}
              emptyContent={t('No matching models')}
              columns={[
                {
                  id: 'model',
                  header: t('Model'),
                  cell: (q) => (
                    <div className='flex items-center gap-2'>
                      <span className='max-w-72 truncate'>{q.model}</span>
                      <CopyButton
                        value={q.model}
                        aria-label={t('Copy model name')}
                      />
                    </div>
                  ),
                },
                { id: 'group', header: t('Model group'), cell: (q) => q.group },
                {
                  id: 'contract',
                  header: t('Contract'),
                  cell: (q) =>
                    q.mode === 'locked'
                      ? t('Locked price')
                      : t('Floating price'),
                },
                {
                  id: 'ratio',
                  header: t('Effective ratio'),
                  cell: (q) => q.ratio + '×',
                },
                {
                  id: 'price',
                  header: t('Price'),
                  cell: (q) => <PriceSummary value={q} />,
                },
                {
                  id: 'details',
                  header: t('Actions'),
                  cell: (q) => (
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => setSelected(q)}
                    >
                      {t('Price details')}
                    </Button>
                  ),
                },
              ]}
            />
            <OrganizationPage
              page={page}
              rows={rows.length}
              total={rows.length}
              onChange={setPage}
            />
            {selected && (
              <PriceDetails
                value={selected}
                onClose={() => setSelected(undefined)}
              />
            )}
          </div>
        )
      }}
    </OrganizationData>
  )
}

export function OrganizationPrices() {
  const { t } = useTranslation()
  const groups = useOrganizationData<TokenAutoGroupsConfig>(
    '/api/token/auto-groups'
  )
  return (
    <OrganizationData query={groups}>
      {(config) =>
        config.groups.length ? (
          <Catalog />
        ) : (
          <EmptyState title={t('No authorized model groups are available.')} />
        )
      }
    </OrganizationData>
  )
}
