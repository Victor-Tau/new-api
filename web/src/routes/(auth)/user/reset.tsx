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
import { createFileRoute, useSearch, useNavigate } from '@tanstack/react-router'

import {
  ResetPasswordConfirm,
  type ResetPasswordSearchParams,
} from '@/features/auth/reset-password-confirm'
import { ActivateAccount } from '@/features/enterprise/activation'
import { useStatus } from '@/hooks/use-status'
import { splitPlatform } from '@/lib/site'

export const Route = createFileRoute('/(auth)/user/reset')({
  component: UserResetPassword,
})

function UserResetPassword() {
  const search = useSearch({
    from: '/(auth)/user/reset',
  }) as ResetPasswordSearchParams

  if (splitPlatform) return <AdministratorReset />
  return <ResetPasswordConfirm email={search?.email} token={search?.token} />
}

function AdministratorReset() {
  const { status } = useStatus()
  const navigate = useNavigate()
  const token = new URLSearchParams(window.location.hash.slice(1)).get('token')
  if (!token) return <ResetPasswordConfirm />
  if (!status) return null
  return (
    <ActivateAccount
      encrypted={Boolean(
        status.password_login_encryption_enabled ??
        status.data?.password_login_encryption_enabled
      )}
      passwordChange={{
        token,
        administrator: true,
        close: () => void navigate({ to: '/sign-in', replace: true }),
      }}
    />
  )
}
