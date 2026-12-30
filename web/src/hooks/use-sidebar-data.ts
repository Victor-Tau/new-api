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
import {
  Activity,
  Box,
  ClipboardList,
  CreditCard,
  FileText,
  FlaskConical,
  Key,
  LayoutDashboard,
  ListTodo,
  MessageSquare,
  Network,
  PlugZap,
  Radio,
  Receipt,
  FileCheck,
  ServerCog,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Ticket,
  User,
  Users,
  Wallet,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type {
  NavGroup,
  SidebarBadges,
  SidebarData,
} from '@/components/layout/types'
import { canViewArchitecture } from '@/features/dashboard/section-registry'
import { getPlatformSections } from '@/features/enterprise/lib/platform-navigation'
import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { siteKind, splitPlatform } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(badges: SidebarBadges = {}): SidebarData {
  const { t } = useTranslation()

  const user = useAuthStore((state) => state.auth.user)
  const platform = siteKind === 'platform'
  const architectureOnly =
    canViewArchitecture(user) && !hasPermission(user, 'retail', 'logs')
  const chat: NavGroup = {
    id: 'chat',
    title: t('Chat'),
    items: [
      {
        title: t('Playground'),
        url: '/playground',
        icon: FlaskConical,
      },
      {
        title: t('Chat'),
        icon: MessageSquare,
        type: 'chat-presets',
      },
    ],
  }
  const general: NavGroup = {
    id: 'general',
    title: t('General'),
    items: [
      {
        title: t('Overview'),
        url: '/dashboard/overview',
        icon: Activity,
      },
      {
        title: t('Dashboard'),
        url: architectureOnly ? '/dashboard/architecture' : '/dashboard/models',
        activeUrls: [
          '/dashboard/flow',
          '/dashboard/users',
          '/dashboard/architecture',
        ],
        icon: LayoutDashboard,
      },
      {
        title: t('API Keys'),
        url: '/keys',
        icon: Key,
      },
      {
        title: platform ? t('Request logs') : t('Usage Logs'),
        url: '/usage-logs/common',
        icon: FileText,
      },
      {
        title: t('Audit Logs'),
        url: '/usage-logs/audit',
        icon: ClipboardList,
      },
      {
        title: t('Task Logs'),
        url: '/usage-logs/task',
        activeUrls: ['/usage-logs/drawing'],
        configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
        icon: ListTodo,
      },
    ],
  }
  const personal: NavGroup = {
    id: 'personal',
    title: t('Personal'),
    items: [
      {
        title: t('Wallet'),
        url: '/wallet',
        icon: Wallet,
      },
      {
        title: t('Invoices'),
        url: '/invoices',
        icon: Receipt,
        badge: badges.invoices,
      },
      {
        title: t('Profile'),
        url: '/profile',
        icon: User,
      },
      {
        title: t('Security & Access'),
        url: '/security',
        icon: ShieldCheck,
      },
    ],
  }
  const admin: NavGroup = {
    id: 'admin',
    title: t('Admin'),
    items: [
      {
        title: t('Channels'),
        url: '/channels',
        icon: Radio,
      },
      {
        title: t('Models'),
        url: '/models/metadata',
        icon: Box,
      },
      {
        title: platform ? t('Personal and platform users') : t('Users'),
        url: '/users',
        icon: Users,
      },
      {
        title: t('Risk audit'),
        url: '/risk-audit',
        icon: ShieldAlert,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      {
        title: t('Redemption Codes'),
        url: '/redemption-codes',
        icon: Ticket,
      },
      {
        title: t('Invoice management'),
        url: '/invoice-management',
        icon: FileCheck,
        requiredRole: ROLE.ADMIN,
        badge: badges.invoiceManagement,
      },
      {
        title: t('Subscriptions'),
        url: '/subscriptions',
        icon: CreditCard,
      },
      {
        title: t('System Info'),
        url: '/system-info',
        icon: ServerCog,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      {
        title: t('Rust gateways'),
        url: '/cpr-gateways',
        icon: Network,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      {
        title: t('Plugins'),
        url: '/task-plugins',
        icon: PlugZap,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      {
        title: t('Request processing'),
        url: '/request-processing',
        icon: Workflow,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      {
        title: t('System Settings'),
        url: '/system-settings/site',
        activeUrls: ['/system-settings'],
        icon: Settings,
        requiredRole: ROLE.SUPER_ADMIN,
        // Model pricing lives in System Settings.
        badge: badges.modelPricing,
      },
    ],
  }
  if (!platform) return { navGroups: [chat, general, personal, admin] }

  if (splitPlatform) {
    general.items = general.items.filter(
      (item) =>
        item.url === '/dashboard/architecture' ||
        item.url === '/usage-logs/audit' ||
        hasPermission(user, 'retail', 'logs') ||
        (item.url === '/usage-logs/common' &&
          hasPermission(user, 'organization', 'logs'))
    )
    admin.items = admin.items.filter((item) => {
      switch (item.url) {
        case '/users':
          return hasPermission(user, 'retail', 'read')
        case '/channels':
          return hasPermission(user, 'channel', 'read')
        case '/invoice-management':
        case '/subscriptions':
        case '/redemption-codes':
          return hasPermission(user, 'retail', 'billing_read')
        default:
          return (
            !item.requiredRole ||
            (user?.role ?? ROLE.GUEST) >= item.requiredRole
          )
      }
    })
    for (const item of admin.items) {
      if (item.url === '/users') item.title = t('Personal users')
    }
  }

  general.items = general.items.filter((item) => {
    if (item.url === '/keys' || item.url === '/dashboard/overview') return false
    if (item.url === '/usage-logs/audit') {
      return hasPermission(user, 'audit', 'read')
    }
    return true
  })
  const enterprise: NavGroup = {
    id: 'enterprise',
    title: t('Organizations'),
    items: getPlatformSections(t, user),
  }
  personal.items = personal.items.filter((item) => item.url === '/security')
  return { navGroups: [general, enterprise, admin, personal] }
}
