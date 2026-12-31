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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { DemoAccount } from './account'
import { CustomerExpired, execute, type Session, type Side } from './api'
import { DemoLogin } from './login'

export function UserDemo(props: { side: Side }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const [expired, setExpired] = useState(false)
  const queryKey = ['user-demo', sid, props.side]
  const session = useQuery({
    queryKey,
    queryFn: async () => {
      try {
        return await execute<Session | null>(props.side, { action: 'session' })
      } catch (error) {
        if (error instanceof CustomerExpired) return null
        throw error
      }
    },
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
  })
  const expires = session.data?.expires
  useEffect(() => {
    if (!expires) return
    const timer = window.setTimeout(
      () => {
        setExpired(true)
        client.setQueryData(['user-demo', sid, props.side], null)
      },
      Math.max(0, expires * 1000 - Date.now())
    )
    return () => clearTimeout(timer)
  }, [client, expires, sid, props.side])
  let content
  if (session.isPending) content = <LoadingState />
  else if (session.isError) {
    content = (
      <Alert variant='destructive'>
        <AlertDescription>
          {getServerErrorMessage(session.error)}
        </AlertDescription>
        <Button variant='outline' onClick={() => void session.refetch()}>
          {t('Retry')}
        </Button>
      </Alert>
    )
  } else if (session.data) {
    content = (
      <DemoAccount
        key={session.data.handle}
        side={props.side}
        session={session.data}
        onEnd={(stale) => {
          setExpired(stale)
          client.setQueryData(queryKey, null)
        }}
      />
    )
  } else {
    content = (
      <>
        {expired && (
          <Alert>
            <AlertDescription>
              {t('Test session expired. Sign in again.')}
            </AlertDescription>
          </Alert>
        )}
        <DemoLogin
          side={props.side}
          onLogin={() => {
            setExpired(false)
            void session.refetch()
          }}
        />
      </>
    )
  }
  return (
    <SectionPageLayout stackActionsOnMobile>
      <SectionPageLayout.Title>
        {props.side === 'enterprise' ? t('B · Enterprise') : t('C · Personal')}{' '}
        · {t('User testing demo')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button variant='outline' render={<Link to='/' />}>
          {t('Back to admin console')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>{content}</SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
