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

import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { ChannelBalanceDetail } from '../types'

type ChannelBalanceDetailsProps = {
  result?: ChannelBalanceDetail | null
  /** Unix seconds of the last query; 0 when never queried. */
  updatedTime?: number
  className?: string
}

export function ChannelBalanceDetails(props: ChannelBalanceDetailsProps) {
  const { t } = useTranslation()
  const error = props.result?.error?.trim()
  if (!props.updatedTime && !error) return null

  return (
    <ul className={cn('space-y-0.5 text-xs', props.className)}>
      {props.updatedTime ? (
        <li>
          {t('Last updated:')} {formatTimestampToDate(props.updatedTime)}
        </li>
      ) : null}
      {error && (
        <li className='wrap-anywhere'>
          {t('Last error:')} {error}
        </li>
      )}
    </ul>
  )
}
