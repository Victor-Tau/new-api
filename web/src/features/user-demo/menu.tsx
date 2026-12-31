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
import { useNavigate } from '@tanstack/react-router'
import { Building2, FlaskConical, UserRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useAuthStore } from '@/stores/auth-store'

import { allowed, sides } from './api'

export function DemoMenu() {
  const user = useAuthStore((s) => s.auth.user)
  const { t } = useTranslation()
  const navigate = useNavigate()
  const options = sides.filter((side) => allowed(user, side))
  if (options.length === 0) return null
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <Button
            variant='outline'
            size='sm'
            title={t('User testing demo')}
            aria-label={t('User testing demo')}
            className='max-sm:size-8 max-sm:px-0'
          />
        }
      >
        <FlaskConical aria-hidden='true' />
        <span className='hidden sm:inline'>{t('User testing demo')}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent className='w-48'>
        {options.map((side) => {
          const Icon = side === 'enterprise' ? Building2 : UserRound
          return (
            <DropdownMenuItem
              key={side}
              onClick={() =>
                void navigate({ to: '/demo/$side', params: { side } })
              }
            >
              <Icon aria-hidden='true' />
              {side === 'enterprise' ? t('B · Enterprise') : t('C · Personal')}
            </DropdownMenuItem>
          )
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
