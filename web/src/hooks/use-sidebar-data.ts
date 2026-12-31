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
  Crown,
  Gift,
  Coins,
  UserCog,
  Waypoints,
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
  const root = user?.role === ROLE.SUPER_ADMIN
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
  const dashboard = {
    title: t('Dashboard'),
    url: '/dashboard/models',
    icon: LayoutDashboard,
    activeUrls: ['/dashboard/flow', '/dashboard/users'],
  }
  const requests = {
    title: platform ? t('Request logs') : t('Usage Logs'),
    url: '/usage-logs/common',
    icon: FileText,
  }
  const audit = {
    title: t('Audit Logs'),
    url: '/usage-logs/audit',
    icon: ClipboardList,
  }
  const tasks = {
    title: t('Task Logs'),
    url: '/usage-logs/task',
    activeUrls: ['/usage-logs/drawing'],
    configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
    icon: ListTodo,
  }
  const general: NavGroup = {
    id: 'general',
    title: t('General'),
    items: [
      { title: t('Overview'), url: '/dashboard/overview', icon: Activity },
      dashboard,
      { title: t('API Keys'), url: '/keys', icon: Key },
      requests,
      audit,
      tasks,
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
  const channels = { title: t('Channels'), url: '/channels', icon: Radio }
  const models = { title: t('Models'), url: '/models/metadata', icon: Box }
  const users = {
    title: platform ? t('Personal users') : t('Users'),
    url: '/users',
    icon: Users,
  }
  const commerce = [
    { title: t('Redemption Codes'), url: '/redemption-codes', icon: Ticket },
    {
      title: t('Invoice management'),
      url: '/invoice-management',
      icon: FileCheck,
      requiredRole: ROLE.ADMIN,
      badge: badges.invoiceManagement,
    },
    { title: t('Subscriptions'), url: '/subscriptions', icon: CreditCard },
  ]
  const vip = {
    title: t('VIP Management'),
    url: '/billing/vip',
    icon: Crown,
    requiredRole: ROLE.SUPER_ADMIN,
  }
  const pricing = [
    {
      title: t('Model Pricing'),
      url: '/billing/model-pricing',
      icon: Coins,
      requiredRole: ROLE.SUPER_ADMIN,
      badge: badges.modelPricing,
    },
  ]
  const risk = {
    title: t('Risk audit'),
    url: '/risk-audit',
    icon: ShieldAlert,
    requiredRole: ROLE.SUPER_ADMIN,
  }
  const services = [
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
  ]
  const systemInfo = {
    title: t('System Info'),
    url: '/system-info',
    icon: ServerCog,
    requiredRole: ROLE.SUPER_ADMIN,
  }
  const systemSettings = {
    title: t('System Settings'),
    url: '/system-settings/site',
    activeUrls: ['/system-settings'],
    icon: Settings,
    requiredRole: ROLE.SUPER_ADMIN,
  }
  if (!platform) {
    const admin: NavGroup = {
      id: 'admin',
      title: t('Admin'),
      items: [
        channels,
        models,
        users,
        risk,
        ...commerce,
        systemInfo,
        ...services,
        vip,
        ...pricing,
        systemSettings,
      ],
    }
    return { navGroups: [chat, general, personal, admin] }
  }
  if (!user || user.role < ROLE.ADMIN) return { navGroups: [] }

  const retailLogs = !splitPlatform || hasPermission(user, 'retail', 'logs')
  const allLogs = retailLogs || hasPermission(user, 'organization', 'logs')
  const logs: NavGroup = {
    id: 'data',
    title: t('Data and logs'),
    items: [],
  }
  if (retailLogs) logs.items.push(dashboard)
  if (canViewArchitecture(user)) {
    logs.items.push({
      title: t('System architecture'),
      url: '/dashboard/architecture',
      icon: Waypoints,
    })
  }
  if (allLogs) logs.items.push(requests)
  if (retailLogs) logs.items.push(tasks)
  if (hasPermission(user, 'audit', 'read')) logs.items.push(audit)
  const enterprise: NavGroup = {
    id: 'enterprise',
    title: t('Organization management'),
    items: getPlatformSections(t, user).filter(
      (item) => item.id !== 'model-groups'
    ),
  }
  const retail: NavGroup = {
    id: 'retail',
    title: t('Personal user management'),
    items: [],
  }
  if (!splitPlatform || hasPermission(user, 'retail', 'read')) {
    retail.items.push(users)
  }
  if (root) {
    retail.items.push(
      {
        title: t('Retail pricing'),
        url: '/billing/retail-pricing',
        icon: Wallet,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      {
        title: t('Discount groups'),
        url: '/billing/discounts',
        icon: Ticket,
        requiredRole: ROLE.SUPER_ADMIN,
      },
      vip,
      {
        title: t('Top-up discounts'),
        url: '/billing/topup-discounts',
        icon: CreditCard,
        requiredRole: ROLE.SUPER_ADMIN,
      }
    )
    retail.items.push({
      title: t('Invitation and rebate management'),
      url: '/billing/referral',
      icon: Gift,
      requiredRole: ROLE.SUPER_ADMIN,
    })
  }
  if (!splitPlatform || hasPermission(user, 'retail', 'billing_read')) {
    retail.items.push(...commerce)
  }
  const modelServices: NavGroup = {
    id: 'model-services',
    title: t('Model services'),
    items: [],
  }
  if (!splitPlatform || hasPermission(user, 'channel', 'read')) {
    modelServices.items.push(channels)
  }
  modelServices.items.push(models)
  const permissionGroups = getPlatformSections(t, user).find(
    (item) => item.id === 'model-groups'
  )
  if (permissionGroups) modelServices.items.push(permissionGroups)
  if (root) modelServices.items.push(...pricing, ...services, risk)
  const navGroups = [logs, enterprise, retail, modelServices]
  if (root && splitPlatform) {
    navGroups.push({
      id: 'platform',
      title: t('Platform administration'),
      items: [
        {
          title: t('Platform administrators'),
          url: '/administrators',
          icon: UserCog,
          requiredRole: ROLE.SUPER_ADMIN,
        },
      ],
    })
  }
  if (root) {
    navGroups.push({
      id: 'settings',
      title: t('System Settings'),
      items: [systemInfo, systemSettings],
    })
  }
  return { navGroups: navGroups.filter((group) => group.items.length > 0) }
}
