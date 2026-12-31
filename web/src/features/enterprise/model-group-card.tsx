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
import { ChevronRight } from 'lucide-react'
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { ModelGroup } from './lib/platform'

export function ModelGroupCard(props: {
  group: ModelGroup
  edit?: (group: ModelGroup) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const g = props.group
  const title = useId()
  const channels = g.channel_ids ?? []
  const models = g.models ?? []
  const vendor =
    g.vendor_name || (g.vendor_id ? `#${g.vendor_id}` : t('Not set'))
  const state = (enabled?: boolean) => (enabled ? t('Enabled') : t('Disabled'))

  return (
    <Collapsible
      render={<section aria-labelledby={title} />}
      className='bg-card text-card-foreground min-w-0 rounded-2xl border'
    >
      <div className='flex items-center gap-2 p-2 sm:pe-4'>
        <CollapsibleTrigger className='group/summary hover:bg-muted/60 focus-visible:ring-ring flex min-w-0 flex-1 items-center gap-2 rounded-xl p-2 text-start focus-visible:ring-2 focus-visible:outline-none'>
          <ChevronRight
            aria-hidden='true'
            className='text-muted-foreground size-4 shrink-0 group-aria-expanded/summary:rotate-90 motion-safe:transition-transform'
          />
          <span className='grid min-w-0 gap-1.5'>
            <span className='flex flex-wrap items-center gap-1.5'>
              <strong
                id={title}
                className='text-base font-semibold wrap-anywhere'
              >
                {g.name}
              </strong>
              <Badge variant={g.enabled ? 'secondary' : 'outline'}>
                {state(g.enabled)}
              </Badge>
              {g.retail_default && (
                <Badge variant='outline'>{t('Open by default')}</Badge>
              )}
              {g.public && (
                <Badge variant='outline'>{t('Show to visitors')}</Badge>
              )}
            </span>
            <span className='text-muted-foreground flex flex-wrap gap-x-2 gap-y-1 text-sm wrap-anywhere'>
              <span>{vendor}</span>
              <span>
                {t('Models {{models}} · Channels {{channels}}', {
                  models: formatNumber(models.length, locale),
                  channels: formatNumber(channels.length, locale),
                })}
              </span>
            </span>
            {g.enabled && !channels.length && (
              <span className='text-destructive text-sm'>
                {t('No available channel')}
              </span>
            )}
          </span>
        </CollapsibleTrigger>
        {props.edit && (
          <Button
            aria-describedby={title}
            variant='outline'
            className='min-h-11 sm:min-h-9'
            onClick={() => props.edit?.(g)}
          >
            {t('Edit')}
          </Button>
        )}
      </div>
      <CollapsibleContent>
        <dl className='mx-4 divide-y border-t text-sm'>
          {[
            [t('Draft'), `v${g.version} · #${g.id} · ${g.code}`],
            [t('Vendor'), vendor],
            [
              t('Model allowlist'),
              g.whitelist?.join(', ') ||
                (g.vendor_id ? t('Vendor inheritance') : '—'),
            ],
            [t('Model blocklist'), g.blacklist?.join(', ') || t('None')],
            [t('Model scope'), models.join(', ') || t('No models')],
            [
              t('Channel IDs'),
              channels.map((id) => `#${id}`).join(', ') || t('None'),
            ],
            [t('Open to personal users by default'), state(g.retail_default)],
            [t('Show to visitors'), state(g.public)],
          ].map(([label, value]) => (
            <div
              key={label}
              className='grid min-w-0 gap-1 py-3 sm:grid-cols-[minmax(10rem,30%)_1fr] sm:gap-4'
            >
              <dt className='text-muted-foreground'>{label}</dt>
              <dd className='wrap-anywhere'>{value}</dd>
            </div>
          ))}
        </dl>
      </CollapsibleContent>
    </Collapsible>
  )
}
