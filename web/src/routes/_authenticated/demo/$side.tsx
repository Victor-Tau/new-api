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
import { createFileRoute, redirect } from '@tanstack/react-router'
import { isAxiosError } from 'axios'

import { UserDemo } from '@/features/user-demo'
import { allowed, personalSite, sides } from '@/features/user-demo/api'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/demo/$side')({
  beforeLoad: async ({ params }) => {
    const side = sides.find((s) => s === params.side)
    if (!side) throw redirect({ to: '/404' })
    if (!allowed(useAuthStore.getState().auth.user, side)) {
      throw redirect({ to: '/403' })
    }
    try {
      // Old personal demo bookmarks go through the same permission check.
      if (side === 'retail') {
        throw redirect({
          href: await personalSite(),
          reloadDocument: true,
          replace: true,
        })
      }
      const result = await api.get(`/api/demo/${side}`, {
        disableDuplicate: true,
      })
      requireServerSuccess(result.data)
    } catch (error) {
      if (isAxiosError(error) && error.response?.status === 403) {
        throw redirect({ to: '/403' })
      }
      throw error
    }
    return { side }
  },
  component: DemoPage,
})

function DemoPage() {
  const { side } = Route.useRouteContext()
  const admin = useAuthStore((s) => s.auth.session?.sid)
  return <UserDemo key={side + admin} side={side} />
}
