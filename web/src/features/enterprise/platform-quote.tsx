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
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'

import type { ContractView, Quote } from './lib/contract'
import { useOrganizationAmounts } from './lib/organization'
import type { ModelGroup } from './lib/platform'
import { Amount } from './platform-form'

function useRatioLabel() {
  const { t } = useTranslation()
  return (entry?: { enabled: boolean; ratio?: number }) => {
    if (!entry?.enabled) return t('Disabled')
    return entry.ratio === undefined ? t('Inherit') : String(entry.ratio) + '×'
  }
}

function Breakdown(props: { quote?: Quote }) {
  const { t } = useTranslation()
  const { price } = useOrganizationAmounts()
  if (!props.quote) return <span>—</span>
  const item = props.quote.price
  const sources = {
    group: t('Base ratio'),
    contract: t('Contract ratio'),
    model: t('Model exception'),
  }
  return (
    <div className='grid min-w-48 gap-1 whitespace-normal'>
      {props.quote.sample_quota === undefined ? (
        <span>{t('No sample available')}</span>
      ) : (
        <Amount value={props.quote.sample_quota} />
      )}
      <div className='text-muted-foreground text-xs'>
        {sources[item.ratio_source]} · {item.ratio}×
      </div>
      <details>
        <summary className='cursor-pointer text-xs'>
          {t('Pricing details')}
        </summary>
        <div className='mt-2 grid max-w-md gap-1 text-xs break-all'>
          <strong>
            {t('Billing model')} · {item.billing_model}
          </strong>
          {item.billing_mode === 'tiered_expr' && (
            <code>{item.expression}</code>
          )}
          {item.billing_mode === 'per_call' && (
            <span>
              {t('Per request')} · {price(item.model_price)}
            </span>
          )}
          {item.billing_mode === 'ratio' && (
            <span>
              {t('Model ratio')} · {item.model_ratio}× · {t('Completion ratio')}{' '}
              · {item.completion_ratio}×
            </span>
          )}
          {item.tools?.length > 0 && (
            <>
              <strong>{t('Tool charges per 1,000 calls')}</strong>
              {item.tools.map((tool) => (
                <span key={tool.name}>
                  {tool.name} · {price(tool.price_per_thousand)}
                </span>
              ))}
            </>
          )}
          <span>
            {t('Price revision')} · {item.revision}
          </span>
        </div>
      </details>
    </div>
  )
}

function quoteKey(row: Quote) {
  return JSON.stringify([
    row.model_group_id,
    row.price.model,
    row.price.channel_id,
  ])
}

export function ContractSummary(props: {
  groups: ModelGroup[]
  view: ContractView
  preview?: boolean
}) {
  const { t } = useTranslation()
  const ratio = useRatioLabel()
  const view = props.view
  const before = new Map(
    view.previous_prices?.map((row) => [quoteKey(row), row])
  )
  const after = new Map(view.prices.map((row) => [quoteKey(row), row]))
  const names = new Map(props.groups.map((group) => [group.id, group.name]))
  const combined = new Map([...before, ...after])
  function terms(group: ModelGroup, previous: boolean) {
    const entries = previous ? view.previous_groups : view.groups
    const groupTerms = entries?.find((row) => row.model_group_id === group.id)
    const exceptions = previous ? view.previous_overrides : view.overrides
    return (
      <div className='grid gap-1 whitespace-normal'>
        <div>
          {ratio(groupTerms)}{' '}
          {groupTerms?.enabled && (
            <Badge variant='outline'>
              {t('Auto order')} · {groupTerms.position}
            </Badge>
          )}
        </div>
        {exceptions
          ?.filter((row) => row.model_group_id === group.id)
          .map((row) => (
            <code key={row.model} className='break-all'>
              {row.model} · {ratio(row)}
            </code>
          ))}
      </div>
    )
  }
  return (
    <div className='grid min-w-0 gap-3'>
      {props.preview && (
        <StaticDataTable
          data={props.groups}
          getRowKey={(g) => g.id}
          columns={[
            { id: 'name', header: t('Model group'), cell: (g) => g.name },
            {
              id: 'before',
              header: t('Previous version'),
              cell: (g) => terms(g, true),
            },
            { id: 'next', header: t('Draft'), cell: (g) => terms(g, false) },
          ]}
        />
      )}
      <p className='text-muted-foreground text-sm'>
        {t(
          'Sample charge for 1,000 input and 1,000 output tokens. Expand pricing details for the base rule and separate tool charges.'
        )}
      </p>
      <StaticDataTable
        data={Array.from(combined.values())}
        getRowKey={quoteKey}
        emptyContent={t('No priced routes')}
        columns={[
          {
            id: 'route',
            header: t('Model and channel'),
            cell: (r) => (
              <div className='grid gap-1 whitespace-normal'>
                <strong className='break-all'>{r.price.model}</strong>
                <span>
                  {names.get(r.model_group_id)} · #{r.price.channel_id}
                </span>
              </div>
            ),
          },
          ...(props.preview
            ? [
                {
                  id: 'old',
                  header: t('Previous version'),
                  cell: (r: Quote) => (
                    <Breakdown quote={before.get(quoteKey(r))} />
                  ),
                },
              ]
            : []),
          {
            id: 'price',
            header: props.preview ? t('Draft') : t('Current price'),
            cell: (r) => <Breakdown quote={after.get(quoteKey(r))} />,
          },
        ]}
      />
    </div>
  )
}

export function useCellLabel() {
  const ratio = useRatioLabel()
  return (view: ContractView, group: ModelGroup) =>
    ratio(
      group.enabled
        ? view.groups.find((row) => row.model_group_id === group.id)
        : undefined
    )
}
