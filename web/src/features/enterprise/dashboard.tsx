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
import { lazy, Suspense } from 'react'
import { useTranslation } from 'react-i18next'

import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import { EnterpriseVerification } from './api'
import type { PlatformSection } from './lib/platform-navigation'

const OrganizationConsole = lazy(() =>
  import('./organization').then((module) => ({
    default: module.OrganizationConsole,
  }))
)
const PlatformConsole = lazy(() =>
  import('./platform').then((module) => ({ default: module.PlatformConsole }))
)

export function EnterpriseDashboard(props: { section?: PlatformSection }) {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  return (
    <EnterpriseVerification value={verification.requestVerification}>
      <Suspense fallback={<p role='status'>{t('Loading...')}</p>}>
        {props.section ? (
          <PlatformConsole section={props.section} />
        ) : (
          <div className='mx-auto min-h-0 w-full max-w-screen-2xl flex-1 overflow-y-auto px-4 py-6 sm:px-6 lg:px-10'>
            <OrganizationConsole />
          </div>
        )}
      </Suspense>
      <SecureVerificationDialog {...verification.dialogProps} />
    </EnterpriseVerification>
  )
}
