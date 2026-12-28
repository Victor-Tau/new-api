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
import { Eye, Pencil, ShieldAlert, Trash2 } from 'lucide-react'
import { Reorder } from 'motion/react'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { Change, Rule } from '../api'

type Order = Extract<Change, { kind: 'order' }>

export function Rules(props: {
  rules: Rule[]
  order?: Order
  onOrderChange: (order?: Order) => void
  pending: boolean
  onEdit: (target: Rule | 'example') => void
  onDelete: (target: Rule) => void
  submit: (action: Change) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const order = props.order
  const rules = order
    ? [...props.rules].sort(
        (a, b) => order.ids.indexOf(a.id) - order.ids.indexOf(b.id)
      )
    : props.rules
  const ids = rules.map((rule) => String(rule.id))
  const editDisabled = props.pending || !!order
  const reorder = (next: string[]) => {
    if (props.pending) return
    const previous = props.rules.map((rule) => rule.id)
    const ids = next.map(Number)
    props.onOrderChange(
      previous.every((id, index) => id === ids[index])
        ? undefined
        : { kind: 'order', previous, ids }
    )
  }
  const move = (index: number, direction: 'up' | 'down') => {
    const target = direction === 'up' ? index - 1 : index + 1
    if (target < 0 || target >= ids.length) return
    const next = [...ids]
    ;[next[index], next[target]] = [next[target], next[index]]
    reorder(next)
  }
  const example = (
    <Button
      variant='outline'
      size='sm'
      disabled={props.pending || rules.length >= 100}
      onClick={() => props.onEdit('example')}
    >
      {t('Use cyber-policy example')}
    </Button>
  )
  if (!rules.length) {
    return (
      <EmptyState
        bordered
        icon={ShieldAlert}
        title={t('No risk rules yet')}
        description={t(
          'Add an upstream error code to record matches or stop repeated requests from the same session.'
        )}
        action={example}
      />
    )
  }
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='text-muted-foreground space-y-1 text-sm'>
          <p>
            {t(
              'Drag rules to set their priority. Only the first enabled match runs, even if it only records an event.'
            )}
          </p>
          <p>
            {t(
              'Editing, disabling or deleting a rule does not lift existing blocks.'
            )}
          </p>
        </div>
        {order ? (
          <div className='flex gap-2'>
            <Button
              size='sm'
              variant='outline'
              disabled={props.pending}
              onClick={() => props.onOrderChange()}
            >
              {t('Cancel')}
            </Button>
            <Button
              size='sm'
              disabled={props.pending}
              onClick={() => props.submit(order)}
            >
              {t('Save order')}
            </Button>
          </div>
        ) : (
          example
        )}
      </div>
      {rules.length >= 100 && (
        <p className='text-warning'>
          {t('You can configure up to 100 risk rules.')}
        </p>
      )}
      <Reorder.Group
        axis='y'
        values={ids}
        onReorder={reorder}
        aria-label={t('Rules')}
        className='flex flex-col gap-2'
      >
        {rules.map((rule, index) => {
          const blocks = rule.action === 'block_session'
          const Icon = blocks ? ShieldAlert : Eye
          return (
            <AutoGroupOrderItem
              key={rule.id}
              group={`#${rule.id}`}
              value={ids[index]}
              index={index}
              count={rules.length}
              onMove={move}
              disabled={props.pending || rules.length < 2}
            >
              <div className='flex min-w-0 flex-1 items-center gap-3 max-md:basis-full'>
                <span className='bg-muted hidden rounded-lg p-2 sm:block'>
                  <Icon className='size-5' aria-hidden='true' />
                </span>
                <div className='min-w-0 space-y-1.5'>
                  <div className='flex flex-wrap items-center gap-2'>
                    <code className='font-semibold break-all'>
                      {rule.error_code}
                    </code>
                  </div>
                  <p className='text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs'>
                    <span>
                      {rule.channel_id
                        ? t('Channel #{{id}}', { id: rule.channel_id })
                        : t('All channels')}
                    </span>
                    <span>
                      {rule.status_code
                        ? `HTTP ${rule.status_code}`
                        : t('Any error status')}
                    </span>
                  </p>
                  {rule.user_message && (
                    <p
                      className='text-muted-foreground truncate text-xs'
                      title={rule.user_message}
                    >
                      {rule.user_message}
                    </p>
                  )}
                </div>
              </div>
              <div className='flex flex-wrap items-center gap-2'>
                <Badge variant={blocks ? 'warning' : 'secondary'}>
                  {blocks ? t('Block session') : t('Audit only')}
                </Badge>
                {blocks && (
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {rule.duration_minutes
                      ? t('{{minutes}} min', {
                          minutes: formatNumber(rule.duration_minutes, locale),
                        })
                      : t('Permanent')}
                  </span>
                )}
              </div>
              <div className='ms-auto flex items-center gap-2'>
                <Switch
                  disabled={editDisabled}
                  checked={rule.enabled}
                  aria-label={t('Enable rule #{{id}}', { id: rule.id })}
                  onCheckedChange={(enabled) => {
                    const { id, ...values } = rule
                    props.submit({
                      kind: 'save',
                      id,
                      rule: { ...values, enabled },
                    })
                  }}
                />
                <Button
                  size='icon'
                  variant='ghost'
                  aria-label={t('Edit rule #{{id}}', { id: rule.id })}
                  disabled={editDisabled}
                  onClick={() => props.onEdit(rule)}
                >
                  <Pencil aria-hidden='true' />
                </Button>
                <Button
                  size='icon'
                  variant='ghost'
                  className='text-destructive'
                  aria-label={t('Delete rule #{{id}}', { id: rule.id })}
                  disabled={editDisabled}
                  onClick={() => props.onDelete(rule)}
                >
                  <Trash2 aria-hidden='true' />
                </Button>
              </div>
            </AutoGroupOrderItem>
          )
        })}
      </Reorder.Group>
    </div>
  )
}
