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

import { Dashboard } from '@/features/dashboard'
import {
  canViewArchitecture,
  DASHBOARD_SECTION_IDS,
  DASHBOARD_DEFAULT_SECTION,
} from '@/features/dashboard/section-registry'
import { EnterpriseDashboard } from '@/features/enterprise/dashboard'
import { isPlatformSection } from '@/features/enterprise/lib/platform-navigation'
import { hasPermission } from '@/lib/admin-permissions'
import { siteKind, splitPlatform } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/dashboard/$section')({
  beforeLoad: ({ params }) => {
    const section = params.section
    if (siteKind === 'platform' && isPlatformSection(section)) return
    if (section === 'architecture') {
      if (canViewArchitecture(useAuthStore.getState().auth.user)) return
      throw redirect({ to: '/security', replace: true })
    }
    // Setup and invited administrators enroll a second factor before their
    // first management request. Usage analytics require their own grant.
    if (
      splitPlatform &&
      (section === 'overview' ||
        !hasPermission(useAuthStore.getState().auth.user, 'retail', 'logs'))
    ) {
      throw redirect({ to: '/security', replace: true })
    }
    if (
      !DASHBOARD_SECTION_IDS.some((id) => id === section) ||
      (siteKind === 'platform' && section === 'overview')
    ) {
      throw redirect({
        to: '/dashboard/$section',
        params: {
          section:
            siteKind === 'platform' ? 'models' : DASHBOARD_DEFAULT_SECTION,
        },
        replace: true,
      })
    }
  },
  component: function DashboardPage() {
    const { section } = Route.useParams()
    if (siteKind === 'organization') return <EnterpriseDashboard />
    if (siteKind === 'platform' && isPlatformSection(section)) {
      return <EnterpriseDashboard key={section} section={section} />
    }
    return <Dashboard />
  },
})
