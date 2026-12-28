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
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { Change, Rule } from '../api'

export function Rules(props: {
  rules: Rule[]
  pending: boolean
  onEdit: (target: Rule | 'example') => void
  onDelete: (target: Rule) => void
  submit: (action: Change) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const rules = [...props.rules].sort((a, b) => {
    if (a.action === b.action) return a.id - b.id
    return a.action === 'block_session' ? -1 : 1
  })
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
        description={t('Add an upstream error code to record matches or stop repeated requests from the same session.')}
        action={example}
      />
    )
  }
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='text-muted-foreground space-y-1 text-sm'>
          <p>{t('Blocking rules run first, then audit rules. Within each group, the lowest rule ID wins.')}</p>
          <p>{t('Editing, disabling or deleting a rule does not lift existing blocks.')}</p>
        </div>
        {example}
      </div>
      {rules.length >= 100 && <p className='text-warning'>{t('You can configure up to 100 risk rules.')}</p>}
      <ul className='bg-card divide-y rounded-xl border'>
        {rules.map((rule) => {
          const blocks = rule.action === 'block_session'
          const Icon = blocks ? ShieldAlert : Eye
          return (
            <li key={rule.id} className='flex flex-wrap items-center gap-4 p-4'>
              <div className='flex min-w-0 flex-1 items-center gap-3 max-sm:basis-full'>
                <span className='bg-muted rounded-lg p-2'>
                  <Icon className='size-5' aria-hidden='true' />
                </span>
                <div className='min-w-0 space-y-1.5'>
                  <div className='flex flex-wrap items-center gap-2'>
                    <code className='font-semibold break-all'>{rule.error_code}</code>
                    <span className='text-muted-foreground text-xs'>#{rule.id}</span>
                  </div>
                  <p className='text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs'>
                    <span>{rule.channel_id ? t('Channel #{{id}}', { id: rule.channel_id }) : t('All channels')}</span>
                    <span>{rule.status_code ? `HTTP ${rule.status_code}` : t('Any error status')}</span>
                  </p>
                </div>
              </div>
              <div className='flex flex-wrap items-center gap-2'>
                <Badge variant={blocks ? 'warning' : 'secondary'}>
                  {blocks ? t('Block session') : t('Audit only')}
                </Badge>
                {blocks && (
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {rule.duration_minutes
                      ? t('{{minutes}} min', { minutes: formatNumber(rule.duration_minutes, locale) })
                      : t('Permanent')}
                  </span>
                )}
              </div>
              <div className='ms-auto flex items-center gap-2'>
                <Switch
                  disabled={props.pending}
                  checked={rule.enabled}
                  aria-label={t('Enable rule #{{id}}', { id: rule.id })}
                  onCheckedChange={(enabled) => {
                    const { id, ...values } = rule
                    props.submit({ kind: 'save', id, rule: { ...values, enabled } })
                  }}
                />
                <Button
                  size='icon'
                  variant='ghost'
                  aria-label={t('Edit rule #{{id}}', { id: rule.id })}
                  disabled={props.pending}
                  onClick={() => props.onEdit(rule)}
                >
                  <Pencil aria-hidden='true' />
                </Button>
                <Button
                  size='icon'
                  variant='ghost'
                  className='text-destructive'
                  aria-label={t('Delete rule #{{id}}', { id: rule.id })}
                  disabled={props.pending}
                  onClick={() => props.onDelete(rule)}
                >
                  <Trash2 aria-hidden='true' />
                </Button>
              </div>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
